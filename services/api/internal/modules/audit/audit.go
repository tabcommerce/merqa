// Package audit records every write the Admin makes in a store's Woo and
// lists them back (PRD FR-10).
package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Actor is who acts, in which store.
type Actor struct {
	SupportName   string
	IntegrationID uuid.UUID
	StoreID       uuid.UUID
	UserID        uuid.UUID
}

// CheckSupportReplacement applies the single-delete limit to settings that
// replace a whole collection. Compare identities under the writer's lock:
// additions may disguise removals if we compare just the lengths.
func CheckSupportReplacement[T any, K comparable](actor Actor, before, after []T, id func(T) K) error {
	if actor.SupportName == "" || len(before) < 2 {
		return nil
	}
	removed := make(map[K]struct{}, len(before))
	for _, item := range before {
		removed[id(item)] = struct{}{}
	}
	for _, item := range after {
		delete(removed, id(item))
	}
	if len(removed) > 1 {
		return &adminerr.Error{Status: 403, Code: "support_forbidden", Message: "Support cannot remove multiple records at once."}
	}
	return nil
}

type Deps struct {
	DB     sqlc.DBTX
	Logger *slog.Logger
}

type Log struct {
	deps Deps
}

func New(deps Deps) *Log {
	return &Log{deps: deps}
}

// Write describes one write. Before and After are limited to the fields
// written (Fields picks them from Woo objects). The log keeps only their
// summaries (summarize): the platform stores no Woo commerce values.
type Write struct {
	Action       string
	ResourceType string
	ResourceID   string
	Request      any
	Before       any
	After        any
}

var verbSeparators = strings.NewReplacer("-", "_", ".", "_")

// OperationAction names an audit event for a route operation such as mark-paid or stock.count.
func OperationAction(resource, operation string) string {
	return resource + "." + verbSeparators.Replace(operation)
}

// maxFailureText bounds the failure message kept: Woo's text can quote what was sent.
const maxFailureText = 300

// RecordSupport commits the staff attribution with the catalog change.
// If the event cannot be saved the caller must roll back the mutation.
func RecordSupport(ctx context.Context, q *sqlc.Queries, a Actor, w Write) error {
	body := payload(w)
	body["support_name"] = a.SupportName
	changes, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{Action: w.Action, ResourceType: w.ResourceType, ResourceID: w.ResourceID, Changes: changes, Outcome: "succeeded"})
}

type supportKey struct{}
type supportChange struct {
	actor    Actor
	recorded atomic.Bool
}

// TrackSupport attributes module events even when the module constructs
// its own actor. For successful commands without a module event, record the
// operation ID alone, never the body, query, preview URL or request headers.
func (l *Log) TrackSupport(ctx context.Context, actor Actor, operation string) (context.Context, func()) {
	change := &supportChange{actor: actor}
	ctx = context.WithValue(ctx, supportKey{}, change)
	return ctx, func() {
		if !change.recorded.Load() {
			l.Record(ctx, actor, Write{Action: "support.change", ResourceType: "admin_operation", ResourceID: operation}, nil)
		}
	}
}

// Record stores a write and its outcome. The write already happened (or
// not) in Woo, so a failure here is logged, not returned.
func (l *Log) Record(ctx context.Context, actor Actor, w Write, outcome error) {
	change, _ := ctx.Value(supportKey{}).(*supportChange)
	if change != nil {
		actor = change.actor
	}
	body := payload(w)
	if actor.SupportName != "" {
		body["support_name"] = actor.SupportName
	}
	if actor.IntegrationID != uuid.Nil {
		body = map[string]any{"v": 2, "integration_id": actor.IntegrationID}
	}
	changes, err := json.Marshal(body)
	if err != nil {
		changes = []byte(`{"v":2}`)
	}
	status, message := "succeeded", pgtype.Text{}
	if outcome != nil {
		// The merchant reads this: Woo's own message, not the wire format.
		text := outcome.Error()
		var we *adminerr.Error
		if errors.As(outcome, &we) && we.Message != "" {
			text = we.Message
		}
		if actor.IntegrationID != uuid.Nil {
			text = "Integration request failed; inspect its request receipt."
		}
		status, message = "failed", pgtype.Text{String: failureText(text), Valid: true}
		// The browser left or the site went quiet: PHP may still have
		// finished the write.
		if errors.Is(outcome, adminerr.ErrUnreachable) || errors.Is(outcome, context.Canceled) || errors.Is(outcome, context.DeadlineExceeded) {
			status = "unknown"
		}
	}
	err = sqlc.New(l.deps.DB).InsertAuditEvent(context.WithoutCancel(ctx), sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor.UserID, Valid: actor.UserID != uuid.Nil},
		Action: w.Action, ResourceType: w.ResourceType, ResourceID: w.ResourceID,
		Changes: changes, Outcome: status, Error: message,
	})
	if err == nil && change != nil {
		change.recorded.Store(true)
	}
	if err != nil {
		l.deps.Logger.Error("audit event not recorded", "store_id", actor.StoreID, "action", w.Action,
			"resource_id", w.ResourceID, "error", err)
	}
}

