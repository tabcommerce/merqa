package externalappstub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	hookName  = "Sample app events"
	maxSeen   = 10_000
	maxEvents = 50
)

// topics is what the sample listens to, the scope each topic needs and where the resource is read back.
var topics = []struct{ topic, scope, path string }{
	{"product.changed", "products.read", "/products/%d"},
	{"product.deleted", "products.read", ""},
	{"inventory.changed", "inventory.read", "/inventory/%d"},
	{"collection.changed", "collections.read", "/collections/%d"},
	{"order.created", "orders.read", "/orders/%d"},
	{"order.paid", "orders.read", "/orders/%d"},
	{"order.fulfilled", "orders.read", "/orders/%d"},
	{"order.cancelled", "orders.read", "/orders/%d"},
	{"order.refunded", "orders.read", "/orders/%d"},
}

func readBackPath(topic string) string {
	for _, t := range topics {
		if t.topic == topic {
			return t.path
		}
	}
	return ""
}

// hook is a subscription this app made: whose events arrive there and the secret they are signed with.
type hook struct {
	store  *store
	secret string
}

// seenKey names an event by its store, issuer included: any site can sign events under another store's store_id.
type seenKey struct {
	store storeKey
	event uuid.UUID
}

type Event struct {
	ID       uuid.UUID `json:"id"`
	Version  int       `json:"version"`
	Type     string    `json:"type"`
	StoreID  uuid.UUID `json:"store_id"`
	Time     string    `json:"time"`
	Resource struct {
		ID int64 `json:"id"`
	} `json:"resource"`
}

// EventRecord is one event the app took, and what it did about it.
type EventRecord struct {
	ID         uuid.UUID
	Type       string
	Resource   int64
	Received   time.Time
	Duplicates int
	ReadBack   string
}

type queuedEvent struct {
	store *store
	hook  uuid.UUID
	event Event
}

type webhookView struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Revision int64     `json:"revision"`
}

// snippet: subscribe
// subscribe makes the store's one subscription match the granted scopes. It reads what exists first, so
// authorizing again updates the subscription instead of adding another.
func (a *App) subscribe(ctx context.Context, s *store) error {
	if a.cfg.WebhookURL == "" {
		s.webhook = "off: the app was started without a public webhook address"
		return nil
	}
	var existing []webhookView
	if _, err := a.call(ctx, s, http.MethodGet, "/webhooks", nil, &existing); err != nil {
		return err
	}
	current := webhookView{ID: uuid.New()}
	if i := slices.IndexFunc(existing, func(w webhookView) bool { return w.Name == hookName }); i >= 0 {
		current = existing[i]
	}
	var wanted []string
	for _, t := range topics {
		if slices.Contains(s.scopes, t.scope) {
			wanted = append(wanted, t.topic)
		}
	}
	if len(wanted) == 0 {
		s.webhook = "off: no granted scope has events"
		if current.Revision == 0 {
			return nil
		}
		_, err := a.call(ctx, s, http.MethodPost, "/webhooks/"+current.ID.String()+"/remove", map[string]any{"expected_revision": current.Revision}, nil)
		return err
	}
	// Known here before the store knows it: the first event can arrive before this request returns.
	signing, ok := a.listen(current.ID, s)
	if !ok {
		// The ID in this store's list is another store's subscription. Leave that alone and create one here.
		current = webhookView{ID: uuid.New()}
		signing, _ = a.listen(current.ID, s)
	}
	_, err := a.call(ctx, s, http.MethodPut, "/webhooks/"+current.ID.String(), map[string]any{
		"expected_revision": current.Revision, // 0 creates it under the ID this app chose
		"name":              hookName,
		"state":             "active",
		"topics":            wanted,
		"callback_url":      a.cfg.WebhookURL + WebhookPath + current.ID.String(),
		"signing_secret":    signing,
	}, nil)
	if err == nil {
		s.webhook = current.ID.String()
	}
	return err
}

// endsnippet

// listen returns the secret events under id are signed with. It refuses an ID that belongs to another store.
func (a *App) listen(id uuid.UUID, s *store) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if h := a.hooks[id]; h != nil {
		if h.store == s {
			return h.secret, true
		}
		if h.store.key != s.key {
			return "", false
		}
	}
	h := &hook{store: s, secret: secret(32)}
	a.hooks[id] = h
	return h.secret, true
}

