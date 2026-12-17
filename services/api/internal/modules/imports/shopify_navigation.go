package imports

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"tabcommerce.io/api/internal/modules/content"
)

const shopMenuFields = `title handle items { title url items { title url items { title url } } }`

type shopMenuLink struct {
	Title, URL string
	Items      []shopMenuLink
}

// Preserve external links. Own-store links become relative so a domain change
// does not send the shopper back to the original shop.
func shopMenu(raw json.RawMessage, primary, original string) (shopItem, error) {
	var menu struct {
		shopRef
		Title, Handle string
		Items         []shopMenuLink
	}
	if json.Unmarshal(raw, &menu) != nil || menu.Title == "" || menu.Handle == "" || menu.Items == nil {
		return nil, sourceFailure(SourceInvalid)
	}
	item := shopItem{"id": menu.id("Menu"), "title": menu.Title, "slug": menu.Handle}
	links := []content.MenuItem{}
	var add func([]shopMenuLink, string, int) bool
	add = func(rows []shopMenuLink, parent string, depth int) bool {
		for _, row := range rows {
			if depth > 3 || len(links) >= 200 || strings.TrimSpace(row.Title) == "" {
				return false
			}
			u, err := url.Parse(row.URL)
			if err != nil || u.User != nil {
				return false
			}
			if (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && (strings.EqualFold(u.Host, primary) || strings.EqualFold(u.Host, original)) {
				u.Scheme, u.Host = "", ""
				if u.Path == "" {
					u.Path = "/"
				}
				row.URL = u.String()
			}
			if !content.ValidMenuLink(row.URL) {
				return false
			}
			key := "link_" + strconv.Itoa(len(links)+1)
			links = append(links, content.MenuItem{Key: key, ParentKey: parent, Title: row.Title, Kind: "custom", URL: row.URL})
			if !add(row.Items, key, depth+1) {
				return false
			}
		}
		return true
	}
	if !add(menu.Items, "", 1) {
		item["skip"] = "unsupported_menu"
	} else {
		item["items"] = links
	}
	return item, nil
}