// payload is the stored form of a write: {"v":2, "request"|"before"|"after": {field: summary}}.
func payload(w Write) map[string]any {
	out := map[string]any{"v": 2}
	for key, part := range map[string]any{"request": w.Request, "before": w.Before, "after": w.After} {
		if s := summarize(part); s != nil {
			out[key] = s
		}
	}
	return out
}

// summarize keeps an object's field names. Numbers, booleans and null stay as they are (counts,
// flags); any other value becomes "h:" and 12 hex digits of the SHA-256 of its JSON, so a reader
// can tell which fields changed without the platform keeping the values. A value that is not
// an object is summarized under "_".
func summarize(v any) any {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var decoded any
	if json.Unmarshal(raw, &decoded) != nil || decoded == nil {
		return nil
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		return map[string]any{"_": summaryValue(decoded)}
	}
	out := make(map[string]any, len(object))
	for k, value := range object {
		out[k] = summaryValue(value)
	}
	return out
}

func summaryValue(v any) any {
	switch v.(type) {
	case nil, bool, float64:
		return v
	}
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return "h:" + hex.EncodeToString(sum[:6])
}

// failureText cuts a failure message to maxFailureText characters.
func failureText(text string) string {
	if utf8.RuneCountInString(text) <= maxFailureText {
		return text
	}
	return string([]rune(text)[:maxFailureText]) + "…"
}

// Fields picks keys from a JSON object (a Woo response), for Before/After.
func Fields(raw json.RawMessage, keys []string) map[string]any {
	var all map[string]any
	if json.Unmarshal(raw, &all) != nil {
		return nil
	}
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if v, ok := all[k]; ok {
			out[k] = v
		}
	}
	return out
}

type ActivityEvent struct {
	ID           int64           `json:"id"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resource_type"`
	ResourceID   string          `json:"resource_id"`
	Changes      json.RawMessage `json:"changes"`
	Outcome      string          `json:"outcome" enum:"succeeded,failed,unknown"`
	Error        string          `json:"error,omitempty"`
	UserName     string          `json:"user_name"`
	UserEmail    string          `json:"user_email"`
	CreatedAt    time.Time       `json:"created_at"`
}

// List returns events newest first, optionally for one resource, older than
// beforeID when it is not 0.
func (l *Log) List(ctx context.Context, storeID uuid.UUID, resourceType, resourceID string, beforeID int64, limit int) ([]ActivityEvent, error) {
	rows, err := sqlc.New(l.deps.DB).ListAuditEvents(ctx, sqlc.ListAuditEventsParams{ResourceType: resourceType, ResourceID: resourceID,
		BeforeID: pgtype.Int8{Int64: beforeID, Valid: beforeID > 0}, MaxRows: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]ActivityEvent, 0, len(rows))
	for _, r := range rows {
		if r.UserName == "" {
			var support struct {
				Name string `json:"support_name"`
			}
			if json.Unmarshal(r.Changes, &support) == nil && support.Name != "" {
				r.UserName = "Merqa support · " + support.Name
			}
		}
		out = append(out, ActivityEvent{
			ID: r.ID, Action: r.Action, ResourceType: r.ResourceType, ResourceID: r.ResourceID, Changes: r.Changes,
			Outcome: r.Outcome, Error: html.UnescapeString(r.Error.String), UserName: r.UserName, UserEmail: r.UserEmail, CreatedAt: r.CreatedAt,
		})
	}
	return out, nil
}
