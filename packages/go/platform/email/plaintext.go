package email

import (
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/text/width"
)

// textWidth is where derived text lines wrap (RFC 5322's recommended 78 characters).
const textWidth = 78

// maxDepth bounds the converter's recursion; deeper markup contributes its text only.
const maxDepth = 200

// preMark starts a line from <pre>, which keeps its spacing and is never wrapped.
const preMark = "\x00"

// PlainText is the plain-text alternative of a rendered HTML email (notifications.md "Plain-text
// part"): visible content only, headings underlined, links with their address, buttons on their own
// line, table rows as lines, wrapped at 78 columns without breaking a word.
func PlainText(source string) string {
	var lines []string
	if doc, err := html.Parse(strings.NewReader(source)); err == nil {
		c := &converter{}
		c.children(doc, 0)
		lines = c.finish()
	} else {
		// The parser refuses markup nested past 512 elements: keep its visible text, line by block.
		lines = tokenText(source)
	}
	var out []string
	for _, line := range lines {
		if strings.HasPrefix(line, preMark) {
			out = append(out, strings.TrimPrefix(line, preMark))
			continue
		}
		out = append(out, wrap(line, textWidth)...)
	}
	text := strings.Join(normalize(out), "\n")
	text = strings.Map(func(r rune) rune {
		switch r {
		case '\u00a0':
			return ' '
		case '\u200b', '\ufeff', '\u034f', '\u00ad':
			return -1
		}
		return r
	}, text)
	if text == "" {
		return ""
	}
	return text + "\n"
}

// converter collects lines. sep is the separation owed before the next content: 1 a line break,
// 2 a blank line. block records a button, which keeps its table cell on lines of its own.
type converter struct {
	lines  []string
	buf    strings.Builder
	space  bool
	sep    int
	block  bool
	pre    bool
	inList bool
}

func (c *converter) text(s string) {
	if c.pre {
		parts := strings.Split(s, "\n")
		for i, part := range parts {
			if i > 0 {
				c.lines = append(c.lines, preMark+c.buf.String())
				c.buf.Reset()
			}
			c.buf.WriteString(part)
		}
		return
	}
	for i, field := range strings.FieldsFunc(s, isCollapsible) {
		if (i > 0 || (c.space || startsCollapsible(s))) && c.buf.Len() > 0 {
			c.buf.WriteByte(' ')
		}
		if c.buf.Len() == 0 {
			c.owe()
		}
		c.buf.WriteString(field)
		c.space = false
	}
	if s != "" && isCollapsible(lastRune(s)) {
		c.space = true
	}
}

// owe writes the separation owed before new content.
func (c *converter) owe() {
	if len(c.lines) > 0 {
		if c.sep >= 2 {
			c.lines = append(c.lines, "")
		}
	}
	c.sep = 0
}

// flush ends the current inline line.
func (c *converter) flush() {
	if c.buf.Len() > 0 {
		line := c.buf.String()
		if c.pre {
			line = preMark + line
		}
		c.lines = append(c.lines, line)
		c.buf.Reset()
	}
	c.space = false
}

// separate ends the line and owes at least level before the next content.
func (c *converter) separate(level int) {
	c.flush()
	if level > c.sep {
		c.sep = level
	}
}

// emit adds finished lines as a block separated by level.
func (c *converter) emit(lines []string, level int) {
	if len(lines) == 0 {
		return
	}
	c.separate(level)
	c.owe()
	c.lines = append(c.lines, lines...)
	c.separate(level)
}

// sub renders n's children apart, for headings, links, list items and table cells.
func (c *converter) sub(n *html.Node, depth int) (*converter, []string) {
	s := &converter{pre: c.pre, inList: c.inList}
	s.children(n, depth)
	return s, s.finish()
}

func (c *converter) finish() []string {
	c.flush()
	return normalize(c.lines)
}

func (c *converter) children(n *html.Node, depth int) {
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		c.node(child, depth+1)
	}
}

