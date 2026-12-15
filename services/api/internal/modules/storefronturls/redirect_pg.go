package storefronturls

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

var (
	ErrRedirectInvalid     = errors.New("invalid redirect input")
	ErrRedirectVersion     = errors.New("redirects changed since the supplied version")
	ErrRedirectIntent      = errors.New("redirect key already used for another intent")
	ErrRedirectOccupied    = errors.New("redirect source is occupied")
	ErrRedirectChain       = errors.New("redirects must not chain or cycle")
	ErrRedirectMissing     = errors.New("redirect not found")
	ErrRedirectUnavailable = errors.New("authoritative redirect routing information unavailable")
	redirectKey            = regexp.MustCompile(`^[A-Za-z0-9_-]{16,100}$`)
)

// RedirectScope comes from the authenticated store. Admin leaves SourceID unset: a store's redirects sit
// under its own source (nativesource.ID), which is where the storefront reads them.
type RedirectScope struct{ StoreID, SourceID uuid.UUID }

func (s RedirectScope) valid() bool { return s.StoreID != uuid.Nil && s.SourceID != uuid.Nil }

func (s *RedirectScope) resolve() {
	if s.SourceID == uuid.Nil {
		s.SourceID = nativesource.ID(s.StoreID)
	}
}

func (s RedirectScope) version(revision int64) string {
	digest := sha256.Sum256([]byte(s.StoreID.String() + ":" + s.SourceID.String() + ":" + strconv.FormatInt(revision, 10)))
	return hex.EncodeToString(digest[:])
}

type RouteUse uint8

const (
	RouteVacant RouteUse = iota + 1
	RouteCanonical
)

type RedirectResource struct{ Kind, ID string }

func (r RedirectResource) valid() bool {
	_, ok := positiveID(r.ID)
	switch r.Kind {
	case "product", "post", "page", "merqa_collection":
		return ok
	}
	return false
}

// Both resolvers must use local authoritative PG state in tx, never external I/O: NativeRoutes and
// NativeCanonicals read the store's own products, collections and content. Missing entries are unknown,
// not absent. Canonicals returns "" only for a known unavailable identity.
type RedirectEditor struct {
	DB         *pgxpool.Pool
	Routes     func(context.Context, pgx.Tx, RedirectScope, []string) (map[string]RouteUse, error)
	Canonicals func(context.Context, pgx.Tx, RedirectScope, []RedirectResource) (map[RedirectResource]string, error)
}

func (e RedirectEditor) Change(ctx context.Context, s RedirectScope, action string, m Mutation) (Snapshot, error) {
	return e.change(ctx, s, action, m, nil)
}

// RecordAlias is for verified native slug-history producers only. The resource
// identity is not accepted by the merchant mutation API and never follows a reused slug.
func (e RedirectEditor) RecordAlias(ctx context.Context, s RedirectScope, source string, r RedirectResource, version, key string) (Snapshot, error) {
	if !s.valid() || !r.valid() {
		return Snapshot{}, ErrRedirectInvalid
	}
	return e.change(ctx, s, "record_alias", Mutation{Key: key, Version: version, Source: source}, &r)
}

type redirectReceipt struct {
	Saved   *Snapshot `json:"saved,omitempty"`
	Refusal string    `json:"refusal,omitempty"`
}

// Only final business decisions get receipts. Unknown occupancy, failed reads,
// and uncertain commits must not be turned into settled refusals.
var redirectRefusals = map[string]error{"version": ErrRedirectVersion, "invalid": ErrRedirectInvalid, "occupied": ErrRedirectOccupied, "chain": ErrRedirectChain, "missing": ErrRedirectMissing}

func lockRedirects(ctx context.Context, q *sqlc.Queries, s RedirectScope) (sqlc.RedirectLockRow, error) {
	if _, err := q.RedirectInit(ctx, s.SourceID); err != nil {
		return sqlc.RedirectLockRow{}, err
	}
	state, err := q.RedirectLock(ctx, s.SourceID)
	if err == nil {
		err = q.RedirectForgetExpired(ctx, s.SourceID)
	}
	return state, err
}

func publishRedirects(ctx context.Context, q *sqlc.Queries, s RedirectScope, next, last int64) error {
	if err := q.RedirectSetState(ctx, sqlc.RedirectSetStateParams{SourceID: s.SourceID, Revision: next, LastID: last}); err != nil {
		return err
	}
	return q.BumpEdgeCacheGeneration(ctx)
}

