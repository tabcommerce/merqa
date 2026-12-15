// Package feeds manages private links to the storefront's product catalogs.
package feeds

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"

	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/productfeed"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/assetstore"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/sealedbox"
)

type Service struct {
	DB          *pgxpool.Pool
	Q           *sqlc.Queries
	Key         *sealedbox.PrivateKey
	Origin      string
	Objects     *assetstore.ThemeObjects
	MultiMarket bool
	SharedHost  bool
}
type FeedChoice struct {
	Destination string `json:"destination"`
	MarketID    string `json:"market_id"`
	Language    string `json:"language"`
}
type FeedMarket struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type FeedRow struct {
	Destination        string     `json:"destination"`
	Market             FeedMarket `json:"market"`
	Language           string     `json:"language"`
	Countries          []string   `json:"countries"`
	Currency           string     `json:"currency"`
	Link               *string    `json:"link"`
	State              string     `json:"state" enum:"not_created,preparing,ready,failed"`
	Error              *string    `json:"error" enum:"store_unreachable,bridge_update_required,too_many_items,feed_too_large,storefront_protected,market_unavailable,feed_directory_unwritable,scheduler_stalled,build_no_progress,no_eligible_items"`
	Items              *int32     `json:"items"`
	GeneratedAt        *time.Time `json:"generated_at"`
	ServingGeneratedAt *time.Time `json:"serving_generated_at"`
	LastFetchedAt      *time.Time `json:"last_fetched_at"`
	FetchedBy          *string    `json:"fetched_by" enum:"google,meta,pinterest,microsoft,tiktok,other"`
}

// The wire format includes null, which must also be an allowed value of each nullable enum.
func (FeedRow) TransformSchema(_ huma.Registry, schema *huma.Schema) *huma.Schema {
	for _, field := range []string{"error", "fetched_by"} {
		p := schema.Properties[field]
		p.Enum = append(p.Enum, nil)
	}
	return schema
}

type FeedDestination struct {
	ProductIDs *IDStatus `json:"product_ids,omitempty"`
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	SetupURL   string    `json:"setup_url"`
}

var destinations = []FeedDestination{{nil, "google", "Google", "https://merchants.google.com/mc/products/sources"}, {nil, "meta", "Meta", "https://business.facebook.com/commerce/"}}

type FeedStatus struct {
	DefaultIDs       *IDStatus         `json:"default_ids,omitempty"`
	BridgeReady      bool              `json:"bridge_ready"`
	StorefrontPublic bool              `json:"storefront_public"`
	Destinations     []FeedDestination `json:"destinations"`
	Feeds            []FeedRow         `json:"feeds"`
}
type storeInfo struct {
	ids       IDRecords
	sourceID  uuid.UUID
	host      string
	directory data.MarketDirectory
	public    bool
	problem   string
}

func (s *Service) info(ctx context.Context, id uuid.UUID) (storeInfo, error) {
	var info storeInfo
	record, err := s.Q.GetFeedStore(ctx)
	if err != nil {
		return info, err
	}
	if info.ids, err = ReadIDs(ctx, s.Q, id); err != nil {
		return info, err
	}
	if err = json.Unmarshal(record.Directory, &info.directory); err != nil {
		return info, err
	}
	if !s.MultiMarket {
		info.directory = *storefront.PrimaryOnly(&info.directory)
	}
	info.host = record.Host
	info.public = record.StorefrontPublic
	// A feed is published from the store's own catalog, under the store's own source.
	info.sourceID = nativesource.ID(id)
	if !info.public || !record.Serving {
		info.problem = "storefront_protected"
	}
	return info, nil
}
func name(d, m, l string) string { return d + "-" + m + "-" + l + ".xml" }

func (s *Service) publicOrigin(primary string) string {
	if s.Origin != "" {
		return s.Origin
	}
	if primary != "" {
		return "https://" + primary
	}
	return ""
}

func (s *Service) row(m data.Market, c FeedChoice, record sqlc.ProductFeedLink, info storeInfo) (FeedRow, error) {
	problem := info.problem
	row := FeedRow{Destination: c.Destination, Market: FeedMarket{m.ID, m.Name}, Language: c.Language, Countries: m.Countries, Currency: m.Currency, State: "not_created"}
	if record.ID == uuid.Nil {
		return row, nil
	}
	token, err := s.Key.Open(record.SealedToken)
	if err != nil {
		return row, err
	}
	origin := s.publicOrigin(info.host)
	url := origin + "/f/" + base64.RawURLEncoding.EncodeToString(token) + "/" + name(c.Destination, c.MarketID, c.Language)
	if origin != "" {
		row.Link = &url
	}
	row.State = "preparing"
	currentSource := record.PublishedSourceID.Valid && uuid.UUID(record.PublishedSourceID.Bytes) == info.sourceID
	if currentSource && record.GeneratedAt.Valid {
		key := productfeed.Key{Market: c.MarketID, Language: c.Language, RuleKey: productfeed.RuleKey(info.ids.Rules().Effective(c.Destination))}
		logicalKey := record.ObjectID
		if record.PublishedKey.Valid {
			logicalKey = record.PublishedKey
		}
		if key.Serves(info.sourceID, record.ID, uuid.UUID(logicalKey.Bytes)) {
			row.State = "ready"
		}
		row.GeneratedAt = &record.GeneratedAt.Time
		row.Items = &record.Items.Int32
		if record.ValidatedAt.Valid && productfeed.Fresh(record.ValidatedAt.Time, time.Now()) {
			row.ServingGeneratedAt = row.GeneratedAt
		} else if problem == "" && record.ErrorCode == "" {
			problem = "store_unreachable"
		}
	}
	if record.LastFetchedAt.Valid {
		row.LastFetchedAt = &record.LastFetchedAt.Time
		row.FetchedBy = &record.FetchedBy.String
	}
	if problem == "" && currentSource {
		problem = record.ErrorCode
	}
	if problem != "" {
		row.State = "failed"
		row.Error = &problem
		if problem == "storefront_protected" || problem == "bridge_update_required" {
			row.ServingGeneratedAt = nil
		}
	}
	return row, nil
}

