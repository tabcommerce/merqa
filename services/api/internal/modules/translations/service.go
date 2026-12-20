// Package translations manages merchant object and theme translations in PostgreSQL. A store's
// translation fields are its own: they are written under the store's native source, the rows Storefront
// projects by store.
package translations

import (
	"context"
	"sort"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/themes"
)

type Deps struct {
	DB *pgxpool.Pool

	Themes *themes.Service
	Audit  *audit.Log
}

type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

// Types are the translatable object types.
const Types = "product,collection,merqa_collection,page,post,menu_item,product_option,product_option_value,metafield_definition,metafield_value,image,checkout"

type TranslationField struct {
	Fallback string  `json:"fallback,omitempty" doc:"The effective localized wording after clearing this override"`
	Field    string  `json:"field"`
	HTML     bool    `json:"html"`
	Source   string  `json:"source" doc:"The current text in the site language"`
	Value    *string `json:"value" doc:"The translation; null falls back to the source"`
	Outdated bool    `json:"outdated" doc:"The source changed after this translation was saved"`
}

type Translation struct {
	ObjectType string             `json:"object_type"`
	ObjectID   int64              `json:"object_id"`
	Locale     string             `json:"locale"`
	Version    string             `json:"version"`
	Fields     []TranslationField `json:"fields"`
}

// TranslationStatus is one object in the translation workspace.
type TranslationStatus struct {
	ObjectID   int64  `json:"object_id"`
	Title      string `json:"title" doc:"Source title"`
	Subtitle   string `json:"subtitle" doc:"Context such as the menu of a menu item"`
	Fields     int    `json:"fields" doc:"Fields with source text"`
	Translated int    `json:"translated" doc:"Of those, fields with a translation"`
	Outdated   bool   `json:"outdated" doc:"A translation's source changed since it was saved"`
}

type TranslationList struct {
	Items   []TranslationStatus `json:"items"`
	HasMore bool                `json:"has_more"`
}

// List is one page of objects of a type with their status in locale.
func (s *Service) List(ctx context.Context, store uuid.UUID, objectType, locale, query string, page, perPage int) (TranslationList, error) {
	if objectType == "checkout" {
		return s.checkoutList(ctx, store, locale, query, page, perPage)
	}
	if catalogType(objectType) != "" && s.deps.DB != nil {
		return s.catalogList(ctx, store, objectType, locale, query, page, perPage)
	}
	return TranslationList{}, ErrScopeUnavailable
}

func (s *Service) Get(ctx context.Context, store uuid.UUID, objectType string, id int64, locale string) (Translation, error) {
	if catalogType(objectType) != "" && s.deps.DB != nil {
		return s.catalogEdit(ctx, store, objectType, id, locale, "", nil)
	} else if objectType == "checkout" {
		return s.checkout(ctx, store, id, locale, false, "", nil)
	}
	return Translation{}, ErrScopeUnavailable
}

func (s *Service) Save(ctx context.Context, a audit.Actor, objectType string, id int64, locale, version string, values map[string]*string) (Translation, error) {
	return s.save(ctx, a, objectType, id, locale, version, values, false)
}
func (s *Service) save(ctx context.Context, a audit.Actor, objectType string, id int64, locale, version string, values map[string]*string, primary bool) (Translation, error) {
	var out Translation
	var err error
	if objectType == "checkout" {
		if len(values) == 0 || locale == "" || version == "" {
			return out, ErrInvalidField
		}
		out, err = s.checkout(ctx, a.StoreID, id, locale, primary, version, values)
	} else if catalogType(objectType) != "" && s.deps.DB != nil {
		if len(values) == 0 {
			return out, ErrInvalidField
		}
		out, err = s.catalogEdit(ctx, a.StoreID, objectType, id, locale, version, values)
	} else {
		return out, ErrScopeUnavailable
	}
	// Audit which fields changed, not the translated text itself.
	fields := make([]string, 0, len(values))
	for field := range values {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	if s.deps.Audit != nil {
		s.deps.Audit.Record(ctx, a, audit.Write{Action: "translation.update", ResourceType: objectType, ResourceID: strconv.FormatInt(id, 10), Request: map[string]any{"locale": locale, "fields": fields}}, err)
	}
	return out, err
}
