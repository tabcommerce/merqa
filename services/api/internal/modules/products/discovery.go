package products

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/domain/storefront/data"
)

type DiscoveryFilter struct {
	Key    string            `json:"key" minLength:"1" maxLength:"160"`
	Label  string            `json:"label" maxLength:"80"`
	Labels map[string]string `json:"labels,omitempty"`
}
type AvailableFilter struct {
	Key          string `json:"key"`
	Kind         string `json:"kind" enum:"standard,option,metafield"`
	DefaultLabel string `json:"default_label"`
	Type         string `json:"type" enum:"text,number,price"`
	Ready        bool   `json:"ready"`
	Status       string `json:"status" enum:"ready,disabled,private"`
}
type DiscoveryLocales struct {
	SourceLocale string   `json:"source_locale"`
	Configured   []string `json:"configured"`
}
type QueryBoost struct {
	Locale     string  `json:"locale" maxLength:"20"`
	Query      string  `json:"query" minLength:"2" maxLength:"100"`
	ProductIDs []int64 `json:"product_ids" minItems:"1" maxItems:"20"`
}
type DiscoverySettings struct {
	Filters          []DiscoveryFilter `json:"filters"`
	Boosts           []QueryBoost      `json:"boosts"`
	AvailableFilters []AvailableFilter `json:"available_filters"`
	Locales          DiscoveryLocales  `json:"locales"`
	Version          string            `json:"version"`
}
type DiscoveryInput struct {
	Filters         []DiscoveryFilter `json:"filters" maxItems:"25"`
	Boosts          []QueryBoost      `json:"boosts" maxItems:"50"`
	ExpectedVersion string            `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
}

func (s *Service) Discovery(ctx context.Context, store uuid.UUID) (DiscoverySettings, error) {
	return readDiscovery(ctx, sqlc.New(s.deps.DB), store)
}

type discoveryConfig struct {
	Filters []DiscoveryFilter `json:"filters"`
	Boosts  []QueryBoost      `json:"boosts"`
}

func digest(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }
func readDiscovery(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (DiscoverySettings, error) {
	row, err := q.ReadDiscoveryOptions(ctx)
	if err != nil {
		return DiscoverySettings{}, err
	}
	c := discoveryConfig{Filters: []DiscoveryFilter{{Key: "availability"}, {Key: "price"}}, Boosts: []QueryBoost{}}
	if err = json.Unmarshal(row.Config, &c); err != nil {
		return DiscoverySettings{}, err
	}
	locales := DiscoveryLocales{SourceLocale: "en_US", Configured: []string{"en_US"}}
	var markets []struct {
		Languages []string
		Primary   bool
	}
	if err = json.Unmarshal(row.Markets, &markets); err != nil {
		return DiscoverySettings{}, err
	}
	for _, m := range markets {
		if m.Primary && len(m.Languages) > 0 {
			locales.SourceLocale = m.Languages[0]
			locales.Configured = []string{locales.SourceLocale}
			break
		}
	}
	for _, m := range markets {
		for _, lang := range m.Languages {
			if lang != "" && !slices.Contains(locales.Configured, lang) {
				locales.Configured = append(locales.Configured, lang)
			}
		}
	}
	out := DiscoverySettings{Filters: c.Filters, Boosts: c.Boosts, Locales: locales, Version: digest(c)}
	for _, label := range []string{"Availability", "Price", "Brand", "Tag"} {
		typ := "text"
		if label == "Price" {
			typ = "price"
		}
		out.AvailableFilters = append(out.AvailableFilters, AvailableFilter{Key: strings.ToLower(label), Kind: "standard", DefaultLabel: data.FilterLabel(locales.SourceLocale, label), Type: typ, Ready: true, Status: "ready"})
	}
	for _, name := range row.Options {
		key := "option:" + strings.ToLower(name)
		out.AvailableFilters = append(out.AvailableFilters, AvailableFilter{Key: key, Kind: "option", DefaultLabel: name, Type: "text", Ready: true, Status: "ready"})
	}
	var fields []AvailableFilter
	if err = json.Unmarshal(row.Metafields, &fields); err != nil {
		return DiscoverySettings{}, err
	}
	out.AvailableFilters = append(out.AvailableFilters, fields...)
	return out, nil
}
func (s *Service) SaveDiscovery(ctx context.Context, a audit.Actor, in DiscoveryInput) (DiscoverySettings, error) {
	if len(in.Filters) > 25 {
		return DiscoverySettings{}, catalogInvalid("Choose up to 25 filters.")
	}
	var out DiscoverySettings
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		current, err := readDiscovery(ctx, q, a.StoreID)
		if err != nil {
			return err
		}
		cfg := discoveryConfig{Filters: append([]DiscoveryFilter{}, in.Filters...), Boosts: append([]QueryBoost{}, in.Boosts...)}
		seen := map[string]bool{}
		for i, f := range cfg.Filters {
			// A saved source can disappear or become private while the merchant edits boosts.
			retained := false
			for _, prev := range current.Filters {
				if prev.Key == f.Key {
					if f.Labels == nil {
						f.Labels = prev.Labels
					}
					retained = prev.Label == f.Label && maps.Equal(prev.Labels, f.Labels)
					break
				}
			}
			cfg.Filters[i].Labels = maps.Clone(f.Labels)
			for lang, label := range f.Labels {
				if (!retained && !slices.Contains(current.Locales.Configured, lang)) || strings.ContainsAny(label, "<>\r\n") || utf8.RuneCountInString(label) > 80 {
					return catalogInvalid("Choose a configured language and a plain filter label of up to 80 characters.")
				}
				cfg.Filters[i].Labels[lang] = strings.TrimSpace(label)
			}
			ready := slices.ContainsFunc(current.AvailableFilters, func(v AvailableFilter) bool { return v.Ready && v.Key == f.Key })
			if seen[f.Key] || (!retained && !ready) || strings.ContainsAny(f.Label, "<>\r\n") {
				return catalogInvalid("Choose distinct supported filters and plain labels.")
			}
			cfg.Filters[i].Label = strings.TrimSpace(f.Label)
			seen[f.Key] = true
		}
		var ids []int64
		seenIDs := map[int64]bool{}
		for i, b := range cfg.Boosts {
			query := strings.ToLower(strings.Join(strings.Fields(b.Query), " "))
			lang := b.Locale
			if lang == "" {
				lang = current.Locales.SourceLocale
			}
			if !slices.Contains(current.Locales.Configured, lang) || seen[lang+"|"+query] || utf8.RuneCountInString(query) < 2 || len(b.ProductIDs) < 1 || len(b.ProductIDs) > 20 {
				return catalogInvalid("Invalid or duplicate search boost.")
			}
			seen[lang+"|"+query] = true
			cfg.Boosts[i].Query = query
			per := map[int64]bool{}
			for _, id := range b.ProductIDs {
				if id <= 0 || per[id] {
					return catalogInvalid("Choose distinct products for each boost.")
				}
				per[id] = true
				if !seenIDs[id] {
					ids = append(ids, id)
					seenIDs[id] = true
				}
			}
		}
		n, err := q.CountExistingNativeProducts(ctx, ids)
		if err != nil {
			return err
		}
		if int(n) != len(ids) {
			return ErrNotFound
		}
		if digest(cfg) == current.Version {
			out = current
			return nil
		}
		if current.Version != in.ExpectedVersion {
			return &adminerr.ConflictError{}
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		if err = q.WriteDiscoveryOptions(ctx, raw); err != nil {
			return err
		}
		out, err = readDiscovery(ctx, q, a.StoreID)
		return err
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "products.discovery_save", ResourceType: "search_configuration", Request: map[string]int{"filters": len(in.Filters), "boosts": len(in.Boosts)}}, err)
	return out, err
}

type RecommendationListItem struct {
	ID                 int64  `json:"id"`
	Title              string `json:"title"`
	Status             string `json:"status"`
	Image              string `json:"image"`
	RelatedMode        string `json:"related_mode" enum:"automatic,manual"`
	RelatedCount       int    `json:"related_count"`
	ComplementaryCount int    `json:"complementary_count"`
}
type RecommendationList struct {
	Items []RecommendationListItem `json:"items"`
	Total int                      `json:"total"`
	Page  int                      `json:"page"`
	Pages int                      `json:"pages"`
}

func (s *Service) RecommendationsList(ctx context.Context, store uuid.UUID, page, perPage int, search string) (RecommendationList, error) {
	row, err := sqlc.New(s.deps.DB).ListProductRecommendations(ctx, sqlc.ListProductRecommendationsParams{Search: search, PageSize: int32(perPage), PageOffset: int64(page-1) * int64(perPage)})
	if err != nil {
		return RecommendationList{}, err
	}
	out := RecommendationList{Page: page, Total: int(row.Total), Pages: (int(row.Total) + perPage - 1) / perPage}
	err = json.Unmarshal(row.Items, &out.Items)
	return out, err
}

type RecommendationSettings struct {
	RelatedMode      string  `json:"related_mode" enum:"automatic,manual"`
	RelatedIDs       []int64 `json:"related_ids" maxItems:"20"`
	ComplementaryIDs []int64 `json:"complementary_ids" maxItems:"20"`
	Version          string  `json:"version"`
}
type RecommendationInput struct {
	RelatedMode      string  `json:"related_mode" enum:"automatic,manual"`
	RelatedIDs       []int64 `json:"related_ids" maxItems:"20"`
	ComplementaryIDs []int64 `json:"complementary_ids" maxItems:"20"`
	ExpectedVersion  string  `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
}

