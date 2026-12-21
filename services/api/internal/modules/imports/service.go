// Package imports brings an existing store into Merqa: the migration session, its read-only
// source, the preview and the job status (packages/contracts/imports.md). The migrator, tracking
// and Google ID files are the earlier app-bound imports that go with the app platform.
package imports

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/storefronturls"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/sealedbox"
)

type Deps struct {
	AdminOrigin   string
	ImportMedia   func(context.Context, uuid.UUID, string, string) (int64, error)
	Redirects     storefronturls.RedirectEditor
	Audit         *audit.Log
	DB            *pgxpool.Pool
	PrimaryOrigin func(context.Context, uuid.UUID) (string, error)
	PrimaryOnly   bool
	// Sealing keeps the session credentials; SourceHTTP reaches the paired source.
	Sealing    *sealedbox.PrivateKey
	SourceHTTP *http.Client
	// PrivateSources admits plain-HTTP and private-network sources (development only).
	PrivateSources bool
	Now            func() time.Time
}

// The page reader normalizes REST responses before the shared preview and write stages.
type Service struct {
	readWooPage func(context.Context, sourceReader, JobResource, int) (sourcePage, error)
	db          *pgxpool.Pool
	audit       *audit.Log
	deps        Deps
}

func New(d Deps) *Service { return &Service{readWooPage: wooPage, db: d.DB, audit: d.Audit, deps: d} }

// StorefrontAddresses qualifies a scan's localized paths against the same directory and verified
// hosts used for serving. Resolve the store once for the whole page of examples.
type StorefrontAddresses struct {
	directory *data.MarketDirectory
	origin    string
}

func (s *Service) StorefrontAddresses(ctx context.Context, store uuid.UUID) (StorefrontAddresses, error) {
	var out StorefrontAddresses
	inputs, err := sqlc.New(s.deps.DB).GetMarketReadinessInputs(ctx)
	if err != nil || len(inputs.Directory) == 0 {
		return out, err
	}
	var dir data.MarketDirectory
	if err = json.Unmarshal(inputs.Directory, &dir); err != nil {
		return out, err
	}
	out.directory = storefront.WithVerifiedMarketDomains(&dir, inputs.CustomHosts)
	if s.deps.PrimaryOnly {
		out.directory = storefront.PrimaryOnly(out.directory)
	}
	out.origin, err = s.deps.PrimaryOrigin(ctx, store)
	return out, err
}

func (s StorefrontAddresses) URL(path, market, locale string) string {
	if s.directory == nil || s.origin == "" || locale == "" {
		return ""
	}
	selected, _, _ := storefront.Resolve(s.directory, path)
	if selected.Market.ID != market || selected.Locale != locale {
		return ""
	}
	url := storefront.CanonicalMarketURL(s.directory, selected.Market.ID, path)
	if strings.HasPrefix(url, "/") {
		return s.origin + url
	}
	return url
}
