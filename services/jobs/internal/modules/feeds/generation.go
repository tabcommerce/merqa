package feeds

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"reflect"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/merchantfeed"
	"tabcommerce.io/domain/productfeed"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

// WalkGeneration reads only the passed PG snapshot. It must return any page or emit error.
// P3 supplies the quoted offers and E supplies the translations; neither is inferred here.
type WalkGeneration func(pgx.Tx, GenerationMarket, func(GenerationItem) error) error

type generationInputs struct {
	sqlc.FeedGenerationScopeRow
	links []sqlc.ListFeedGenerationLinksRow
	rules productfeed.Rules
}

func readInputs(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (generationInputs, error) {
	var in generationInputs
	var err error
	if in.FeedGenerationScopeRow, err = q.FeedGenerationScope(ctx); err != nil {
		return in, err
	}
	if in.links, err = q.ListFeedGenerationLinks(ctx); err != nil {
		return in, err
	}
	rules, err := q.ListFeedIDRules(ctx)
	if err != nil {
		return in, err
	}
	in.rules = productfeed.Rules{}
	for _, r := range rules {
		in.rules[r.Destination] = merchantfeed.OfferRule{Base: r.Base, Prefix: r.Prefix, Suffix: r.Suffix, Key: r.MetaKey, Inherit: r.Inherit, FallbackPrefix: r.FallbackPrefix}
	}
	return in, nil
}

type generationCopy struct {
	publication
	PublishedKey uuid.UUID `json:"published_key"`
}

var errGenerationChanged = errors.New("feed generation inputs changed")

// GenerateStore stages a whole store visit. Its final short transaction is the
// only operation that makes any new file downloadable. A failed attempt needs
// no compensating write: its objects have unique keys and durable reclaim tickets.
func (s *Service) GenerateStore(ctx context.Context, store uuid.UUID, walk WalkGeneration) error {
	ctx, cancel := context.WithTimeout(ctx, StoreTimeout)
	defer cancel()
	in, err := readInputs(ctx, s.Queries, store)
	if err != nil {
		return err
	}
	if len(in.links) == 0 {
		return nil
	}
	var directory data.MarketDirectory
	if err = json.Unmarshal(in.Directory, &directory); err != nil {
		return err
	}
	if !s.MultiMarket {
		directory = *storefront.PrimaryOnly(&directory)
	}
	groups := map[productfeed.Key][]sqlc.ListFeedGenerationLinksRow{}
	var keys []productfeed.Key
	for _, l := range in.links {
		key := productfeed.Key{Market: l.MarketID, Language: l.Language, RuleKey: productfeed.RuleKey(in.rules.Effective(l.Destination))}
		if groups[key] == nil {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], l)
	}
	dir := s.StagingDir
	if dir == "" {
		dir = os.TempDir()
	}
	guard, err := claimStagingSlot(dir)
	if err != nil {
		return err
	}
	defer guard.Close()
	var tickets []uuid.UUID
	var copies []generationCopy
	for _, key := range keys {
		links := groups[key]
		selection, ok := storefront.Find(&directory, key.Market, key.Language)
		if !ok {
			return errors.New("market_unavailable")
		}
		market := GenerationMarket{Key: key, Store: store, Generation: in.Generation, SourceID: in.SourceID, Origin: "https://" + in.Host, Prefix: selection.Prefix, Currency: selection.Market.Currency, Rule: in.rules.Effective(links[0].Destination)}
		produce := walk
		if produce == nil {
			if err := s.reserveCatalogClaims(ctx, market); err != nil {
				return err
			}
			produce = func(tx pgx.Tx, m GenerationMarket, emit func(GenerationItem) error) error {
				var after int64
				for {
					last, err := catalogPage(ctx, tx, m, after, false, emit)
					if err != nil || last == after {
						return err
					}
					after = last
				}
			}
		}
		p, ticket, err := s.stageGeneration(ctx, dir, in, market, links, produce)
		if err != nil {
			return err
		}
		if ticket != uuid.Nil {
			tickets = append(tickets, ticket)
		}
		for _, l := range links {
			p.LinkID = l.ID
			copies = append(copies, p)
		}
	}
	raw, err := json.Marshal(copies)
	if err != nil {
		return err
	}
	return pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
		q := s.Queries.WithTx(tx)
		current, err := readInputs(ctx, q, store)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(in, current) {
			return errGenerationChanged
		}
		n, err := q.ConsumeFeedReservations(ctx, tickets)
		if err != nil {
			return err
		}
		if n != int64(len(tickets)) {
			return errGenerationChanged
		}
		n, err = q.PublishFeedGeneration(ctx, sqlc.PublishFeedGenerationParams{SourceID: in.SourceID, Copies: raw})
		if err != nil {
			return err
		}
		if n != int64(len(copies)) {
			return errGenerationChanged
		}
		return nil
	})
}

func (s *Service) stageGeneration(ctx context.Context, dir string, in generationInputs, m GenerationMarket, links []sqlc.ListFeedGenerationLinksRow, walk WalkGeneration) (generationCopy, uuid.UUID, error) {
	copy := generationCopy{PublishedKey: m.Key.ObjectID(m.Store)}
	f, err := os.CreateTemp(dir, "feed-*.xml")
	if err != nil {
		return copy, uuid.Nil, err
	}
	defer f.Close()
	if err = os.Remove(f.Name()); err != nil {
		return copy, uuid.Nil, err
	}
	err = pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		current, err := readInputs(ctx, s.Queries.WithTx(tx), m.Store)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(in, current) {
			return errGenerationChanged
		}
		copy.publication, err = writeGeneration(f, productfeed.MaxFileBytes, m, func(emit func(GenerationItem) error) error { return walk(tx, m, emit) })
		return err
	})
	if err != nil {
		return copy, uuid.Nil, err
	}
	for _, l := range links {
		if l.PublishedKey == copy.PublishedKey && l.FileHash == copy.FileHash && l.FileSize == copy.FileSize {
			body, size, err := s.Objects.OpenFeed(ctx, l.ObjectID, l.FileHash)
			if err == nil {
				body.Close()
				if size == copy.FileSize {
					copy.ObjectID = l.ObjectID
					return copy, uuid.Nil, nil
				}
			} else if !errors.Is(err, assetstore.ErrObjectMissing) && !errors.Is(err, os.ErrNotExist) {
				return copy, uuid.Nil, err
			}
		}
	}
	stat, err := f.Stat()
	if err != nil {
		return copy, uuid.Nil, err
	}
	if stat.Size() != copy.FileSize {
		return copy, uuid.Nil, errors.New("incomplete staged Feed")
	}
	incarnation := uuid.New()
	copy.ObjectID = uuid.NewSHA1(m.Store, incarnation[:])
	ticket, err := s.Queries.ReserveFeedGeneration(ctx, sqlc.ReserveFeedGenerationParams{ObjectID: copy.ObjectID, FileHash: copy.FileHash})
	if err != nil {
		return copy, uuid.Nil, err
	}
	var sum [sha256.Size]byte
	_, err = hex.Decode(sum[:], []byte(copy.FileHash))
	if err != nil {
		return copy, uuid.Nil, err
	}
	put, cancel := context.WithTimeout(ctx, copyBudget(copy.FileSize))
	defer cancel()
	if err = s.Objects.PutFeed(put, copy.ObjectID, sum, copy.FileSize, f); err != nil {
		return copy, uuid.Nil, err
	}
	return copy, ticket, nil
}
