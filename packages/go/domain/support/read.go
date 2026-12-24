package support

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "tabcommerce.io/domain/support/internal/supportdb"
)

func lookupError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
func conversation(row db.CommerceSupportConversation) Conversation {
	return Conversation{ID: row.ID, Version: row.Version, LastSeq: row.Version, Mode: row.Mode, NeedsReply: row.NeedsReply, Resolved: row.Resolved, LastAt: row.LastAt.Time}
}
func (s *Service) Visit(ctx context.Context, token string, after int64) (Thread, error) {
	hash, err := visitor(token)
	if err != nil {
		return Thread{}, err
	}
	q := db.New(s.db)
	row, err := q.Visitor(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Thread{Messages: []Message{}}, nil
	}
	if err != nil {
		return Thread{}, err
	}
	return history(ctx, q, row, after, true)
}
func (s *Service) Read(ctx context.Context, id uuid.UUID, after int64) (Thread, error) {
	q := db.New(s.db)
	row, err := q.Conversation(ctx, id)
	if err != nil {
		return Thread{}, lookupError(err)
	}
	return history(ctx, q, row, after, false)
}

func history(ctx context.Context, q *db.Queries, row db.CommerceSupportConversation, after int64, guest bool) (Thread, error) {
	if after < 0 {
		return Thread{}, ErrInvalid
	}
	rows, err := q.History(ctx, db.HistoryParams{ConversationID: row.ID, Seq: after, Through: row.Version, Guest: guest})
	if err != nil {
		return Thread{}, err
	}
	out := Thread{Conversation: conversation(row), Messages: make([]Message, 0, len(rows)), More: len(rows) > 50}
	for _, r := range rows[:min(50, len(rows))] {
		m := Message{Seq: r.Seq, Actor: r.ActorKind, Action: r.Action, Text: r.Body, CreatedAt: r.CreatedAt.Time}
		if guest && m.Actor != "guest" {
			m.Actor = "store"
		}
		if r.FileID.Valid {
			m.File = &SupportAttachment{ID: r.FileID.Bytes, Mime: r.Mime.String, Size: r.SizeBytes.Int32}
		}
		out.Messages = append(out.Messages, m)
	}
	return out, nil
}

func (s *Service) List(ctx context.Context, in ListInput) (Page, error) {
	if in.Limit == 0 {
		in.Limit = 25
	}
	if in.Limit < 1 || in.Limit > 100 || len(in.Search) > 128 || len(in.Before) > 128 || strings.ContainsRune(in.Search, 0) {
		return Page{}, ErrInvalid
	}
	p := db.InboxParams{PageSize: in.Limit + 1, Term: strings.TrimSpace(in.Search), BeforeAt: pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}}
	if in.Before != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(in.Before)
		if err != nil || len(decoded) <= 16 {
			return Page{}, ErrInvalid
		}
		copy(p.BeforeID[:], decoded[:16])
		stamp, err := time.Parse(time.RFC3339Nano, string(decoded[16:]))
		if err != nil {
			return Page{}, ErrInvalid
		}
		p.BeforeAt = pgtype.Timestamptz{Time: stamp, Valid: true}
	}
	if p.Term != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}
	q := db.New(s.db)
	var rows []db.CommerceSupportConversation
	var err error
	if in.Pending {
		if p.Term != "" {
			return Page{}, ErrInvalid
		}
		rows, err = q.Pending(ctx, db.PendingParams{BeforeAt: p.BeforeAt, BeforeID: p.BeforeID, PageSize: p.PageSize})
	} else {
		rows, err = q.Inbox(ctx, p)
	}
	if err != nil {
		return Page{}, err
	}
	page := Page{Items: make([]Conversation, 0, len(rows))}
	for _, r := range rows {
		if len(page.Items) == int(in.Limit) {
			last := page.Items[len(page.Items)-1]
			page.NextCursor = base64.RawURLEncoding.EncodeToString(append(last.ID[:], last.LastAt.UTC().Format(time.RFC3339Nano)...))
			break
		}
		page.Items = append(page.Items, conversation(r))
	}
	return page, nil
}
