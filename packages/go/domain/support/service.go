package support

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "tabcommerce.io/domain/support/internal/supportdb"
)

func visitor(token string) ([]byte, error) {
	if len(token) < 32 || len(token) > 256 {
		return nil, ErrForbidden
	}
	sum := sha256.Sum256([]byte(token))
	return sum[:], nil
}

func (s *Service) Send(ctx context.Context, token string, c Command) (Thread, error) {
	hash, err := visitor(token)
	if err != nil {
		return Thread{}, err
	}
	c.Action = "message"
	c.ExpectedVersion = 0
	return s.write(ctx, uuid.Nil, hash, Actor{Kind: "guest"}, c)
}

func (s *Service) Act(ctx context.Context, id uuid.UUID, a Actor, c Command) (Thread, error) {
	if a.ID == uuid.Nil || (a.Kind != "staff" && a.Kind != "bot") {
		return Thread{}, ErrForbidden
	}
	if id == uuid.Nil || c.ExpectedVersion < 1 {
		return Thread{}, ErrInvalid
	}
	switch c.Action {
	case "reply", "resolve":
	case "handoff":
		if a.Kind != "bot" {
			return Thread{}, ErrForbidden
		}
	case "takeover", "release":
		if a.Kind != "staff" {
			return Thread{}, ErrForbidden
		}
	default:
		return Thread{}, ErrInvalid
	}
	return s.write(ctx, id, nil, a, c)
}

func validKey(key string) bool {
	if len(key) < 1 || len(key) > 96 {
		return false
	}
	for _, r := range key {
		if r < 33 || r > 126 {
			return false
		}
	}
	return true
}

func (c Command) valid() bool {
	if !c.Origin.valid() {
		return false
	}
	if !validKey(c.IdempotencyKey) || len(c.Text) > 8192 || !utf8.ValidString(c.Text) || strings.ContainsRune(c.Text, 0) {
		return false
	}
	if c.Action != "message" && c.Action != "reply" {
		return c.Text == "" && len(c.Data) == 0
	}
	return c.Text != "" || len(c.Data) > 0
}

func transition(row db.CommerceSupportConversation, a Actor, c Command) (db.AdvanceParams, error) {
	p := db.AdvanceParams{ID: row.ID, Mode: row.Mode, NeedsReply: row.NeedsReply, Resolved: row.Resolved}
	if a.Kind != "guest" && c.ExpectedVersion != row.Version {
		return p, ErrConflict
	}
	if a.Kind == "bot" && (row.Mode != "bot" || !row.NeedsReply) {
		return p, ErrConflict
	}
	switch c.Action {
	case "message":
		p.NeedsReply = true
		p.Resolved = false
	case "reply":
		p.NeedsReply = false
		p.Resolved = false
		if a.Kind == "staff" {
			p.Mode = "human"
		}
	case "handoff", "takeover":
		p.Mode = "human"
	case "release":
		p.Mode = "bot"
	case "resolve":
		p.Resolved = true
		p.NeedsReply = false
	}
	return p, nil
}