func (c *converter) node(n *html.Node, depth int) {
	switch n.Type {
	case html.TextNode:
		c.text(n.Data)
		return
	case html.DocumentNode:
		c.children(n, depth)
		return
	case html.ElementNode:
	default:
		return
	}
	if hidden(n) {
		return
	}
	if depth > maxDepth {
		c.text(" " + flatText(n) + " ")
		return
	}
	switch n.DataAtom {
	case atom.Head, atom.Style, atom.Script, atom.Title, atom.Meta, atom.Link, atom.Noscript, atom.Template,
		atom.Svg, atom.Math, atom.Iframe, atom.Object, atom.Embed, atom.Input, atom.Select, atom.Textarea, atom.Audio, atom.Video, atom.Canvas, atom.Map:
		return
	case atom.Br:
		if c.buf.Len() == 0 {
			c.owe()
		}
		line := c.buf.String()
		if c.pre {
			line = preMark + line
		}
		c.lines = append(c.lines, line)
		c.buf.Reset()
		c.space = false
		c.sep = 0
	case atom.Img:
		c.image(n)
	case atom.A:
		c.link(n, depth)
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		_, lines := c.sub(n, depth)
		if len(lines) == 0 {
			return
		}
		mark := "-"
		if n.DataAtom == atom.H1 {
			mark = "="
		}
		widest := 0
		for _, line := range lines {
			widest = max(widest, displayWidth(line))
		}
		c.emit(append(lines, strings.Repeat(mark, min(widest, textWidth))), 2)
	case atom.P, atom.Blockquote, atom.Dl, atom.Figure, atom.Address:
		if n.DataAtom == atom.Blockquote {
			_, lines := c.sub(n, depth)
			for i, line := range lines {
				lines[i] = strings.TrimRight("> "+line, " ")
			}
			c.emit(lines, 2)
			return
		}
		c.separate(2)
		c.children(n, depth)
		c.separate(2)
	case atom.Pre:
		c.separate(2)
		was := c.pre
		c.pre = true
		c.children(n, depth)
		c.flush()
		c.pre = was
		c.separate(2)
	case atom.Hr:
		c.emit([]string{"----------"}, 2)
	case atom.Ul, atom.Ol:
		c.list(n, depth)
	case atom.Table:
		c.table(n, depth)
	case atom.Div, atom.Li, atom.Tr, atom.Td, atom.Th, atom.Tbody, atom.Thead, atom.Tfoot, atom.Caption, atom.Section, atom.Article,
		atom.Header, atom.Footer, atom.Main, atom.Nav, atom.Aside, atom.Center, atom.Dt, atom.Dd, atom.Figcaption, atom.Body, atom.Html, atom.Form, atom.Fieldset, atom.Details, atom.Summary:
		c.separate(1)
		c.children(n, depth)
		c.separate(1)
	default:
		c.children(n, depth)
	}
}

func (c *converter) image(n *html.Node) {
	if pixel(n) {
		return
	}
	if alt := strings.Join(strings.Fields(attr(n, "alt")), " "); alt != "" {
		c.text(alt)
	}
}

func (c *converter) link(n *html.Node, depth int) {
	_, lines := c.sub(n, depth)
	label := strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
	address := linkAddress(attr(n, "href"))
	button := isButton(n)
	var out string
	switch {
	case label == "":
		// Nothing visible to click (an empty link, an image without alt text): nothing to read.
		return
	case address == "":
		out = label
	case sameAddress(label, address):
		out = address
	case button:
		out = label + ": " + address
	default:
		out = label + " (" + address + ")"
	}
	if button {
		c.emit([]string{out}, 1)
		c.block = true
		return
	}
	c.text(out)
}

func (c *converter) list(n *html.Node, depth int) {
	ordered := n.DataAtom == atom.Ol
	number := 1
	if start, err := strconv.Atoi(attr(n, "start")); ordered && err == nil {
		number = start
	}
	var lines []string
	for item := n.FirstChild; item != nil; item = item.NextSibling {
		if item.Type != html.ElementNode || item.DataAtom != atom.Li || hidden(item) {
			continue
		}
		s := &converter{pre: c.pre, inList: true}
		s.children(item, depth+1)
		body := s.finish()
		if len(body) == 0 {
			continue
		}
		marker := "- "
		if ordered {
			marker = strconv.Itoa(number) + ". "
			number++
		}
		pad := strings.Repeat(" ", len(marker))
		for i, line := range body {
			switch {
			case i == 0:
				lines = append(lines, marker+line)
			case line == "":
				lines = append(lines, "")
			default:
				lines = append(lines, pad+line)
			}
		}
	}
	level := 2
	if c.inList {
		level = 1
	}
	c.emit(lines, level)
}

