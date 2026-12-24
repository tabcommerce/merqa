// Package support holds the store's private conversation log and reply authority.
package support

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrBusy      = errors.New("support listener full")
	ErrInvalid   = errors.New("invalid support request")
	ErrConflict  = errors.New("support conversation changed")
	ErrNotFound  = errors.New("support item not found")
	ErrForbidden = errors.New("support operation forbidden")
)

type Service struct {
	watchers watchers
	db       *pgxpool.Pool
	dir      string
}

func New(db *pgxpool.Pool, assetsDir string) *Service { return &Service{db: db, dir: assetsDir} }

type Command struct {
	Origin          *Origin `json:"origin,omitempty"`
	CustomerID      int64   `json:"customer_id,omitempty"`
	OrderID         int64   `json:"order_id,omitempty"`
	Action          string  `json:"action"`
	Text            string  `json:"text,omitempty"`
	ExpectedVersion int64   `json:"expected_version"`
	IdempotencyKey  string  `json:"idempotency_key"`
	Name            string  `json:"-"`
	Data            []byte  `json:"-"`
}

type Actor struct {
	Kind string
	ID   uuid.UUID
}

type Conversation struct {
	ID         uuid.UUID `json:"id"`
	Version    int64     `json:"version"`
	LastSeq    int64     `json:"last_seq"`
	Mode       string    `json:"mode"`
	NeedsReply bool      `json:"needs_reply"`
	Resolved   bool      `json:"resolved"`
	LastAt     time.Time `json:"last_at"`
}

type Message struct {
	CustomerID string             `json:"customer_id,omitempty"`
	OrderID    string             `json:"order_id,omitempty"`
	Seq        int64              `json:"seq"`
	Actor      string             `json:"actor"`
	Action     string             `json:"action"`
	Text       string             `json:"text"`
	File       *SupportAttachment `json:"file,omitempty"`
	CreatedAt  time.Time          `json:"created_at"`
}

type SupportAttachment struct {
	ID   uuid.UUID `json:"id"`
	Mime string    `json:"mime"`
	Size int32     `json:"size"`
}

type File struct {
	Mime string
	Data []byte
}

type Thread struct {
	Conversation Conversation `json:"conversation"`
	Messages     []Message    `json:"messages"`
	More         bool         `json:"more"`
}

type ListInput struct {
	Since    string
	Activity bool
	Pending  bool
	Before   string
	Limit    int32
	Search   string
}

type Page struct {
	Items      []Conversation `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
}
