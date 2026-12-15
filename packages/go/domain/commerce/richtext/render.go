// Package richtext renders sanitized product descriptions and translations.
package richtext

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	xhtml "golang.org/x/net/html"
)

// RenderHTML derives public rich text without changing the canonical record used
// for anti-entropy. WP blocks already carry their paragraphs; classic text does not.
func RenderHTML(raw string, shortcodes []string) string {
	text := sanitize(stripShortcodes(raw, shortcodes))
	if strings.Contains(raw, "<!-- wp:") {
		return text
	}
	return sanitize(paragraphs(text))
}

var shortcodeTag = regexp.MustCompile(`\[(/?)([^\x00-\x20<>&/\[\]=]+)(?:\s+[^\[\]]*)?/?\]`)

func stripShortcodes(raw string, names []string) string {
	if len(names) == 0 || !strings.Contains(raw, "[") {
		return raw
	}
	registered := make(map[string]bool, len(names))
	for _, name := range names {
		registered[name] = true
	}
	matches := shortcodeTag.FindAllStringSubmatchIndex(raw, -1)
	// Resolve paired bodies before emitting text. An unpaired tag is removed by
	// itself; it must not swallow the rest of the product description.
	nextClose := map[string]int{}
	ends := map[int]int{}
	for i := len(matches) - 1; i >= 0; i-- {
		m := matches[i]
		tag := raw[m[4]:m[5]]
		if !registered[tag] {
			continue
		}
		if raw[m[2]:m[3]] == "/" {
			nextClose[tag] = m[1]
		} else if end, ok := nextClose[tag]; ok && !strings.HasSuffix(raw[m[0]:m[1]], "/]") {
			ends[i] = end
			delete(nextClose, tag)
		}
	}
	var b strings.Builder
	at := 0
	for i, m := range matches {
		start, end := m[0], m[1]
		if start < at || !registered[raw[m[4]:m[5]]] {
			continue
		}
		if stop := ends[i]; stop != 0 {
			end = stop
		}
		if start > at && raw[start-1] == '[' && end < len(raw) && raw[end] == ']' {
			b.WriteString(raw[at : start-1])
			b.WriteString(raw[start:end])
			at = end + 1
		} else {
			b.WriteString(raw[at:start])
			at = end
		}
	}
	b.WriteString(raw[at:])
	return b.String()
}

const richTags = " p br hr blockquote pre code span h1 h2 h3 h4 h5 h6 strong b em i u s strike a ul ol li img table colgroup col thead tbody tfoot tr th td "
const removeContents = " script style iframe object embed noscript template svg math form select textarea button video audio canvas "
const voidTags = " br img hr col "

// Newlines inside an attribute aren't paragraph breaks. Keep the character
// value intact across classic paragraph processing and the final HTML parse.
var attrNewlines = strings.NewReplacer("\n", "&#10;", "\r", "&#13;")

func hasTag(list, name string) bool { return name != "" && strings.Contains(list, " "+name+" ") }

func sanitize(raw string) string {
	z := xhtml.NewTokenizer(strings.NewReader(raw))
	var b strings.Builder
	var open, hide []string
	for {
		t := z.Next()
		if t == xhtml.ErrorToken {
			break
		}
		tok := z.Token()
		switch t {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			if hasTag(removeContents, tok.Data) {
				if t != xhtml.SelfClosingTagToken && tok.Data != "embed" {
					hide = append(hide, tok.Data)
				}
				continue
			}
			if len(hide) > 0 || !hasTag(richTags, tok.Data) {
				continue
			}
			b.WriteByte('<')
			b.WriteString(tok.Data)
			for _, a := range tok.Attr {
				if a.Namespace != "" {
					continue
				}
				value, ok := attribute(tok.Data, a.Key, a.Val)
				if !ok {
					continue
				}
				b.WriteByte(' ')
				b.WriteString(a.Key)
				b.WriteString(`="`)
				b.WriteString(attrNewlines.Replace(html.EscapeString(value)))
				b.WriteByte('"')
			}
			if hasTag(voidTags, tok.Data) {
				b.WriteString(" />")
			} else {
				b.WriteByte('>')
				open = append(open, tok.Data)
			}
		case xhtml.EndTagToken:
			if len(hide) > 0 {
				if tok.Data == hide[len(hide)-1] {
					hide = hide[:len(hide)-1]
				}
				continue
			}
			for i := len(open) - 1; i >= 0; i-- {
				if open[i] == tok.Data {
					for j := len(open) - 1; j >= i; j-- {
						b.WriteString("</" + open[j] + ">")
					}
					open = open[:i]
					break
				}
			}
		case xhtml.TextToken:
			if len(hide) == 0 {
				b.WriteString(strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(tok.Data))
			}
		}
	}
	for i := len(open) - 1; i >= 0; i-- {
		b.WriteString("</" + open[i] + ">")
	}
	return b.String()
}

