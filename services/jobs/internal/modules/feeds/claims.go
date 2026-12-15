package feeds

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/merchantfeed"
	"tabcommerce.io/domain/productfeed"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// FeedClaimScope is captured in the generation snapshot, not decoded from a
// request. Neither the URL nor the mirror counters identify a Woo incarnation.
type FeedClaimScope struct {
	storeID, sourceID uuid.UUID
	generation        int64
}

// CaptureFeedClaimScope takes the server-selected store and mirror counters
// from the generator. Capture before deferring any work; never rebind a stale
// task to whichever connection happens to be verified when it retries.
func CaptureFeedClaimScope(ctx context.Context, tx pgx.Tx, storeID uuid.UUID, generation int64) (FeedClaimScope, error) {
	source, err := sqlc.New(tx).CaptureFeedClaimSource(ctx, generation)
	if err != nil {
		return FeedClaimScope{}, err
	}
	if source != storeID {
		return FeedClaimScope{}, pgx.ErrNoRows
	}
	return FeedClaimScope{storeID: storeID, sourceID: source, generation: generation}, nil
}

// ErrFeedClaimsNotReady leaves the old publication live. Reserve the page in
// a short write transaction and start a fresh generation snapshot before use.
var ErrFeedClaimsNotReady = errors.New("feed claims not ready for snapshot")

// ReadFeedClaimPageTx resolves candidates derived from the renderer's own
// repeatable-read snapshot. It cannot claim, steal or guess an identifier.
func ReadFeedClaimPageTx(ctx context.Context, tx pgx.Tx, scope FeedClaimScope, rule merchantfeed.OfferRule, kind string, page []productfeed.Candidate) (map[int64]string, error) {
	if scope.storeID != scope.sourceID {
		return nil, pgx.ErrNoRows
	}
	if !rule.Valid() || kind != "item" && kind != "group" || len(page) > 512 {
		return nil, errors.New("invalid feed claim page")
	}
	expected := make(map[int64]string, len(page))
	owners := make([]int64, 0, len(page))
	for _, c := range page {
		if c.OwnerID <= 0 || c.Preferred == "" {
			return nil, errors.New("invalid feed claim candidate")
		}
		if v, ok := expected[c.OwnerID]; ok {
			if v != c.Preferred {
				return nil, errors.New("conflicting feed candidate")
			}
			continue
		}
		expected[c.OwnerID] = c.Preferred
		owners = append(owners, c.OwnerID)
	}
	rows, err := sqlc.New(tx).SnapshotFeedClaims(ctx, sqlc.SnapshotFeedClaimsParams{ExpectedSourceID: scope.sourceID, Generation: scope.generation, RuleKey: productfeed.RuleKey(rule), ClaimKind: kind, Owners: owners})
	if err != nil {
		return nil, err
	}
	if len(rows) != len(owners) {
		return nil, pgx.ErrNoRows
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		if rule.Base == "id" {
			c, err := productfeed.ClaimCandidate(rule, productfeed.ClaimFacts{ID: r.OwnerID}, nil)
			if err != nil {
				return nil, err
			}
			out[r.OwnerID] = c.Preferred
			continue
		}
		if r.OfferID == "" || r.Preferred != expected[r.OwnerID] {
			return nil, ErrFeedClaimsNotReady
		}
		out[r.OwnerID] = r.OfferID
	}
	return out, nil
}

