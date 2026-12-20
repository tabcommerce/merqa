package settings

import (
	"html"
	"slices"
	"strings"
)

// checkoutHTMLTags are the elements a static content block's description
// keeps (the theme editor's rich text: paragraphs, line breaks, bold,
// italic, underline, lists and links). Every other element is dropped with
// its text kept, except checkoutHTMLRawText, whose content goes too.
var checkoutHTMLTags = map[string]bool{"p": true, "br": true, "strong": true, "b": true, "em": true, "i": true, "u": true, "ul": true, "ol": true, "li": true, "a": true}

var checkoutHTMLRawText = map[string]bool{"script": true, "style": true, "textarea": true, "title": true, "iframe": true, "noscript": true, "noembed": true, "noframes": true, "xmp": true, "template": true, "svg": true, "math": true, "object": true}

// checkoutHTMLDepth caps nesting; deeper elements are dropped (text kept).
const checkoutHTMLDepth = 16

// SanitizeCheckoutHTML is a static content block's description as the pages
// may draw it: text escaped, only checkoutHTMLTags kept, with no attributes
// except a link's href, which must be a store path or an https address
// (AccountURL; a link with any other href is unwrapped to its text);
// comments and the content of script-like elements dropped; every element
// closed in order. The shells trust this output (they draw it as HTML), so
// it is the only way stored rich text reaches a page.
func SanitizeCheckoutHTML(in string) string {
	return sanitizeCheckoutHTML(in, false)
}

// SanitizeCheckoutPolicyHTML additionally preserves document headings and
// tables. Policy links open separately to keep the checkout form in place.
// A policy without visible text has no checkout document.
func SanitizeCheckoutPolicyHTML(in string) string {
	body := sanitizeCheckoutHTML(in, true)
	if !checkoutHTMLHasText(body) {
		return ""
	}
	return body
}

var policyTags = map[string]bool{
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"table": true, "caption": true, "thead": true, "tbody": true, "tfoot": true, "tr": true, "th": true, "td": true,
}

func sanitizeCheckoutHTML(in string, policy bool) string {
	var out strings.Builder
	var open []string
	i := 0
	text := func(s string) { out.WriteString(html.EscapeString(html.UnescapeString(s))) }
	for i < len(in) {
		lt := strings.IndexByte(in[i:], '<')
		if lt < 0 {
			text(in[i:])
			break
		}
		text(in[i : i+lt])
		i += lt
		if strings.HasPrefix(in[i:], "<!--") {
			end := strings.Index(in[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		tag, next, ok := readTag(in, i)
		if !ok {
			// Not a tag: a literal "<".
			text("<")
			i++
			continue
		}
		i = next
		switch {
		case tag.bang:
			// A doctype or similar: dropped.
		case tag.closing:
			at := -1
			for k := len(open) - 1; k >= 0; k-- {
				if open[k] == tag.name {
					at = k
					break
				}
			}
			if at < 0 {
				continue
			}
			for k := len(open) - 1; k >= at; k-- {
				out.WriteString("</" + open[k] + ">")
			}
			open = open[:at]
		case checkoutHTMLRawText[tag.name]:
			if tag.selfClosing {
				continue
			}
			end := strings.Index(strings.ToLower(in[i:]), "</"+tag.name)
			if end < 0 {
				i = len(in)
				continue
			}
			i += end
			if gt := strings.IndexByte(in[i:], '>'); gt >= 0 {
				i += gt + 1
			} else {
				i = len(in)
			}
		case !checkoutHTMLTags[tag.name] && !(policy && policyTags[tag.name]):
		case tag.name == "br":
			out.WriteString("<br>")
		case len(open) >= checkoutHTMLDepth:
		case tag.name == "a":
			href := strings.TrimSpace(html.UnescapeString(tag.attrs["href"]))
			if slices.Contains(open, "a") || !safeContentURL(href) {
				continue
			}
			out.WriteString("<a")
			if policy {
				out.WriteString(` target="_blank" rel="noopener noreferrer"`)
			}
			out.WriteString(` href="` + html.EscapeString(href) + `">`)
			open = append(open, "a")
		default:
			if tag.selfClosing {
				continue
			}
			out.WriteString("<" + tag.name + ">")
			open = append(open, tag.name)
		}
	}
	for k := len(open) - 1; k >= 0; k-- {
		out.WriteString("</" + open[k] + ">")
	}
	return out.String()
}

// checkoutHTMLHasText reports whether sanitized HTML shows any text.
func checkoutHTMLHasText(sanitized string) bool {
	inTag := false
	for _, r := range sanitized {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag && r != ' ' && r != '\t' && r != '\n' && r != '\r' && r != ' ':
			return true
		}
	}
	return false
}

func safeContentURL(href string) bool {
	for _, r := range href {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return AccountURL(href)
}

type htmlTag struct {
	name                       string
	closing, selfClosing, bang bool
	attrs                      map[string]string
}

// readTag reads the tag starting at in[at] ('<'): its lower-case name, its
// attributes (quoted values may hold '>') and where it ends. ok is false
// when this is no tag (a "<" not followed by a name, or no closing '>').
func readTag(in string, at int) (htmlTag, int, bool) {
	var tag htmlTag
	i := at + 1
	if i < len(in) && in[i] == '!' {
		gt := strings.IndexByte(in[i:], '>')
		if gt < 0 {
			return tag, 0, false
		}
		tag.bang = true
		return tag, i + gt + 1, true
	}
	if i < len(in) && in[i] == '/' {
		tag.closing = true
		i++
	}
	start := i
	for i < len(in) && isTagNameByte(in[i]) {
		i++
	}
	if i == start || !isASCIILetter(in[start]) {
		return tag, 0, false
	}
	tag.name = strings.ToLower(in[start:i])
	tag.attrs = map[string]string{}
	for {
		for i < len(in) && isHTMLSpace(in[i]) {
			i++
		}
		if i >= len(in) {
			return tag, 0, false
		}
		switch in[i] {
		case '>':
			return tag, i + 1, true
		case '/':
			i++
			if i < len(in) && in[i] == '>' {
				tag.selfClosing = true
				return tag, i + 1, true
			}
			continue
		}
		nameStart := i
		for i < len(in) && !isHTMLSpace(in[i]) && in[i] != '=' && in[i] != '>' && in[i] != '/' {
			i++
		}
		name := strings.ToLower(in[nameStart:i])
		for i < len(in) && isHTMLSpace(in[i]) {
			i++
		}
		value := ""
		if i < len(in) && in[i] == '=' {
			i++
			for i < len(in) && isHTMLSpace(in[i]) {
				i++
			}
			if i >= len(in) {
				return tag, 0, false
			}
			if q := in[i]; q == '"' || q == '\'' {
				end := strings.IndexByte(in[i+1:], q)
				if end < 0 {
					return tag, 0, false
				}
				value = in[i+1 : i+1+end]
				i += end + 2
			} else {
				valueStart := i
				for i < len(in) && !isHTMLSpace(in[i]) && in[i] != '>' {
					i++
				}
				value = in[valueStart:i]
			}
		}
		if _, seen := tag.attrs[name]; name != "" && !seen {
			tag.attrs[name] = value
		}
	}
}

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

func isTagNameByte(b byte) bool { return isASCIILetter(b) || (b >= '0' && b <= '9') || b == '-' }

func isHTMLSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' }
