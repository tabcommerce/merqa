package refs

import (
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// CustomRichText converts the stored typed document, never stored HTML, through
// a fixed tag/attribute whitelist. It is also safe against malformed old rows.
func CustomRichText(value interface{}) (string, error) {
	budget := 2000
	var node func(interface{}, int) (string, error)
	node = func(v interface{}, depth int) (string, error) {
		budget--
		if depth > 32 || budget < 0 {
			return "", fmt.Errorf("rich text budget exceeded")
		}
		m, ok := v.(map[string]interface{})
		if !ok {
			return "", fmt.Errorf("invalid rich text node")
		}
		typ, _ := m["type"].(string)
		attrs, _ := m["attrs"].(map[string]interface{})
		var body strings.Builder
		if typ == "text" {
			text, ok := m["text"].(string)
			if !ok {
				return "", fmt.Errorf("invalid rich text")
			}
			body.WriteString(html.EscapeString(text))
		}
		if content, ok := m["content"].([]interface{}); ok {
			for _, child := range content {
				s, err := node(child, depth+1)
				if err != nil {
					return "", err
				}
				body.WriteString(s)
			}
		}
		result := body.String()
		tags := map[string]string{"doc": "", "text": "", "paragraph": "p", "blockquote": "blockquote", "bulletList": "ul", "orderedList": "ol", "listItem": "li", "codeBlock": "pre", "table": "table", "tableRow": "tr", "tableHeader": "th", "tableCell": "td"}
		if typ == "heading" {
			level, err := strconv.Atoi(fmt.Sprint(attrs["level"]))
			if err != nil || level < 1 || level > 6 {
				return "", fmt.Errorf("invalid heading")
			}
			tags[typ] = fmt.Sprintf("h%d", int(level))
		}
		switch typ {
		case "hardBreak":
			result = "<br>"
		case "horizontalRule":
			result = "<hr>"
		case "image":
			src, _ := attrs["src"].(string)
			alt, _ := attrs["alt"].(string)
			if !CustomDataURL(src, true) {
				return "", fmt.Errorf("invalid image URL")
			}
			result = `<img src="` + html.EscapeString(src) + `" alt="` + html.EscapeString(alt) + `" loading="lazy">`
		default:
			tag, ok := tags[typ]
			if !ok {
				return "", fmt.Errorf("unsupported rich text node")
			}
			if tag != "" {
				result = "<" + tag + ">" + result + "</" + tag + ">"
			}
		}
		if marks, ok := m["marks"].([]interface{}); ok {
			for _, raw := range marks {
				mark, ok := raw.(map[string]interface{})
				if !ok {
					return "", fmt.Errorf("invalid rich text mark")
				}
				mt, _ := mark["type"].(string)
				tag := map[string]string{"bold": "strong", "italic": "em", "underline": "u", "strike": "s", "code": "code"}[mt]
				if tag != "" {
					result = "<" + tag + ">" + result + "</" + tag + ">"
				} else if mt == "link" {
					a, _ := mark["attrs"].(map[string]interface{})
					href, _ := a["href"].(string)
					if !CustomDataURL(href, false) {
						return "", fmt.Errorf("invalid link URL")
					}
					result = `<a href="` + html.EscapeString(href) + `" rel="noopener noreferrer">` + result + `</a>`
				} else if mt != "textStyle" {
					return "", fmt.Errorf("unsupported rich text mark")
				}
			}
		}
		return result, nil
	}
	m, ok := value.(map[string]interface{})
	if !ok || m["type"] != "doc" {
		return "", fmt.Errorf("invalid rich text document")
	}
	return node(value, 0)
}

// CustomDataURL mirrors the stored field protocol whitelist. Images have a
// narrower policy than navigational links, and credentials are never allowed.
func CustomDataURL(s string, image bool) bool {
	if len(s) > 2048 || strings.ContainsAny(s, "\\") || strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto", "tel", "sms":
		return !image && (u.Opaque != "" || u.Path != "")
	case "":
		return image && u.Host == "" && strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//")
	}
	return false
}