func (s *Service) Recommendations(ctx context.Context, store uuid.UUID, id int64) (RecommendationSettings, error) {
	return readRecommendations(ctx, sqlc.New(s.deps.DB), store, id)
}
func readRecommendations(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64) (RecommendationSettings, error) {
	raw, err := q.ReadProductRecommendations(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return RecommendationSettings{}, ErrNotFound
	}
	if err != nil {
		return RecommendationSettings{}, err
	}
	out := RecommendationSettings{RelatedMode: "automatic", RelatedIDs: []int64{}, ComplementaryIDs: []int64{}}
	if err = json.Unmarshal(raw, &out); err != nil {
		return RecommendationSettings{}, err
	}
	out.Version = digest(out)
	return out, nil
}
func (s *Service) SaveRecommendations(ctx context.Context, a audit.Actor, id int64, in RecommendationInput) (RecommendationSettings, error) {
	var out RecommendationSettings
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		p, err := q.LockNativeCatalogProduct(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		old, err := readRecommendations(ctx, q, a.StoreID, id)
		if err != nil {
			return err
		}
		if !oneOf(in.RelatedMode, "automatic", "manual") {
			return catalogInvalid("Invalid recommendation mode.")
		}
		target := RecommendationSettings{RelatedMode: in.RelatedMode, RelatedIDs: append([]int64{}, in.RelatedIDs...), ComplementaryIDs: append([]int64{}, in.ComplementaryIDs...)}
		if digest(target) == old.Version {
			out = old
			return nil
		}
		if in.ExpectedVersion != old.Version {
			return &adminerr.ConflictError{}
		}
		seen := map[int64]bool{}
		var ids []int64
		for _, list := range [][]int64{in.RelatedIDs, in.ComplementaryIDs} {
			if len(list) > 20 {
				return catalogInvalid("Choose up to 20 related products.")
			}
			per := map[int64]bool{}
			for _, v := range list {
				if v == id || v <= 0 || per[v] {
					return catalogInvalid("Choose distinct other products.")
				}
				per[v] = true
				if !seen[v] {
					seen[v] = true
					ids = append(ids, v)
				}
			}
		}
		n, err := q.CountExistingNativeProducts(ctx, ids)
		if err != nil {
			return err
		}
		if int(n) != len(ids) {
			return ErrNotFound
		}
		raw, err := json.Marshal(target)
		if err != nil {
			return err
		}
		n, err = q.WriteProductRecommendations(ctx, sqlc.WriteProductRecommendationsParams{ProductID: id, Version: p.Version, Recommendations: raw})
		if err != nil {
			return err
		}
		if n != 1 {
			return &adminerr.ConflictError{}
		}
		target.Version = digest(target)
		out = target
		return platformevents.Publish(ctx, tx, "product.changed", 0, id)
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "product.recommendations_save", ResourceType: "product", ResourceID: strconv.FormatInt(id, 10)}, err)
	return out, err
}

type DiscoveryRow struct {
	Day         string `json:"day"`
	Market      string `json:"market"`
	Locale      string `json:"locale"`
	Query       string `json:"query"`
	SourceID    int64  `json:"source_id"`
	TargetID    int64  `json:"target_id"`
	Group       string `json:"group"`
	Searches    int64  `json:"searches"`
	ZeroResults int64  `json:"zero_results"`
	Impressions int64  `json:"impressions"`
	Clicks      int64  `json:"clicks"`
	LastSeen    int64  `json:"last_seen"`
}
type DiscoveryReport struct {
	Rows []DiscoveryRow `json:"rows"`
}

func (s *Service) DiscoveryReport(ctx context.Context, store uuid.UUID) (DiscoveryReport, error) {
	var out DiscoveryReport
	raw, err := sqlc.New(s.deps.DB).ReadDiscoveryReport(ctx)
	if err == nil {
		err = json.Unmarshal(raw, &out.Rows)
	}
	return out, err
}
