package content

import (
	"html"
	"strings"

	htmlnode "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Admin pages and articles use rich HTML. Parse fragments before filtering so
// character references in links have the same meaning as in the browser.
func CleanRichHTML(raw string) (string, error) {
	nodes, err := htmlnode.ParseFragment(strings.NewReader(raw), &htmlnode.Node{Type: htmlnode.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, n := range nodes {
		writeEntryNode(&out, n)
	}
	return out.String(), nil
}
func writeEntryNode(out *strings.Builder, n *htmlnode.Node) {
	if n.Type == htmlnode.TextNode {
		out.WriteString(html.EscapeString(n.Data))
		return
	}
	if n.Type != htmlnode.ElementNode || n.Namespace != "" {
		return
	}
	switch n.Data {
	case "script", "style", "iframe", "template", "textarea", "object", "embed", "noscript":
		return
	case "p", "a", "img", "br", "hr", "ul", "ol", "li", "div", "span", "strong", "b", "i", "em", "u", "s", "del", "pre", "code", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6", "table", "thead", "tbody", "tfoot", "tr", "td", "th", "figure", "figcaption", "sup", "sub", "details", "summary", "dl", "dt", "dd":
		out.WriteByte('<')
		out.WriteString(n.Data)
		for _, attr := range n.Attr {
			if attr.Namespace != "" {
				continue
			}
			allowed := attr.Key == "title" || attr.Key == "class" || n.Data == "img" && attr.Key == "alt" ||
				n.Data == "a" && attr.Key == "href" && customMenuURL(attr.Val) ||
				n.Data == "img" && attr.Key == "src" && customMenuURL(attr.Val) && (strings.HasPrefix(attr.Val, "/") || strings.HasPrefix(attr.Val, "https://") || strings.HasPrefix(attr.Val, "http://"))
			if allowed {
				out.WriteByte(' ')
				out.WriteString(attr.Key)
				out.WriteString("=\"")
				out.WriteString(html.EscapeString(attr.Val))
				out.WriteByte('"')
			}
		}
		out.WriteByte('>')
		if n.Data == "img" || n.Data == "hr" || n.Data == "br" {
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			writeEntryNode(out, child)
		}
		out.WriteString("</")
		out.WriteString(n.Data)
		out.WriteByte('>')
	default:
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			writeEntryNode(out, child)
		}
	}
}