// cell is one rendered table cell.
type cell struct {
	lines []string
	block bool
}

// rowOut is a rendered table row: columns (one-line cells, aligned with neighbouring rows) or lines.
type rowOut struct {
	columns []string
	lines   []string
}

func (c *converter) table(n *html.Node, depth int) {
	var rows []rowOut
	for _, tr := range tableRows(n) {
		var cells []cell
		for td := tr.FirstChild; td != nil; td = td.NextSibling {
			if td.Type != html.ElementNode || (td.DataAtom != atom.Td && td.DataAtom != atom.Th) || hidden(td) {
				continue
			}
			s, lines := c.sub(td, depth+2)
			if len(lines) > 0 {
				cells = append(cells, cell{lines, s.block})
			}
		}
		if out, ok := renderRow(cells); ok {
			rows = append(rows, out)
		}
	}
	var lines []string
	previousMulti := false
	for i := 0; i < len(rows); {
		if rows[i].columns != nil {
			j := i
			for j < len(rows) && len(rows[j].columns) == len(rows[i].columns) {
				j++
			}
			if previousMulti {
				lines = append(lines, "")
			}
			lines = append(lines, alignColumns(rows[i:j])...)
			previousMulti = false
			i = j
			continue
		}
		multi := len(rows[i].lines) > 1
		if len(lines) > 0 && (multi || previousMulti) {
			lines = append(lines, "")
		}
		lines = append(lines, rows[i].lines...)
		previousMulti = multi
		i++
	}
	c.emit(lines, 2)
}

// renderRow joins one-line cells into columns; a row with multi-line cells keeps its one-line
// cells on the first line and stacks the rest; a button cell stacks.
func renderRow(cells []cell) (rowOut, bool) {
	if len(cells) == 0 {
		return rowOut{}, false
	}
	if len(cells) == 1 {
		return rowOut{lines: cells[0].lines}, true
	}
	stack := false
	multi := -1
	for i, cl := range cells {
		if cl.block {
			stack = true
		}
		if len(cl.lines) > 1 && multi < 0 {
			multi = i
		}
	}
	if stack {
		var lines []string
		for i, cl := range cells {
			if i > 0 && (len(cl.lines) > 1 || len(cells[i-1].lines) > 1) {
				lines = append(lines, "")
			}
			lines = append(lines, cl.lines...)
		}
		return rowOut{lines: lines}, true
	}
	if multi < 0 {
		columns := make([]string, len(cells))
		for i, cl := range cells {
			columns[i] = cl.lines[0]
		}
		return rowOut{columns: columns}, true
	}
	var first []string
	for i, cl := range cells {
		if i == multi || len(cl.lines) == 1 {
			first = append(first, cl.lines[0])
		}
	}
	lines := append([]string{strings.Join(first, "  ")}, cells[multi].lines[1:]...)
	for i, cl := range cells {
		if i != multi && len(cl.lines) > 1 {
			lines = append(append(lines, ""), cl.lines...)
		}
	}
	return rowOut{lines: lines}, true
}

// alignColumns pads every column but the last to the run's widest cell (at most 30 columns).
func alignColumns(rows []rowOut) []string {
	widths := map[int]int{}
	for _, row := range rows {
		for i, column := range row.columns[:len(row.columns)-1] {
			if w := displayWidth(column); w <= 30 {
				widths[i] = max(widths[i], w)
			}
		}
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		var b strings.Builder
		for i, column := range row.columns {
			b.WriteString(column)
			if i < len(row.columns)-1 {
				b.WriteString(strings.Repeat(" ", max(widths[i]-displayWidth(column), 0)+2))
			}
		}
		lines = append(lines, b.String())
	}
	return lines
}

