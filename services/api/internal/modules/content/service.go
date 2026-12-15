// Package content manages the store’s editorial content, navigation and collections.
package content

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type Deps struct {
	Library *media.Library
	DB      postgres.DB
	Audit   *audit.Log
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

type CollectionRules struct {
	Match      string                `json:"match" enum:"all,any"`
	Conditions []CollectionCondition `json:"conditions" maxItems:"20" doc:"Conditions for automatic membership"`
}

type CollectionCondition struct {
	Field        string `json:"field" enum:"product_type,vendor,tag,brand,title,price,on_sale,stock_status,metafield"`
	Operator     string `json:"operator" enum:"eq,neq,contains,not_contains,gt,gte,lt,lte,is_true,is_false,starts_with,before,after"`
	Value        string `json:"value" maxLength:"200" doc:"Empty for on_sale. price: a decimal; stock_status: instock, outofstock or onbackorder. metafield: text, an exact integer/decimal string, or true/false, as the definition's type requires"`
	DefinitionID string `json:"definition_id,omitempty" doc:"Reserved; omit for product metafield conditions."`
	MetafieldKey string `json:"metafield_key,omitempty" pattern:"^[a-z][a-z0-9_]{0,63}[.][a-z][a-z0-9_]{0,63}$"`
	Disabled     bool   `json:"disabled,omitempty" readOnly:"true" doc:"The referenced product definition was deleted."`
}

type CollectionSource struct {
	ProductIDs         []int64          `json:"product_ids" doc:"New selections are limited to 5000 by Woo; existing oversized manual selections may be retained or reduced."`
	ExcludedProductIDs []int64          `json:"excluded_product_ids" maxItems:"5000"`
	Rules              *CollectionRules `json:"rules,omitempty"`
}

type CollectionSettings struct {
	Sources           []CollectionSource `json:"sources,omitempty" minItems:"1" maxItems:"8"`
	SortOrder         string             `json:"sort_order,omitempty" enum:"title_asc,title_desc,newest,oldest"`
	Mode              string             `json:"mode" enum:"manual,automated"`
	StorefrontVisible bool               `json:"storefront_visible"`
	ProductIDs        []int64            `json:"product_ids" doc:"New selections are limited to 5000 by Woo; existing oversized manual selections may be retained or reduced."`
	Rules             *CollectionRules   `json:"rules,omitempty"`
	Syncing           bool               `json:"syncing,omitempty" readOnly:"true"`
}

type ContentInput struct {
	Collection *CollectionSettings `json:"collection,omitempty"`

	TemplateSuffix *string `json:"template_suffix,omitempty" maxLength:"100" pattern:"^[a-z0-9_-]*$"`
	BlogID         *int64  `json:"blog_id,omitempty" minimum:"0"`
	// Search listing (pages, articles, blogs, collections): omitted keeps, empty clears.
	SEOTitle       *string `json:"seo_title,omitempty" maxLength:"70" pattern:"^[^\\x00-\\x1F\\x7F]*$" doc:"Search title override; empty uses the title. One line, at most 70 characters."`
	SEODescription *string `json:"seo_description,omitempty" maxLength:"320" pattern:"^[^\\x00-\\x1F\\x7F]*$" doc:"Meta description override; empty uses the storefront fallback (storefront-seo.md). One line, at most 320 characters."`
	Title          string  `json:"title" minLength:"1" maxLength:"200"`
	Slug           string  `json:"slug" maxLength:"200"`
	Content        string  `json:"content" maxLength:"200000"`
	Excerpt        string  `json:"excerpt" maxLength:"5000"`
	Status         string  `json:"status" enum:"publish,draft,pending,private"`
	ImageID        int64   `json:"image_id" minimum:"0"`
}
type ContentEntry struct {
	Collection     *CollectionSettings `json:"collection,omitempty"`
	TemplateSuffix string              `json:"template_suffix"`
	BlogID         int64               `json:"blog_id"`
	BlogTitle      string              `json:"blog_title"`
	SEOTitle       string              `json:"seo_title" doc:"Stored search title override; empty when none"`
	SEODescription string              `json:"seo_description" doc:"Stored meta description override; empty when none"`
	ID             int64               `json:"id"`
	Title          string              `json:"title"`
	Slug           string              `json:"slug"`
	Content        string              `json:"content"`
	Excerpt        string              `json:"excerpt"`
	Status         string              `json:"status"`
	ImageID        int64               `json:"image_id"`
	ImageURL       string              `json:"image_url"`
	Version        string              `json:"version"`
	URL            string              `json:"url"`
	Modified       string              `json:"modified"`
	Count          int                 `json:"count"`
}
type ContentList struct {
	Items []ContentEntry `json:"items"`
	Total int            `json:"total"`
	Pages int            `json:"pages"`
}
type BlogSettings struct {
	PageID     int64  `json:"page_id"`
	HomePageID int64  `json:"home_page_id"`
	Version    string `json:"version"`
	URL        string `json:"url"`
}
type BlogInput struct {
	PageID          int64  `json:"page_id" minimum:"1"`
	HomePageID      int64  `json:"home_page_id" minimum:"1"`
	ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
}

func entryKind(kind string) bool { return kind == "pages" || kind == "articles" || kind == "blogs" }

func readEntries(ctx context.Context, queries *sqlc.Queries, args sqlc.ReadContentEntriesParams) (ContentList, error) {
	row, err := queries.ReadContentEntries(ctx, args)
	if err != nil {
		return ContentList{}, err
	}
	out := ContentList{Total: int(row.Total), Pages: int((row.Total + int64(args.PageSize) - 1) / int64(args.PageSize))}
	if err = json.Unmarshal(row.Items, &out.Items); err != nil {
		return ContentList{}, err
	}
	return plainTitles(out), nil
}

func (s *Service) List(ctx context.Context, store uuid.UUID, kind, q, status string, page, per int, blog int64) (ContentList, error) {
	if entryKind(kind) {
		return readEntries(ctx, sqlc.New(s.deps.DB), sqlc.ReadContentEntriesParams{Kind: strings.TrimSuffix(kind, "s"), PageSize: int32(per), PageOffset: int64(page-1) * int64(per), Search: q, Status: status, BlogID: blog})
	}
	return catalogEntries(ctx, sqlc.New(s.deps.DB), sqlc.ReadCatalogContentParams{Kind: kind, Search: q, PageSize: int32(per), PageOffset: int64(page-1) * int64(per)})

}
func (s *Service) Get(ctx context.Context, store uuid.UUID, kind string, id int64) (ContentEntry, error) {
	if entryKind(kind) {
		rows, err := readEntries(ctx, sqlc.New(s.deps.DB), sqlc.ReadContentEntriesParams{Kind: strings.TrimSuffix(kind, "s"), PageSize: 1, EntryID: id})
		if err != nil {
			return ContentEntry{}, err
		}
		if id <= 0 || len(rows.Items) == 0 {
			return ContentEntry{}, &adminerr.Error{Status: 404, Message: "Content entry not found."}
		}
		return rows.Items[0], nil
	}
	return catalogEntry(ctx, sqlc.New(s.deps.DB), store, kind, id)
}
func (s *Service) Save(ctx context.Context, a audit.Actor, kind string, id int64, version, key string, in ContentInput) (ContentEntry, error) {
	if entryKind(kind) {
		return s.saveEntry(ctx, a, strings.TrimSuffix(kind, "s"), id, version, key, in)
	}
	return s.saveTerm(ctx, a, kind, id, version, key, in)
}
func (s *Service) Delete(ctx context.Context, a audit.Actor, kind string, id int64, version string) error {
	if entryKind(kind) {
		return s.deleteEntry(ctx, a, strings.TrimSuffix(kind, "s"), id, version)
	}
	return s.deleteTerm(ctx, a, kind, id, version)
}
func summary(e ContentEntry) any {
	return map[string]any{"title": e.Title, "status": e.Status, "slug": e.Slug, "image_id": e.ImageID, "version": e.Version, "template_suffix": e.TemplateSuffix, "seo_title": e.SEOTitle, "seo_description": e.SEODescription}
}
func (s *Service) Blog(ctx context.Context, store uuid.UUID) (BlogSettings, error) {
	return readBlog(ctx, sqlc.New(s.deps.DB), store)
}
func readBlog(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (BlogSettings, error) {
	row, err := q.ReadBlogSettings(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return BlogSettings{}, err
	}
	return BlogSettings{PageID: row.PageID, HomePageID: row.HomePageID, URL: row.Url, Version: fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%d", row.PageID, row.HomePageID))))}, nil
}
func (s *Service) SaveBlog(ctx context.Context, a audit.Actor, in BlogInput) (BlogSettings, error) {
	var before, out BlogSettings
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.InitNativeSettings(ctx); err != nil {
			return err
		}
		if _, err := q.LockNativeSettings(ctx); err != nil {
			return err
		}
		var err error
		before, err = readBlog(ctx, q, a.StoreID)
		if err != nil {
			return err
		}
		if before.Version != in.ExpectedVersion {
			return &adminerr.ConflictError{}
		}
		n, err := q.SaveBlogSettings(ctx, sqlc.SaveBlogSettingsParams{PageID: in.PageID, HomeID: in.HomePageID})
		if err != nil {
			return err
		}
		if n != 1 {
			return termInvalid("Choose distinct published pages for the blog and homepage.")
		}
		out, err = readBlog(ctx, q, a.StoreID)
		return err
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "blog.update", ResourceType: "blog", Request: in, Before: before, After: out}, err)
	return out, err
}

// WordPress stores term names HTML-escaped ("Kiln &amp; Grain"); titles reach
// the admin as plain text, like product names (products/types.go).
func plainTitle(e ContentEntry) ContentEntry {
	e.Title, e.BlogTitle = html.UnescapeString(e.Title), html.UnescapeString(e.BlogTitle)
	return e
}

func plainTitles(l ContentList) ContentList {
	for i := range l.Items {
		l.Items[i] = plainTitle(l.Items[i])
	}
	return l
}