// ResolveFeedClaimPage reserves identifiers in feed order. For group claims
// pass the parent IDs, not the variation IDs. No storage or Woo I/O in tx.
func (s *Service) ResolveFeedClaimPage(ctx context.Context, scope FeedClaimScope, rule merchantfeed.OfferRule, kind string, owners []int64) (map[int64]string, error) {
	var ids map[int64]string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		ids, err = ResolveFeedClaimPageTx(ctx, tx, scope, rule, kind, owners)
		return err
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// ResolveFeedClaimPageTx is the same seam for a generator already reading
// this page in a read-write snapshot. On error roll back the transaction;
// do not emit uncommitted IDs or ignore serialization/uniqueness failures.
func ResolveFeedClaimPageTx(ctx context.Context, tx pgx.Tx, scope FeedClaimScope, rule merchantfeed.OfferRule, kind string, owners []int64) (map[int64]string, error) {
	if scope.storeID != scope.sourceID {
		return nil, pgx.ErrNoRows
	}
	if !rule.Valid() || kind != "item" && kind != "group" || len(owners) > 512 {
		return nil, errors.New("invalid feed claim page")
	}
	field := ""
	if rule.Base == "meta" {
		// P2 strips the leading underscore from projected Woo scalar meta.
		// Do not confuse an arbitrary (unprojected) key with an empty value
		// or expose a canonical document field such as title as WP metadata.
		switch rule.Key {
		case "_sku", "_price", "_regular_price", "_sale_price", "_sale_price_dates_from", "_sale_price_dates_to", "_manage_stock", "_stock", "_stock_status", "_backorders", "_tax_class", "_tax_status", "_weight", "_length", "_width", "_height", "_virtual", "_downloadable", "_sold_individually":
			field = strings.TrimPrefix(rule.Key, "_")
		default:
			return nil, errors.New("feed custom field not projected by P2")
		}
	}
	q := sqlc.New(tx)
	source, err := q.FenceFeedClaims(ctx, sqlc.FenceFeedClaimsParams{ExpectedSourceID: scope.sourceID, Generation: scope.generation})
	if err != nil {
		return nil, err
	}
	facts := sqlc.ReadFeedClaimFactsParams{Owners: owners, MetaField: field}
	read := func(args sqlc.ReadFeedClaimFactsParams) (map[int64]string, error) {
		rows, err := q.ReadFeedClaimFacts(ctx, args)
		if err != nil {
			return nil, err
		}
		out := make(map[int64]string, len(rows))
		for _, r := range rows {
			if r.Uncertain {
				continue
			} // unknown is never evidence for reclamation
			if r.Kind == "" {
				out[r.OwnerID] = ""
				continue
			}
			if kind == "group" && r.Kind != "product" {
				return nil, errors.New("feed group owner is not a parent")
			}
			item := productfeed.ClaimFacts{ID: r.OwnerID, ParentID: r.ParentID, SKU: r.Sku}
			parent := productfeed.ClaimFacts{ID: r.ParentID, SKU: r.ParentSku}
			if field != "" {
				item.Meta = map[string]string{rule.Key: r.Meta}
				parent.Meta = map[string]string{rule.Key: r.ParentMeta}
			}
			var p *productfeed.ClaimFacts
			if r.ParentID != 0 {
				p = &parent
			}
			c, err := productfeed.ClaimCandidate(rule, item, p)
			if err != nil {
				return nil, err
			}
			out[r.OwnerID] = c.Preferred
		}
		return out, nil
	}
	known, err := read(facts)
	if err != nil {
		return nil, err
	}
	page := make([]productfeed.Candidate, 0, len(owners))
	offers := make([]string, 0, 2*len(owners))
	for _, id := range owners {
		if known[id] == "" {
			return nil, errors.New("feed owner absent or under repair")
		}
		page = append(page, productfeed.Candidate{OwnerID: id, Preferred: known[id]})
		offers = append(offers, known[id], strconv.FormatInt(id, 10))
	}
	if rule.Base == "id" {
		return known, nil
	}
	key := productfeed.RuleKey(rule)
	rows, err := q.ReadFeedClaims(ctx, sqlc.ReadFeedClaimsParams{SourceID: source, RuleKey: key, ClaimKind: kind, Owners: owners, Offers: offers})
	if err != nil {
		return nil, err
	}
	old := make([]productfeed.Claim, 0, len(rows))
	var probes []int64
	for _, r := range rows {
		old = append(old, productfeed.Claim{Candidate: productfeed.Candidate{OwnerID: r.OwnerID, Preferred: r.Preferred}, OfferID: r.OfferID})
		if _, ok := known[r.OwnerID]; !ok {
			probes = append(probes, r.OwnerID)
		}
	}
	var observed map[int64]string
	if len(probes) > 0 {
		facts.Owners = probes
		observed, err = read(facts)
		if err != nil {
			return nil, err
		}
	}
	plan, err := productfeed.AllocateClaims(page, old, observed)
	if err != nil {
		return nil, err
	}
	if len(plan.Release) > 0 {
		b, err := json.Marshal(plan.Release)
		if err != nil {
			return nil, err
		}
		n, err := q.ReleaseFeedClaims(ctx, sqlc.ReleaseFeedClaimsParams{SourceID: source, RuleKey: key, ClaimKind: kind, Claims: b})
		if err != nil {
			return nil, err
		}
		if n != int64(len(plan.Release)) {
			return nil, errors.New("feed claim owner changed")
		}
	}
	if len(plan.Insert) > 0 {
		b, err := json.Marshal(plan.Insert)
		if err != nil {
			return nil, err
		}
		if err = q.InsertFeedClaims(ctx, sqlc.InsertFeedClaimsParams{SourceID: source, RuleKey: key, ClaimKind: kind, Claims: b}); err != nil {
			return nil, err
		}
	}
	return plan.Offers, nil
}