// tableRows are the table's own rows, not those of tables nested in its cells.
func tableRows(table *html.Node) []*html.Node {
	var rows []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.ElementNode || hidden(child) {
				continue
			}
			switch child.DataAtom {
			case atom.Tr:
				rows = append(rows, child)
			case atom.Thead, atom.Tbody, atom.Tfoot:
				walk(child)
			}
		}
	}
	walk(table)
	return rows
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, name string) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return true
		}
	}
	return false
}

// style is n's inline style, lower-cased without whitespace.
func style(n *html.Node) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, attr(n, "style"))
}

func hidden(n *html.Node) bool {
	if hasAttr(n, "hidden") {
		return true
	}
	s := style(n)
	return strings.Contains(s, "display:none") || strings.Contains(s, "visibility:hidden") || strings.Contains(s, "mso-hide:all")
}

// pixel reports a tracking pixel or spacer: an image at most one pixel wide or high.
func pixel(n *html.Node) bool {
	tiny := func(v string) bool {
		v = strings.TrimSuffix(strings.TrimSpace(v), "px")
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && f <= 1
	}
	if tiny(attr(n, "width")) || tiny(attr(n, "height")) {
		return true
	}
	for _, decl := range strings.Split(style(n), ";") {
		name, value, ok := strings.Cut(decl, ":")
		if ok && (name == "width" || name == "height" || name == "max-width" || name == "max-height") && tiny(strings.TrimSuffix(value, "!important")) {
			return true
		}
	}
	return false
}

// isButton reports a link styled as a button: padded or block-level, or marked as one.
func isButton(n *html.Node) bool {
	s := style(n)
	if strings.Contains(s, "display:inline-block") || strings.Contains(s, "display:block") {
		return true
	}
	if attr(n, "role") == "button" {
		return true
	}
	for _, class := range strings.Fields(strings.ToLower(attr(n, "class"))) {
		if class == "button" || class == "btn" || strings.HasPrefix(class, "button-") || strings.HasPrefix(class, "btn-") {
			return true
		}
	}
	return false
}

// linkAddress is the address a link shows: http(s) URLs as written, mailto as the address alone,
// nothing for any other target.
func linkAddress(href string) string {
	href = strings.TrimSpace(href)
	u, err := url.Parse(href)
	if err != nil || strings.ContainsAny(href, " \t\r\n") {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return ""
		}
		return href
	case "mailto":
		address := u.Opaque
		if address == "" {
			address = u.Path
		}
		if decoded, err := url.PathUnescape(address); err == nil {
			address = decoded
		}
		if strings.ContainsAny(address, " <>\"") {
			return ""
		}
		return address
	}
	return ""
}

// sameAddress reports a label that only repeats the address (with or without scheme or trailing slash).
func sameAddress(label, address string) bool {
	trim := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		for _, prefix := range []string{"https://", "http://", "mailto:", "www."} {
			s = strings.TrimPrefix(s, prefix)
		}
		return strings.TrimRight(s, "/")
	}
	return trim(label) == trim(address)
}

// flatText is the text of markup too deeply nested to lay out.
func flatText(n *html.Node) string {
	var b strings.Builder
	stack := []*html.Node{n}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			b.WriteByte(' ')
			continue
		}
		if cur.Type == html.ElementNode && (hidden(cur) || cur.DataAtom == atom.Script || cur.DataAtom == atom.Style || cur.DataAtom == atom.Head) {
			continue
		}
		for child := cur.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	return b.String()
}

