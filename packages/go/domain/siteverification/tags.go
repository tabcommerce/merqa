// Package siteverification describes the public ownership tags supported by Domains.
package siteverification

import (
	"errors"
	"html"
	"regexp"
	"strings"
)

const PerPlatform = 5

type Tag struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

var platforms = map[string]string{"google-site-verification": "google", "facebook-domain-verification": "meta", "p:domain_verify": "pinterest", "msvalidate.01": "microsoft"}

func Platform(name string) string { return platforms[name] }

func Name(platform string) string {
	for name, p := range platforms {
		if platform == p {
			return name
		}
	}
	return ""
}

const attribute = `(name|content)[\t\n\f\r ]*=[\t\n\f\r ]*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>\x60]+))`

var element = regexp.MustCompile(`(?i)^<meta[\t\n\f\r ]+` + attribute + `[\t\n\f\r ]+` + attribute + `[\t\n\f\r ]*/?>$`)
var token = regexp.MustCompile(`^[A-Za-z0-9_./:+-]+={0,2}$`)
var scriptScheme = regexp.MustCompile(`(?i)^(javascript|data|vbscript):`)

var ErrInvalid = errors.New("Use a supported verification tag or choose its platform and enter the content value.")

func (t Tag) Valid() bool {
	return Platform(t.Name) != "" && len(t.Content) <= 256 && token.MatchString(t.Content) && !scriptScheme.MatchString(t.Content)
}

func Parse(platform, value string) (Tag, error) {
	if len(value) > 1024 {
		return Tag{}, ErrInvalid
	}
	value = strings.TrimSpace(value)
	tag := Tag{Name: Name(platform), Content: value}
	if strings.HasPrefix(value, "<") {
		fields := element.FindStringSubmatch(value)
		if fields == nil || strings.EqualFold(fields[1], fields[5]) {
			return Tag{}, ErrInvalid
		}
		attrs := map[string]string{}
		for _, i := range []int{1, 5} {
			attrs[strings.ToLower(fields[i])] = html.UnescapeString(fields[i+1] + fields[i+2] + fields[i+3])
		}
		tag = Tag{Name: strings.ToLower(attrs["name"]), Content: attrs["content"]}
		if platform != "" && platform != Platform(tag.Name) {
			return Tag{}, ErrInvalid
		}
	}
	if !tag.Valid() {
		return Tag{}, ErrInvalid
	}
	return tag, nil
}

// Head revalidates manifest data at the HTML boundary, including data from earlier publishers.
func Head(tags []Tag) string {
	var b strings.Builder
	seen := map[Tag]bool{}
	for _, tag := range tags {
		if !tag.Valid() || seen[tag] {
			continue
		}
		seen[tag] = true
		b.WriteString(`<meta name="` + html.EscapeString(tag.Name) + `" content="` + html.EscapeString(tag.Content) + `">`)
	}
	return b.String()
}