func (s *Service) write(ctx context.Context, id uuid.UUID, hash []byte, a Actor, c Command) (Thread, error) {
	if c.CustomerID < 0 || c.OrderID < 0 || (c.Origin != nil || c.CustomerID != 0 || c.OrderID != 0) && a.Kind != "guest" {
		return Thread{}, ErrInvalid
	}
	customer := pgtype.Int8{Int64: c.CustomerID, Valid: c.CustomerID > 0}
	if c.OrderID != 0 && len(c.Data) > 0 {
		if !customer.Valid {
			return Thread{}, ErrForbidden
		}
		owned, err := db.New(s.db).CustomerOrder(ctx, db.CustomerOrderParams{ID: c.OrderID, CustomerID: customer})
		if err != nil {
			return Thread{}, err
		}
		if !owned {
			return Thread{}, ErrForbidden
		}
	}
	c.Text = strings.TrimSpace(c.Text)
	if !c.valid() {
		return Thread{}, ErrInvalid
	}
	// Only a digest of the request and a reference to the private object enter PostgreSQL.
	raw, err := json.Marshal(struct {
		Command
		Filename string
	}{c, c.Name})
	if err != nil {
		return Thread{}, err
	}
	h := sha256.New()
	h.Write(raw)
	h.Write(c.Data)
	digest := h.Sum(nil)
	var file pgtype.UUID
	if len(c.Data) > 0 {
		if replay, handled, err := s.checkUpload(ctx, id, hash, a, c, digest); handled || err != nil {
			return replay, err
		}
		// Skip storage and budget reservations while paused. The transactional
		// check below handles a pause racing the upload.
		if a.Kind == "bot" {
			d, err := db.New(s.db).GetDuty(ctx)
			if err != nil {
				return Thread{}, err
			}
			if d.Paused {
				return Thread{}, ErrConflict
			}
		}
		file, err = s.upload(ctx, c)
		if err != nil {
			return Thread{}, err
		}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Thread{}, err
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	var row db.CommerceSupportConversation
	guest := a.Kind == "guest"
	if guest {
		if err = q.EnsureVisitor(ctx, hash); err != nil {
			return Thread{}, err
		}
		row, err = q.LockVisitor(ctx, hash)
		a.ID = row.ID
	} else {
		row, err = q.LockConversation(ctx, id)
	}
	if err != nil {
		return Thread{}, lookupError(err)
	}
	// The conversation lock serializes deduplication, the authority check, log append and wakeup.
	prev, err := q.Previous(ctx, db.PreviousParams{ConversationID: row.ID, ActorKind: a.Kind, ActorID: a.ID, ClientKey: c.IdempotencyKey})
	var seq int64
	switch {
	case err == nil:
		if !bytes.Equal(prev.Digest, digest) {
			return Thread{}, ErrConflict
		}
		seq = prev.Seq
	case errors.Is(err, pgx.ErrNoRows):
		if a.Kind == "bot" {
			// Hold the shared fence through commit. Replays above return their original receipt.
			paused, err := q.LockDuty(ctx)
			if err != nil {
				return Thread{}, err
			}
			if paused {
				return Thread{}, ErrConflict
			}
		}
		next, err := transition(row, a, c)
		if err != nil {
			return Thread{}, err
		}
		// Repeat the ownership check under a row lock after any external upload.
		if c.OrderID != 0 {
			if !customer.Valid {
				return Thread{}, ErrForbidden
			}
			owned, err := q.CustomerOrder(ctx, db.CustomerOrderParams{ID: c.OrderID, CustomerID: customer})
			if err != nil {
				return Thread{}, err
			}
			if !owned {
				return Thread{}, ErrForbidden
			}
		}
		if file.Valid {
			n, err := q.Attach(ctx, uuid.UUID(file.Bytes))
			if err != nil {
				return Thread{}, err
			}
			if n != 1 {
				return Thread{}, ErrConflict
			}
		}
		// Only the final log append uses the store-wide activity ordering lock.
		if err = q.LockActivity(ctx); err != nil {
			return Thread{}, err
		}
		row, err = q.Advance(ctx, next)
		if err != nil {
			return Thread{}, err
		}
		seq = row.Version
		err = q.AppendMessage(ctx, db.AppendMessageParams{CustomerID: customer, OrderID: pgtype.Int8{Int64: c.OrderID, Valid: c.OrderID > 0}, ConversationID: row.ID, Seq: seq, ActorKind: a.Kind, ActorID: a.ID, Action: c.Action, Body: c.Text, FileID: file, ClientKey: c.IdempotencyKey, Digest: digest, CreatedAt: row.LastAt})
		if err != nil {
			return Thread{}, err
		}
		if c.Origin != nil {
			if err = c.Origin.save(ctx, q, row.ID, seq); err != nil {
				return Thread{}, err
			}
		}
	default:
		return Thread{}, err
	}
	result, err := history(ctx, q, row, seq-1, guest)
	if err != nil {
		return Thread{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Thread{}, err
	}
	return result, nil
}

func (s *Service) Erase(ctx context.Context, token string) error {
	hash, err := visitor(token)
	if err != nil {
		return err
	}
	return db.New(s.db).Erase(ctx, hash)
}

// Enabled governs storefront admission independently of any theme's visibility setting.
func (s *Service) Enabled(ctx context.Context) (bool, error) { return db.New(s.db).Enabled(ctx) }
