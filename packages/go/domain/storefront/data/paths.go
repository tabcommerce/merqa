package data

import (
	"net/url"
	"strings"
)

// ContentPath splits a theme data path into its resource kind, parent blog
// (articles only) and handle. Never resolve a handle outside its namespace.
func ContentPath(path string) (kind, blog, handle string) {
	root, rest, _ := strings.Cut(path, "/")
	first, second, nested := strings.Cut(rest, "/")
	if first == "" {
		return
	}
	switch {
	case root == "pages" && !nested:
		return "page", "", first
	case root == "blogs" && !nested:
		return "blog", "", first
	case root == "blogs" && second != "" && !strings.Contains(second, "/"):
		return "article", first, second
	}
	return
}

func PagePath(handle string) string          { return "/pages/" + url.PathEscape(handle) }
func BlogPath(handle string) string          { return "/blogs/" + url.PathEscape(handle) }
func ArticlePath(blog, handle string) string { return BlogPath(blog) + "/" + url.PathEscape(handle) }
func ObjectPath(typ, handle string) string   { return PagePath(typ) + "/" + url.PathEscape(handle) }
func ProductPath(handle string) string       { return "/products/" + url.PathEscape(handle) }
func CollectionPath(handle string) string    { return "/collections/" + url.PathEscape(handle) }
