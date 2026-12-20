package data

import (
	"html"
	"html/template"
	"net/url"
	"strings"

	nethtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func (shop Shop) RegistrationPrivacyNotice() template.HTML {
	return privacyNoticeHTML(shop.RegistrationNoticeHTML)
}

func (shop Shop) CheckoutPrivacyNotice() template.HTML {
	return privacyNoticeHTML(shop.CheckoutNoticeHTML)
}

// privacyNoticeHTML rebuilds the small inline fragment allowed in commerce-settings.md.
func privacyNoticeHTML(fragment string) template.HTML {
	return template.HTML(strings.ReplaceAll(CanonicalPrivacyNotice(fragment), "\n", "<br>"))
}

var noticeText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// CanonicalPrivacyNotice serializes allowed inline markup with text-node newlines,
// before a theme chooses its visual line breaks. Quotes are literal in text nodes.
func CanonicalPrivacyNotice(fragment string) string {
	return renderNotice(fragment, nil)
}

// ResolvePrivacyNotice expands policy references in text nodes only. A
// missing policy retains its label without advertising an unpublished URL.
func ResolvePrivacyNotice(fragment string, policies []Policy, privacyLabel, termsLabel string) string {
	links := map[string]string{"privacy": html.EscapeString(privacyLabel), "terms": html.EscapeString(termsLabel)}
	for _, p := range policies {
		if _, known := links[p.Type]; known && validNoticeHref(p.URL) {
			links[p.Type] = `<a href="` + html.EscapeString(p.URL) + `">` + html.EscapeString(p.Title) + `</a>`
		}
	}
	return renderNotice(fragment, strings.NewReplacer("[privacy_policy]", links["privacy"], "[terms]", links["terms"]))
}

func renderNotice(fragment string, policies *strings.Replacer) string {
	if fragment == "" {
		return ""
	}
	nodes, err := nethtml.ParseFragment(strings.NewReader(fragment), &nethtml.Node{Type: nethtml.ElementNode, DataAtom: atom.Div, Data: "div"})
	if err != nil {
		return ""
	}
	var out strings.Builder
	paragraphBreak := false
	markParagraph := func() { paragraphBreak = out.Len() > 0 }
	writeInline := func(markup string) {
		if paragraphBreak {
			out.WriteString("\n\n")
			paragraphBreak = false
		}
		out.WriteString(markup)
	}
	var write func(*nethtml.Node)
	write = func(n *nethtml.Node) {
		if n.Type == nethtml.TextNode {
			if paragraphBreak && strings.Trim(n.Data, " \t\r\n") == "" {
				return
			}
			text := noticeText.Replace(n.Data)
			if policies != nil {
				for parent := n.Parent; parent != nil; parent = parent.Parent {
					if parent.DataAtom == atom.A {
						writeInline(text)
						return
					}
				}
				text = policies.Replace(text)
			}
			writeInline(text)
			return
		}
		if n.Type != nethtml.ElementNode || n.Namespace != "" {
			return
		}
		switch n.DataAtom {
		case atom.Script, atom.Style, atom.Iframe, atom.Template, atom.Noscript, atom.Object, atom.Textarea, atom.Title:
			return
		case atom.P, atom.Div:
			markParagraph()
			defer markParagraph()
		case atom.Br:
			writeInline("\n")
			return
		case atom.Strong, atom.Em:
			writeInline("<" + n.Data + ">")
			defer out.WriteString("</" + n.Data + ">")
		case atom.A:
			for _, attr := range n.Attr {
				if attr.Key == "href" && validNoticeHref(attr.Val) {
					writeInline(`<a href="` + html.EscapeString(attr.Val) + `">`)
					defer out.WriteString("</a>")
					break
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			write(child)
		}
	}
	for _, node := range nodes {
		write(node)
	}
	return out.String()
}

func validNoticeHref(href string) bool {
	if href == "" || strings.Contains(href, `\`) || strings.HasPrefix(href, "//") || strings.IndexFunc(href, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 {
		return false
	}
	u, err := url.Parse(href)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "":
		return u.Host == ""
	case "http", "https":
		return u.Hostname() != ""
	case "mailto", "tel":
		return u.Opaque != ""
	default:
		return false
	}
}