// tokenText is the visible text of markup the parser refuses, one line per block element.
func tokenText(source string) []string {
	z := html.NewTokenizer(strings.NewReader(source))
	c := &converter{}
	skip, skipName, skipDepth := false, "", 0
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return c.finish()
		}
		token := z.Token()
		if skip {
			switch {
			case kind == html.StartTagToken && token.Data == skipName:
				skipDepth++
			case kind == html.EndTagToken && token.Data == skipName:
				skipDepth--
				skip = skipDepth > 0
			}
			continue
		}
		switch kind {
		case html.TextToken:
			c.text(token.Data)
		case html.StartTagToken, html.SelfClosingTagToken:
			n := &html.Node{Type: html.ElementNode, Data: token.Data, DataAtom: token.DataAtom, Attr: token.Attr}
			switch {
			case token.DataAtom == atom.Img:
				c.image(n)
			case token.DataAtom == atom.Br:
				c.flush()
			case kind == html.StartTagToken && (hidden(n) || token.DataAtom == atom.Head || token.DataAtom == atom.Style || token.DataAtom == atom.Script || token.DataAtom == atom.Title):
				skip, skipName, skipDepth = true, token.Data, 1
			case blockTag(token.DataAtom):
				c.separate(1)
			}
		case html.EndTagToken:
			if blockTag(token.DataAtom) {
				c.separate(1)
			}
		}
	}
}

func blockTag(a atom.Atom) bool {
	switch a {
	case atom.P, atom.Div, atom.Tr, atom.Li, atom.Table, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Ul, atom.Ol, atom.Blockquote, atom.Pre, atom.Hr, atom.Section, atom.Header, atom.Footer:
		return true
	}
	return false
}

// normalize trims line ends, collapses blank runs and trims blank lines at both ends.
func normalize(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		if strings.TrimSpace(strings.TrimPrefix(line, preMark)) == "" {
			line = ""
		}
		if line == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, line)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func isCollapsible(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f'
}

func startsCollapsible(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return isCollapsible(r)
}

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}

// runeWidth is a rune's column width: 2 for East Asian wide and full-width, 0 for combining marks.
func runeWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || r == '\u200d' || r == '\u200c' {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

func displayWidth(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

func wide(r rune) bool { return runeWidth(r) == 2 }

// noBreakBefore and noBreakAfter keep CJK punctuation with its neighbour.
const noBreakBefore = "、。，．・：；？！）」』】〕｝〉》ー％"
const noBreakAfter = "（「『【〔｛〈《"

// wrap breaks a line at spaces, or between CJK characters, so each piece fits width; a word longer
// than width stays whole. A list item's continuation lines are indented under its text.
func wrap(line string, limit int) []string {
	if displayWidth(line) <= limit {
		return []string{line}
	}
	indent := listIndent(line)
	var out []string
	runes := []rune(line)
	start := 0
	for start < len(runes) {
		prefix := ""
		if len(out) > 0 {
			prefix = indent
		}
		avail := limit - displayWidth(prefix)
		w, end, lastBreak, resume := 0, start, -1, -1
		for end < len(runes) {
			r := runes[end]
			if end > start && r == ' ' {
				lastBreak, resume = end, end+1
			} else if end > start && (wide(r) || wide(runes[end-1])) && runes[end-1] != ' ' &&
				!strings.ContainsRune(noBreakBefore, r) && !strings.ContainsRune(noBreakAfter, runes[end-1]) {
				lastBreak, resume = end, end
			}
			if w+runeWidth(r) > avail && r != ' ' {
				break
			}
			w += runeWidth(r)
			end++
		}
		if end >= len(runes) {
			out = append(out, prefix+strings.TrimRight(string(runes[start:]), " "))
			break
		}
		if lastBreak <= start {
			// One word longer than the line: keep it whole up to the next space.
			next := end
			for next < len(runes) && runes[next] != ' ' {
				next++
			}
			lastBreak, resume = next, next+1
		}
		out = append(out, prefix+strings.TrimRight(string(runes[start:lastBreak]), " "))
		start = resume
		for start < len(runes) && runes[start] == ' ' {
			start++
		}
	}
	return out
}

// listIndent is the indentation of a list item's continuation lines.
func listIndent(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	lead := len(line) - len(trimmed)
	marker := 0
	switch {
	case strings.HasPrefix(trimmed, "- "):
		marker = 2
	case strings.HasPrefix(trimmed, "> "):
		return strings.Repeat(" ", lead) + "> "
	default:
		digits := 0
		for digits < len(trimmed) && trimmed[digits] >= '0' && trimmed[digits] <= '9' {
			digits++
		}
		if digits > 0 && strings.HasPrefix(trimmed[digits:], ". ") {
			marker = digits + 2
		}
	}
	return strings.Repeat(" ", lead+marker)
}
