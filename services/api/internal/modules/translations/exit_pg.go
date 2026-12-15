package translations

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

type fieldMemberHeader struct {
	Version int       `json:"version"`
	StoreID uuid.UUID `json:"store_id"`
}

type archivedField struct {
	SourceID     uuid.UUID `json:"source_id"`
	ObjectType   string    `json:"object_type"`
	ObjectID     int64     `json:"object_id"`
	MarketID     string    `json:"market_id"`
	Locale       string    `json:"locale"`
	Field        string    `json:"field"`
	Value        string    `json:"value"`
	SourceDigest string    `json:"source_digest"`
	Revision     uuid.UUID `json:"revision"`
}

type fieldMemberEnd struct {
	Fields int64 `json:"fields"`
}

// ExportFieldMember writes canonical NDJSON from the owner's consistent PG
// snapshot. spool is a local staging file/buffer, never a network writer. The
// bundle owner verifies/hashes/uploads only after releasing the transaction.
func ExportFieldMember(ctx context.Context, tx pgx.Tx, store uuid.UUID, spool io.Writer) error {
	if store == uuid.Nil {
		return ErrInvalidField
	}
	q := sqlc.New(tx)
	if err := q.LockTranslationFields(ctx); err != nil {
		return err
	}
	out := json.NewEncoder(spool)
	if err := out.Encode(fieldMemberHeader{1, store}); err != nil {
		return err
	}
	groups, err := q.ExportTranslationGroups(ctx)
	if err != nil {
		return err
	}
	// One page per pass: an empty page moves on to the next (source, object type) group.
	var count int64
	group, p := 0, sqlc.ExportTranslationPageParams{}
	for group < len(groups) {
		if p.ObjectType == "" {
			p = sqlc.ExportTranslationPageParams{SourceID: groups[group].SourceID, ObjectType: groups[group].ObjectType}
		}
		rows, err := q.ExportTranslationPage(ctx, p)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			group, p = group+1, sqlc.ExportTranslationPageParams{}
			continue
		}
		for _, r := range rows {
			if err := out.Encode(archivedField(r)); err != nil {
				return err
			}
		}
		last := rows[len(rows)-1]
		count += int64(len(rows))
		p.AfterID, p.AfterMarket, p.AfterLocale, p.AfterField = last.ObjectID, last.MarketID, last.Locale, last.Field
	}
	return out.Encode(fieldMemberEnd{count})
}

var errFieldMember = errors.New("invalid translation archive member or nonpristine target")

// RestoreFieldMember consumes an already verified local bundle member, not an
// untrusted remote reader. A savepoint leaves the target unchanged on *any*
// error, even if an earlier record batch had been inserted successfully.
func RestoreFieldMember(ctx context.Context, parent pgx.Tx, store uuid.UUID, spool io.Reader) error {
	if store == uuid.Nil {
		return errFieldMember
	}
	s := bufio.NewScanner(spool)
	s.Buffer(make([]byte, 4096), 6*200000+4096) // maximum JSON expansion of one field
	header, _ := json.Marshal(fieldMemberHeader{1, store})
	if !s.Scan() || !bytes.Equal(s.Bytes(), header) {
		return errFieldMember
	}
	tx, err := parent.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	if err := q.LockTranslationFields(ctx); err != nil {
		return err
	}
	occupied, err := q.HasTranslationFields(ctx)
	if err != nil {
		return err
	}
	if occupied {
		return errFieldMember
	}
	batch := make([]archivedField, 0, 64)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		body, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		err = q.RestoreTranslationBatch(ctx, sqlc.RestoreTranslationBatchParams{SourceID: nativesource.ID(store), FieldRows: body})
		batch = batch[:0]
		return err
	}
	var count int64
	ended := false
	for s.Scan() {
		if ended {
			return errFieldMember
		}
		if bytes.HasPrefix(s.Bytes(), []byte(`{"fields":`)) {
			end, _ := json.Marshal(fieldMemberEnd{count})
			if !bytes.Equal(s.Bytes(), end) {
				return errFieldMember
			}
			ended = true
			continue
		}
		var r archivedField
		if err := json.Unmarshal(s.Bytes(), &r); err != nil {
			return errFieldMember
		}
		// Strict canonical encoding rejects unknown/duplicate/missing keys and
		// lossy UTF-8 decoding. Every row inherits only the validated header's store.
		canonical, _ := json.Marshal(r)
		k := FieldTarget{StoreID: store, ObjectType: r.ObjectType, ObjectID: r.ObjectID, MarketID: r.MarketID, Locale: r.Locale, Field: r.Field}
		if !bytes.Equal(s.Bytes(), canonical) || r.SourceID == uuid.Nil || !k.valid() || r.Revision == uuid.Nil || !digestPattern.MatchString(r.SourceDigest) {
			return errFieldMember
		}
		if r.Value != "" {
			v, err := fieldValue(k, r.Value)
			if err != nil || v != r.Value {
				return errFieldMember
			}
		}
		count++
		batch = append(batch, r)
		if len(batch) == cap(batch) {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	if !ended {
		return errFieldMember
	}
	if err := flush(); err != nil {
		return err
	}
	clash, err := q.HasOverlappingTranslationSlugs(ctx)
	if err != nil {
		return err
	}
	if clash {
		return errFieldMember
	}
	return tx.Commit(ctx)
}
