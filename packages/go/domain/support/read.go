package support

import (
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"strconv"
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
		if !guest {
			if r.CustomerID.Valid {
				m.CustomerID = strconv.FormatInt(r.CustomerID.Int64, 10)
			}
			if r.OrderID.Valid {
				m.OrderID = strconv.FormatInt(r.OrderID.Int64, 10)
			}
		}
		if r.FileID.Valid {
			m.File = &SupportAttachment{ID: r.FileID.Bytes, Mime: r.Mime.String, Size: r.SizeBytes.Int32}
		}
		out.Messages = append(out.Messages, m)
	}
	return out, nil
}

var hanPair = regexp.MustCompile(`^[㐀-䶿一-鿿]{2}$`)

func (s *Service) List(ctx context.Context, in ListInput) (Page, error) {
	if in.Limit == 0 {
		in.Limit = 25
	}
	if in.Limit < 1 || in.Limit > 100 || len(in.Search) > 128 || len(in.Before) > 128 || strings.ContainsRune(in.Search, 0) {
		return Page{}, ErrInvalid
	}
	if len(in.Since) > 128 || in.Activity && (in.Before != "" || in.Search != "" || in.Pending) || !in.Activity && in.Since != "" {
		return Page{}, ErrInvalid
	}
	term := strings.TrimSpace(in.Search)
	p, err := inboxCursor(in)
	if err != nil {
		return Page{}, err
	}
	if term != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}
	q := db.New(s.db)
	var rows []db.CommerceSupportConversation
	if in.Pending {
		if term != "" {
			return Page{}, ErrInvalid
		}
		rows, err = q.Pending(ctx, db.PendingParams{BeforeAt: p.BeforeAt, BeforeID: p.BeforeID, PageSize: p.PageSize})
	} else if hanPair.MatchString(term) {
		rows, err = q.SearchHan(ctx, db.SearchHanParams{BeforeAt: p.BeforeAt, BeforeID: p.BeforeID, PageSize: p.PageSize, Pair: term})
	} else if term != "" {
		pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(term) + "%"
		rows, err = q.Search(ctx, db.SearchParams{BeforeAt: p.BeforeAt, BeforeID: p.BeforeID, PageSize: p.PageSize, Pattern: pattern})
	} else if in.Activity {
		rows, err = q.Activity(ctx, db.ActivityParams{SinceAt: p.BeforeAt, SinceID: p.BeforeID, PageSize: p.PageSize})
	} else {
		rows, err = q.Inbox(ctx, p)
	}
	if err != nil {
		return Page{}, err
	}
	return inboxPage(in, rows), nil
}

func inboxCursor(in ListInput) (db.InboxParams, error) {
	p := db.InboxParams{PageSize: in.Limit + 1, BeforeAt: pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}}
	if in.Activity {
		in.Before = in.Since
		p.BeforeAt.InfinityModifier = pgtype.NegativeInfinity
	}
	if in.Before != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(in.Before)
		if err != nil || len(decoded) <= 16 {
			return db.InboxParams{}, ErrInvalid
		}
		copy(p.BeforeID[:], decoded[:16])
		stamp, err := time.Parse(time.RFC3339Nano, string(decoded[16:]))
		if err != nil {
			return db.InboxParams{}, ErrInvalid
		}
		p.BeforeAt = pgtype.Timestamptz{Time: stamp, Valid: true}
	}

	return p, nil
}

func inboxPage(in ListInput, rows []db.CommerceSupportConversation) Page {
	page := Page{Items: make([]Conversation, 0, len(rows))}
	for _, r := range rows {
		if len(page.Items) == int(in.Limit) {
			last := page.Items[len(page.Items)-1]
			page.NextCursor = base64.RawURLEncoding.EncodeToString(append(last.ID[:], last.LastAt.UTC().Format(time.RFC3339Nano)...))
			break
		}
		page.Items = append(page.Items, conversation(r))
	}
	if in.Activity {
		page.NextCursor = in.Since
		if len(page.Items) > 0 {
			last := page.Items[len(page.Items)-1]
			page.NextCursor = base64.RawURLEncoding.EncodeToString(append(last.ID[:], last.LastAt.UTC().Format(time.RFC3339Nano)...))
		}
	}
	return page
}

// Metrics covers the trailing days, clipped to the store's retained history.
type Metrics struct {
	Start           time.Time `json:"start"`
	End             time.Time `json:"end"`
	Conversations   int64     `json:"conversations"`
	Inbound         int64     `json:"inbound"`
	StaffReplies    int64     `json:"staff_replies"`
	BotReplies      int64     `json:"bot_replies"`
	Handoffs        int64     `json:"handoffs"`
	Resolutions     int64     `json:"resolutions"`
	Attachments     int64     `json:"attachments"`
	TextBytes       int64     `json:"text_bytes"`
	AttachmentBytes int64     `json:"attachment_bytes"`
}

func (s *Service) Metrics(ctx context.Context, days int) (Metrics, error) {
	if days < 1 || days > 90 {
		return Metrics{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	end := time.Now().UTC()
	start := end.AddDate(0, 0, -days)
	r, err := db.New(s.db).Metrics(ctx, db.MetricsParams{StartAt: pgtype.Timestamptz{Time: start, Valid: true}, EndAt: pgtype.Timestamptz{Time: end, Valid: true}})
	if err != nil {
		return Metrics{}, err
	}
	return Metrics{Start: start, End: end, Conversations: r.Conversations, Inbound: r.Inbound, StaffReplies: r.StaffReplies, BotReplies: r.BotReplies, Handoffs: r.Handoffs, Resolutions: r.Resolutions, Attachments: r.Attachments, TextBytes: r.TextBytes, AttachmentBytes: r.AttachmentBytes}, nil
}
