package storefront

import (
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"

	"tabcommerce.io/domain/storefront/data"
	themevalues "tabcommerce.io/themeproto/values"
)

// descriptionSnippet uses visible text and limits the result by Unicode
// characters. Tags separate adjacent text and entities are decoded once.
func descriptionSnippet(source string) string {
	if source == "" {
		return ""
	}
	z := html.NewTokenizer(strings.NewReader(source))
	var text []rune
	var skip string
	space := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return string(text)
		case html.StartTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "script", "style", "template", "noscript":
				if skip == "" {
					skip = string(name)
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if string(name) == skip {
				skip = ""
			}
		case html.TextToken:
			if skip != "" {
				continue
			}
			for _, r := range string(z.Text()) {
				if unicode.IsSpace(r) {
					space = len(text) > 0
					continue
				}
				if space {
					if len(text) >= 159 {
						return string(text)
					}
					text = append(text, ' ')
					space = false
				}
				text = append(text, r)
				if len(text) == 160 {
					return string(text)
				}
			}
			space = len(text) > 0
		}
	}
}

func pageImage(page *data.PageData, origin string) themevalues.Image {
	var img *data.Image
	switch {
	case page.Product != nil && len(page.Product.Images) > 0:
		img = &page.Product.Images[0]
	case page.Collection != nil:
		img = page.Collection.Image
	case page.Article != nil:
		img = page.Article.Image
	}
	if img == nil || img.Src == "" {
		return nil
	}
	base, err := url.Parse(origin)
	if err != nil {
		return nil
	}
	u, err := base.Parse(img.Src)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	out := ImageDrop(img)
	out["src"] = u.String()
	return out
}
