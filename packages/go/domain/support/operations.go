package support

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "tabcommerce.io/domain/support/internal/supportdb"
)

// Origin is a visitor claim, not a verified order/product relationship.
type Origin struct {
	ProductID string `json:"product_id,omitempty"`
	VariantID string `json:"variant_id,omitempty"`
	Market    string `json:"market,omitempty"`
	Language  string `json:"language,omitempty"`
}

func optionalID(v string) int64 {
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != v {
		return -1
	}
	return n
}

var operationCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,47}$`)

func validCode(v string) bool { return v == "" || operationCode.MatchString(v) }

func (o *Origin) valid() bool {
	if o == nil {
		return true
	}
	return *o != (Origin{}) && optionalID(o.ProductID) >= 0 && optionalID(o.VariantID) >= 0 && (o.VariantID == "" || o.ProductID != "") && validCode(o.Market) && validCode(o.Language)
}

func (o *Origin) save(ctx context.Context, q *db.Queries, id uuid.UUID, seq int64) error {
	return q.AddOrigin(ctx, db.AddOriginParams{ConversationID: id, Seq: seq, ProductID: optionalID(o.ProductID), VariantID: optionalID(o.VariantID), Market: o.Market, Language: o.Language})
}

// RecordFields replaces the current internal handover as a unit. Empty fields
// clear previous values. Owner is a merchant label; it grants no permissions.
type RecordFields struct {
	Reason  string   `json:"reason,omitempty" maxLength:"48"`
	Outcome string   `json:"outcome,omitempty" maxLength:"48"`
	Tags    []string `json:"tags,omitempty" maxItems:"8"`
	Summary string   `json:"summary,omitempty" maxLength:"2048"`
	Task    string   `json:"task,omitempty" maxLength:"512"`
	Owner   string   `json:"owner,omitempty" maxLength:"96"`
	DueAt   string   `json:"due_at,omitempty" format:"date-time"`
	Status  string   `json:"status,omitempty" enum:"open,done"`
}

type RecordUpdate struct {
	RecordFields
	ExpectedVersion  int64  `json:"expected_version" minimum:"1"`
	ExpectedRevision int64  `json:"expected_revision" minimum:"0"`
	SourceSeq        int64  `json:"source_seq" minimum:"1"`
	IdempotencyKey   string `json:"idempotency_key" maxLength:"96" minLength:"1"`
}

type SupportRecord struct {
	RecordFields
	Version          int64   `json:"version"`
	Revision         int64   `json:"revision"`
	SourceSeq        int64   `json:"source_seq,omitempty"`
	UpdatedAt        string  `json:"updated_at,omitempty"`
	Actor            string  `json:"actor,omitempty"`
	ActorID          string  `json:"actor_id,omitempty"`
	UnverifiedOrigin *Origin `json:"unverified_origin,omitempty"`
	OriginSeq        int64   `json:"origin_seq,omitempty"`
}

func validNote(v string, n int) bool {
	return len(v) <= n && utf8.ValidString(v) && !strings.ContainsRune(v, 0) && (v == "" || strings.TrimSpace(v) != "")
}

func (r RecordUpdate) validate() (pgtype.Timestamptz, error) {
	var due pgtype.Timestamptz
	if r.ExpectedVersion < 1 || r.ExpectedRevision < 0 || r.SourceSeq < 1 || r.SourceSeq > r.ExpectedVersion || !validKey(r.IdempotencyKey) || !validCode(r.Reason) || !validCode(r.Outcome) || len(r.Tags) > 8 || !validNote(r.Summary, 2048) || !validNote(r.Task, 512) || !validNote(r.Owner, 96) {
		return due, ErrInvalid
	}
	seen := map[string]bool{}
	for _, tag := range r.Tags {
		if !operationCode.MatchString(tag) || seen[tag] {
			return due, ErrInvalid
		}
		seen[tag] = true
	}
	if r.Task == "" {
		if r.Status != "" || r.DueAt != "" || r.Owner != "" {
			return due, ErrInvalid
		}
		return due, nil
	}
	at, err := time.Parse(time.RFC3339, r.DueAt)
	if err != nil || at.Year() < 1 || r.Owner == "" || (r.Status != "open" && r.Status != "done") {
		return due, ErrInvalid
	}
	return pgtype.Timestamptz{Time: at.UTC(), Valid: true}, nil
}

// SaveRecord shares the log writer's conversation lock but does not send a
// public message, move the inbox cursor, transfer control or wake any bots.
func (s *Service) SaveRecord(ctx context.Context, id uuid.UUID, a Actor, r RecordUpdate) error {
	if a.ID == uuid.Nil || (a.Kind != "staff" && a.Kind != "bot") {
		return ErrForbidden
	}
	due, err := r.validate()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	thread, err := q.LockConversation(ctx, id)
	if err != nil {
		return lookupError(err)
	}
	old, err := q.GetRecord(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if old.ActorKind == a.Kind && old.ActorID == a.ID && old.ClientKey == r.IdempotencyKey {
		if bytes.Equal(old.Digest, digest[:]) {
			return nil
		}
		return ErrConflict
	}
	if thread.Version != r.ExpectedVersion || old.Revision != r.ExpectedRevision {
		return ErrConflict
	}
	if r.Tags == nil {
		r.Tags = []string{}
	}
	n, err := q.SaveRecord(ctx, db.SaveRecordParams{
		ID: id, SourceSeq: r.SourceSeq, Revision: old.Revision + 1, ActorKind: a.Kind, ActorID: a.ID,
		ClientKey: r.IdempotencyKey, Digest: digest[:], Reason: r.Reason, Outcome: r.Outcome, Tags: r.Tags,
		Summary: r.Summary, Owner: r.Owner, DueAt: due, Status: r.Status, Task: r.Task,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return tx.Commit(ctx)
}

func (s *Service) Record(ctx context.Context, id uuid.UUID) (SupportRecord, error) {
	var out SupportRecord
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	thread, err := q.Conversation(ctx, id)
	if err != nil {
		return out, lookupError(err)
	}
	out.Version = thread.Version
	r, err := q.GetRecord(ctx, id)
	if err == nil {
		out.RecordFields = RecordFields{Reason: r.Reason, Outcome: r.Outcome, Tags: r.Tags, Summary: r.Summary, Owner: r.Owner, Status: r.Status, Task: r.Task}
		out.UpdatedAt = r.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)
		out.Actor, out.ActorID, out.Revision, out.SourceSeq = r.ActorKind, r.ActorID.String(), r.Revision, r.SourceSeq
		if r.DueAt.Valid {
			out.DueAt = r.DueAt.Time.UTC().Format(time.RFC3339)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	origin, err := q.LastOrigin(ctx, db.LastOriginParams{ConversationID: id, Seq: thread.Version})
	if err == nil {
		o := &Origin{Market: origin.Market, Language: origin.Language}
		if origin.ProductID > 0 {
			o.ProductID = strconv.FormatInt(origin.ProductID, 10)
		}
		if origin.VariantID > 0 {
			o.VariantID = strconv.FormatInt(origin.VariantID, 10)
		}
		out.UnverifiedOrigin, out.OriginSeq = o, origin.Seq
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	return out, tx.Commit(ctx)
}