// snippet: verify
// verifySignature checks the X-Merqa-Signature header, t=<unix seconds>,v1=<hex>: an HMAC-SHA256 over
// the timestamp, a dot and the exact bytes received. A signature older than five minutes is refused, so
// a captured request cannot be replayed later.
func verifySignature(secret, header string, body []byte, now time.Time) error {
	stamp, rest, ok := strings.Cut(header, ",")
	stamp, isTime := strings.CutPrefix(stamp, "t=")
	given, isV1 := strings.CutPrefix(rest, "v1=")
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if !ok || !isTime || !isV1 || err != nil {
		return errors.New("malformed signature")
	}
	if age := now.Sub(time.Unix(seconds, 0)); age > 5*time.Minute || age < -5*time.Minute {
		return errors.New("signature timestamp out of range")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "."))
	mac.Write(body)
	sent, err := hex.DecodeString(given)
	if err != nil || !hmac.Equal(sent, mac.Sum(nil)) {
		return errors.New("signature does not match")
	}
	return nil
}

// endsnippet

// snippet: receive
// receive verifies, deduplicates and answers; the work happens afterwards. Nothing in the body is
// believed before its signature is checked.
func (a *App) receive(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("hook"))
	a.mu.Lock()
	h := a.hooks[id]
	a.mu.Unlock()
	if err != nil || h == nil {
		http.Error(w, "unknown webhook", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if err := verifySignature(h.secret, r.Header.Get("X-Merqa-Signature"), body, a.cfg.Now()); err != nil {
		a.cfg.Logger.Warn("webhook refused", "webhook", id, "reason", err)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	var e Event
	if json.Unmarshal(body, &e) != nil || e.Version != 1 || e.ID == uuid.Nil || e.StoreID != h.store.key.StoreID || r.Header.Get("X-Merqa-Event-ID") != e.ID.String() {
		http.Error(w, "not an event of this store", http.StatusUnprocessableEntity)
		return
	}
	if !a.accept(h.store, id, e) {
		// The store sends it again later.
		http.Error(w, "queue full", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// endsnippet

// accept records an event once. A duplicate is accepted without doing its work again.
func (a *App) accept(s *store, hook uuid.UUID, e Event) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := seenKey{s.key, e.ID}
	if a.seen[key] {
		for i := range s.events {
			if s.events[i].ID == e.ID {
				s.events[i].Duplicates++
			}
		}
		return true
	}
	select {
	case a.queue <- queuedEvent{s, hook, e}:
	default:
		return false
	}
	if len(a.seenLog) >= maxSeen {
		delete(a.seen, a.seenLog[0])
		a.seenLog = a.seenLog[1:]
	}
	a.seen[key] = true
	a.seenLog = append(a.seenLog, key)
	s.events = append(s.events, EventRecord{ID: e.ID, Type: e.Type, Resource: e.Resource.ID, Received: a.cfg.Now(), ReadBack: "waiting"})
	if len(s.events) > maxEvents {
		s.events = s.events[1:]
	}
	return true
}

// Run does the work of accepted events until ctx ends. Without events it does nothing: the app never
// polls a store.
func (a *App) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case q := <-a.queue:
			result := a.work(ctx, q)
			a.mu.Lock()
			for i := range q.store.events {
				if q.store.events[i].ID == q.event.ID {
					q.store.events[i].ReadBack = result
				}
			}
			a.mu.Unlock()
			a.cfg.Logger.Info("event handled", "store", q.event.StoreID, "event", q.event.ID, "type", q.event.Type, "result", result)
		}
	}
}

// work reads the resource back: the event says what changed, the API says what it is now.
func (a *App) work(ctx context.Context, q queuedEvent) string {
	s := q.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.event.Type == "app.uninstalled" {
		if s.webhook != q.hook.String() {
			return "ignored: an earlier installation" // the app was installed again before this arrived
		}
		s.drop(StateUninstalled)
		return "tokens deleted"
	}
	path := readBackPath(q.event.Type)
	if path == "" {
		return "nothing to read"
	}
	var resource struct {
		Name string `json:"name"`
	}
	status, err := a.call(ctx, s, http.MethodGet, fmt.Sprintf(path, q.event.Resource.ID), nil, &resource)
	switch {
	case status == http.StatusNotFound:
		return "gone"
	case err != nil:
		return err.Error()
	case resource.Name != "":
		return "read: " + resource.Name
	}
	return "read"
}