var safeCSSValue = regexp.MustCompile(`^[A-Za-z0-9# .%,+-]+$`)
var colorFunction = regexp.MustCompile(`^(?:rgba?|hsla?)\([0-9.% ,+-]+\)$`)

func attribute(tag, key, value string) (string, bool) {
	switch key {
	case "src", "href":
		if !(tag == "img" && key == "src" || tag == "a" && key == "href") {
			return "", false
		}
		u, err := url.Parse(value)
		if err != nil || value == "" || strings.Contains(value, `\`) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return "", false
		}
		switch strings.ToLower(u.Scheme) {
		case "", "http", "https":
			return value, true
		case "mailto", "tel":
			return value, tag == "a"
		}
	case "style":
		if !hasTag(" p span h1 h2 h3 h4 h5 h6 img table col ", tag) {
			return "", false
		}
		var safe []string
		for _, part := range strings.Split(value, ";") {
			k, v, _ := strings.Cut(part, ":")
			k = strings.TrimSpace(strings.ToLower(k))
			v = strings.TrimSpace(v)
			if hasTag(" color text-align width min-width display margin-left margin-right ", k) && (safeCSSValue.MatchString(v) || (k == "color" && colorFunction.MatchString(v))) {
				safe = append(safe, k+": "+v)
			}
		}
		return strings.Join(safe, "; "), len(safe) > 0
	case "target", "rel":
		return value, tag == "a"
	case "class":
		return value, tag == "code" || tag == "a"
	case "alt", "title", "height":
		return value, tag == "img"
	case "width":
		return value, tag == "img" || tag == "col"
	case "type", "start":
		return value, tag == "ol"
	case "span":
		return value, tag == "col"
	case "rowspan", "colspan", "colwidth":
		return value, tag == "td" || tag == "th"
	}
	return "", false
}

// Classic paragraph and line-break rules apply only to the storefront's rich
// text subset. Preserve preformatted text and don't wrap structural tags.
var preBlock = regexp.MustCompile(`(?s)<pre>.*?</pre>`)
var breaks = regexp.MustCompile(`<br />\s*<br />`)

const blocks = `(?:table|thead|tfoot|col|colgroup|tbody|tr|td|th|ul|ol|li|pre|blockquote|p|h[1-6]|hr)`

var blockOpen = regexp.MustCompile(`<` + blocks + `(?:\s[^>]*|)>`)
var blockClose = regexp.MustCompile(`</` + blocks + `>`)
var blank = regexp.MustCompile(`\n[\t \n]*\n`)
var blockAtStart = regexp.MustCompile(`^</?` + blocks + `(?:\s|>)`)
var blockAtEnd = regexp.MustCompile(`</?` + blocks + `(?:\s[^>]*|)>$`)

func paragraphs(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	var pre []string
	s = preBlock.ReplaceAllStringFunc(s, func(t string) string { pre = append(pre, t); return "<pre>" + strconv.Itoa(len(pre)-1) + "</pre>" })
	s = breaks.ReplaceAllString(s, "\n\n")
	s = blockOpen.ReplaceAllString(s, "\n\n$0")
	s = blockClose.ReplaceAllString(s, "$0\n\n")
	s = strings.ReplaceAll(s, "<hr />", "<hr />\n\n")
	var b strings.Builder
	for _, p := range blank.Split(s, -1) {
		p = strings.Trim(p, "\n")
		if strings.TrimSpace(p) == "" {
			continue
		}
		isBlock := blockAtStart.MatchString(p) || blockAtEnd.MatchString(p)
		if !isBlock {
			b.WriteString("<p>")
		}
		lines := strings.Split(p, "\n")
		for i, line := range lines {
			if i != 0 {
				if !strings.HasSuffix(lines[i-1], "<br />") && !blockAtEnd.MatchString(lines[i-1]) && !blockAtStart.MatchString(line) {
					b.WriteString("<br />")
				}
				b.WriteByte('\n')
			}
			b.WriteString(line)
		}
		if !isBlock {
			b.WriteString("</p>")
		}
		b.WriteByte('\n')
	}
	result := b.String()
	if len(pre) == 0 {
		return result
	}
	return preBlock.ReplaceAllStringFunc(result, func(t string) string {
		i, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(t, "<pre>"), "</pre>"))
		if err == nil && i >= 0 && i < len(pre) {
			return pre[i]
		}
		return t
	})
}