func (e RedirectEditor) change(ctx context.Context, s RedirectScope, action string, m Mutation, ref *RedirectResource) (Snapshot, error) {
	if s.StoreID == uuid.Nil || !redirectKey.MatchString(m.Key) {
		return Snapshot{}, ErrRedirectInvalid
	}
	b, err := json.Marshal([]any{action, m, ref})
	if err != nil {
		return Snapshot{}, err
	}
	digest := sha256.Sum256(b)
	s.resolve()
	var receipt redirectReceipt
	err = pgx.BeginTxFunc(ctx, e.DB, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		state, err := lockRedirects(ctx, q, s)
		if err != nil {
			return err
		}
		r, err := q.RedirectReceipt(ctx, sqlc.RedirectReceiptParams{SourceID: s.SourceID, Key: m.Key})
		if err == nil {
			if !bytes.Equal(digest[:], r.Intent) {
				return ErrRedirectIntent
			}
			return json.Unmarshal(r.Response, &receipt)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var report *ImportReport
		var last int64
		if s.version(state.Revision) != m.Version {
			err = ErrRedirectVersion
		} else {
			report, last, err = e.apply(ctx, tx, s, action, m, state.LastID, ref, action == "import")
		}
		if err != nil {
			for code, refusal := range redirectRefusals {
				if err == refusal {
					receipt.Refusal = code
					break
				}
			}
			if receipt.Refusal == "" {
				return err
			}
		} else {
			state.Revision++
			if err = publishRedirects(ctx, q, s, state.Revision, last); err != nil {
				return err
			}
			out, err := e.page(ctx, tx, s, state.Revision, List{})
			if err != nil {
				return err
			}
			out.Import = report
			receipt.Saved = &out
		}
		body, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		return q.RedirectSetReceipt(ctx, sqlc.RedirectSetReceiptParams{SourceID: s.SourceID, Key: m.Key, Intent: digest[:], Response: body})
	})
	if err != nil {
		return Snapshot{}, err
	}
	if receipt.Saved != nil {
		return *receipt.Saved, nil
	}
	if err := redirectRefusals[receipt.Refusal]; err != nil {
		return Snapshot{}, err
	}
	return Snapshot{}, ErrRedirectUnavailable
}

func (e RedirectEditor) Get(ctx context.Context, s RedirectScope, f List) (Snapshot, error) {
	if s.StoreID == uuid.Nil {
		return Snapshot{}, ErrRedirectInvalid
	}
	s.resolve()
	var out Snapshot
	err := pgx.BeginTxFunc(ctx, e.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		r, err := q.RedirectState(ctx, s.SourceID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out, err = e.page(ctx, tx, s, r.Revision, f)
		return err
	})
	return out, err
}

func positiveID(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

func (e RedirectEditor) page(ctx context.Context, tx pgx.Tx, s RedirectScope, revision int64, f List) (Snapshot, error) {
	first := int64(50)
	var id, after int64
	var ok bool
	if f.First != "" {
		if first, ok = positiveID(f.First); !ok || first > 250 {
			return Snapshot{}, ErrRedirectInvalid
		}
	}
	if f.ID != "" {
		if id, ok = positiveID(f.ID); !ok {
			return Snapshot{}, ErrRedirectInvalid
		}
	}
	if f.After != "" && f.After != "0" {
		if after, ok = positiveID(f.After); !ok {
			return Snapshot{}, ErrRedirectInvalid
		}
	}
	if utf8.RuneCountInString(f.Query) > 255 {
		return Snapshot{}, ErrRedirectInvalid
	}
	rows, err := sqlc.New(tx).RedirectPage(ctx, sqlc.RedirectPageParams{SourceID: s.SourceID, OnlyID: id, AfterID: after, PageSize: int32(first + 1), Search: strings.TrimSpace(f.Query)})
	if err != nil {
		return Snapshot{}, err
	}
	out := Snapshot{Mode: "shopify", Version: s.version(revision), Redirects: []Redirect{}}
	if len(rows) > int(first) {
		rows = rows[:first]
		out.PageInfo.HasNextPage = true
	}
	var refs []RedirectResource
	for _, r := range rows {
		out.Redirects = append(out.Redirects, Redirect(r))
		if r.Kind != "manual" {
			refs = append(refs, RedirectResource{r.Kind, r.ResourceID})
		}
	}
	if len(rows) > 0 {
		out.PageInfo.EndCursor = &rows[len(rows)-1].ID
	}
	if len(refs) > 0 {
		if e.Canonicals == nil {
			return Snapshot{}, ErrRedirectUnavailable
		}
		byID, err := e.Canonicals(ctx, tx, s, refs)
		if err != nil {
			return Snapshot{}, err
		}
		for i, r := range out.Redirects {
			if r.Kind == "manual" {
				continue
			}
			path, ok := byID[RedirectResource{r.Kind, r.ResourceID}]
			if !ok {
				return Snapshot{}, ErrRedirectUnavailable
			}
			if path != "" {
				if v, ok := redirectPath(path); !ok || v != path {
					return Snapshot{}, ErrRedirectUnavailable
				}
			}
			out.Redirects[i].Target = path
		}
	}
	return out, nil
}
