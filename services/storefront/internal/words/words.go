// Package words is the storefront engine's own shopper sentences in the languages the engine ships: why a cart, a
// checkout or an account refused something. Code writes the English sentence; a language that lacks it reads English.
// What a theme prints itself lives in the theme's locale files instead.
package words

import (
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	platformhttp "tabcommerce.io/platform/http"
)

//go:embed locales/*.json
var files embed.FS

// catalogs is language → English sentence → translation.
var catalogs = load()

func load() map[string]map[string]string {
	out := map[string]map[string]string{}
	entries, err := files.ReadDir("locales")
	if err != nil {
		panic(err)
	}
	for _, entry := range entries {
		body, err := files.ReadFile(path.Join("locales", entry.Name()))
		if err != nil {
			panic(err)
		}
		catalog := map[string]string{}
		if err := json.Unmarshal(body, &catalog); err != nil {
			panic(fmt.Errorf("%s: %w", entry.Name(), err))
		}
		out[strings.TrimSuffix(entry.Name(), ".json")] = catalog
	}
	return out
}

// Say is an English sentence in a locale ("de_DE", "zh-CN"); args fill its numbered verbs (%[1]s).
func Say(locale, english string, args ...any) string {
	language, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(locale, "_", "-")), "-")
	text := english
	if said := catalogs[language][english]; said != "" {
		text = said
	}
	if len(args) == 0 {
		return text
	}
	return fmt.Sprintf(text, args...)
}

// Errors is the API transformer that says an error's sentences in the request's `locale`.
func Errors(ctx huma.Context, _ string, v any) (any, error) {
	failure, ok := v.(*platformhttp.HumaErrorEnvelope)
	if !ok {
		return v, nil
	}
	locale := ctx.Query("locale")
	said := *failure
	said.ErrorBody.Message = Say(locale, failure.ErrorBody.Message)
	said.ErrorBody.Details = make([]platformhttp.ErrorDetail, len(failure.ErrorBody.Details))
	for i, detail := range failure.ErrorBody.Details {
		detail.Message = Say(locale, detail.Message)
		said.ErrorBody.Details[i] = detail
	}
	return &said, nil
}