var errNotConfigured = platformhttp.NewHumaError(503, "feeds_not_configured", "Product feed storage or hosting is unavailable.")

func (s *Service) List(ctx context.Context, id uuid.UUID) (FeedStatus, error) {
	if s.Objects == nil {
		return FeedStatus{}, errNotConfigured
	}
	info, err := s.info(ctx, id)
	// bridge_ready stays in the response for its readers: no plugin stands between a store and its feeds.
	out := FeedStatus{BridgeReady: true, StorefrontPublic: info.public, Destinations: append([]FeedDestination(nil), destinations...), Feeds: []FeedRow{}}
	if err != nil {
		return out, err
	}
	def := info.ids.Status("")
	out.DefaultIDs = &def
	for i := range out.Destinations {
		status := info.ids.Status(out.Destinations[i].ID)
		out.Destinations[i].ProductIDs = &status
	}
	records, err := s.Q.ListFeedLinks(ctx)
	if err != nil {
		return out, err
	}
	existing := map[FeedChoice]sqlc.ProductFeedLink{}
	for _, r := range records {
		existing[FeedChoice{r.Destination, r.MarketID, r.Language}] = r
	}
	for _, d := range destinations {
		for _, m := range info.directory.Markets {
			for _, p := range m.Paths {
				c := FeedChoice{d.ID, m.ID, p.Locale}
				r, err := s.row(m, c, existing[c], info)
				if err != nil {
					return out, err
				}
				out.Feeds = append(out.Feeds, r)
			}
		}
	}
	return out, nil
}
func (s *Service) Save(ctx context.Context, id uuid.UUID, c FeedChoice, reset bool) (FeedRow, bool, error) {
	var empty FeedRow
	if c.Destination != "google" && c.Destination != "meta" {
		return empty, false, platformhttp.NewHumaError(422, "feeds_unknown_destination", "Choose an available destination.")
	}
	info, err := s.info(ctx, id)
	if err != nil {
		return empty, false, err
	}
	sel, ok := storefront.Find(&info.directory, c.MarketID, c.Language)
	if !ok || c.MarketID == "" || c.Language == "" {
		return empty, false, platformhttp.NewHumaError(422, "feeds_unknown_market", "Choose an available market and language.")
	}
	if !reset && info.problem != "" {
		existing, readErr := s.Q.GetFeedLink(ctx, sqlc.GetFeedLinkParams{Destination: c.Destination, MarketID: c.MarketID, Language: c.Language})
		if readErr == nil {
			row, err := s.row(sel.Market, c, existing, info)
			return row, false, err
		}
		if !errors.Is(readErr, pgx.ErrNoRows) {
			return empty, false, readErr
		}
	}
	if info.problem != "" {
		return empty, false, platformhttp.NewHumaError(409, "feeds_"+info.problem, "Open the storefront before creating a link.")
	}
	if s.publicOrigin(info.host) == "" || s.Objects == nil {
		return empty, false, errNotConfigured
	}
	token := make([]byte, 32)
	if _, err = rand.Read(token); err != nil {
		return empty, false, err
	}
	digest := sha256.Sum256(token)
	sealed, err := s.Key.Public().Seal(token)
	if err != nil {
		return empty, false, err
	}
	var r sqlc.ProductFeedLink
	created := false
	if reset {
		r, err = s.Q.ResetFeedLink(ctx, sqlc.ResetFeedLinkParams{Destination: c.Destination, MarketID: c.MarketID, Language: c.Language, TokenHash: digest[:], SealedToken: sealed})
		if errors.Is(err, pgx.ErrNoRows) {
			return empty, false, platformhttp.NewHumaError(404, "not_found", "Create the feed link first.")
		}
	} else {
		r, err = s.Q.CreateFeedLink(ctx, sqlc.CreateFeedLinkParams{Destination: c.Destination, MarketID: c.MarketID, Language: c.Language, TokenHash: digest[:], SealedToken: sealed})
		if errors.Is(err, pgx.ErrNoRows) {
			r, err = s.Q.GetFeedLink(ctx, sqlc.GetFeedLinkParams{Destination: c.Destination, MarketID: c.MarketID, Language: c.Language})
		} else {
			created = err == nil
		}
	}
	if err != nil {
		return empty, false, err
	}
	row, err := s.row(sel.Market, c, r, info)
	return row, created, err
}
func (s *Service) Delete(ctx context.Context, id uuid.UUID, c FeedChoice) error {
	if c.Destination != "google" && c.Destination != "meta" {
		return platformhttp.NewHumaError(422, "feeds_unknown_destination", "Choose an available destination.")
	}
	_, err := s.Q.DeleteFeedLink(ctx, sqlc.DeleteFeedLinkParams{Destination: c.Destination, MarketID: c.MarketID, Language: c.Language})
	if errors.Is(err, pgx.ErrNoRows) {
		info, readErr := s.info(ctx, id)
		if readErr != nil {
			return readErr
		}
		if _, ok := storefront.Find(&info.directory, c.MarketID, c.Language); !ok || c.MarketID == "" || c.Language == "" {
			return platformhttp.NewHumaError(422, "feeds_unknown_market", "Choose an available market and language.")
		}
		return nil
	}
	if err != nil {
		return err
	}
	return nil
}
