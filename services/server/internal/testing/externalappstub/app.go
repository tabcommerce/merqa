// Package externalappstub is the sample external app: the code behind docs/api/external-apps.md and the
// app side of the end-to-end tests. It does everything the contract asks of an app's server
// (packages/contracts/external-apps.md §13) and keeps its state in memory. A real app stores its tokens
// sealed in its own database; this one asks for authorization again after a restart.
package externalappstub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/publichttp"
)

const (
	MetadataPath = "/client.json"
	CallbackPath = "/oauth/callback"
	OpenPath     = "/open"
	WebhookPath  = "/webhooks/"
)

// Config is what an operator chooses. ClientID is the exact address the metadata is served at: it is the
// app's identity, so changing it makes another app.
type Config struct {
	ClientID  string
	PublicURL string // the https origin of the app's pages, on the host of ClientID
	// WebhookURL is the origin events are sent to: public https on the default port, or, when ClientID is
	// itself on loopback http, this machine. Empty: the app takes no events.
	WebhookURL string
	Name       string
	Handle     string
	Scopes     []string // the most the app may ever ask for
	// Development admits stores on loopback http. Outside it every store is a public https origin.
	Development bool
	Logger      *slog.Logger
	Now         func() time.Time
}

type App struct {
	cfg      Config
	public   *http.Client
	loopback *http.Client
	queue    chan queuedEvent

	// One code exchange at a time: the last grant the store issued is the one that is kept.
	exchange sync.Mutex

	mu       sync.Mutex
	sessions map[string]*session
	pending  map[string]pending
	stores   map[storeKey]*store
	hooks    map[uuid.UUID]*hook
	seen     map[seenKey]bool
	seenLog  []seenKey
	lookups  []time.Time
}

func New(cfg Config) (*App, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	id, err := url.Parse(cfg.ClientID)
	if err != nil || id.Path == "" || id.Path == "/" {
		return nil, errors.New("client ID must be the full address of the metadata document")
	}
	pages, err := url.Parse(cfg.PublicURL)
	if err != nil || pages.Scheme != "https" || pages.Path != "" || pages.Hostname() != id.Hostname() {
		return nil, errors.New("public URL must be an https origin on the client ID's host")
	}
	if cfg.WebhookURL != "" {
		u, err := url.Parse(cfg.WebhookURL)
		local := cfg.Development && err == nil && id.Scheme == "http" && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
		if err != nil || u.Path != "" || !local && (u.Scheme != "https" || u.Port() != "") {
			return nil, errors.New("webhook URL must be an https origin on the default port")
		}
	}
	if len(cfg.Scopes) == 0 {
		return nil, errors.New("an app asks for at least one scope")
	}
	return &App{
		cfg: cfg, public: storeClient(publichttp.DialContext), loopback: storeClient(dialLoopback),
		queue: make(chan queuedEvent, 64), sessions: map[string]*session{}, pending: map[string]pending{},
		stores: map[storeKey]*store{}, hooks: map[uuid.UUID]*hook{}, seen: map[seenKey]bool{},
	}, nil
}

// storeClient never follows a redirect and never uses a proxy: tokens go to the store's own origin only.
func storeClient(dial func(context.Context, string, string) (net.Conn, error)) *http.Client {
	return &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{DialContext: dial, TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 32 << 10, DisableKeepAlives: true, ForceAttemptHTTP2: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// dialLoopback serves development stores. It cannot leave this machine, whatever the name resolves to.
func dialLoopback(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		host = "127.0.0.1"
	}
	return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(host, port))
}

func (a *App) client(issuer string) *http.Client {
	if strings.HasPrefix(issuer, "http://") {
		return a.loopback
	}
	return a.public
}

// Metadata is the document the store reads at the client ID.
func (a *App) Metadata() map[string]any {
	merqa := map[string]any{"manifest_version": 1, "app_url": a.cfg.PublicURL + OpenPath}
	if a.cfg.Handle != "" {
		merqa["handle"] = a.cfg.Handle
	}
	if u, err := url.Parse(a.cfg.WebhookURL); err == nil && u.Hostname() != "" {
		merqa["webhook_hosts"] = []string{u.Host}
	}
	return map[string]any{
		"client_id":                  a.cfg.ClientID,
		"client_name":                a.cfg.Name,
		"redirect_uris":              []string{a.cfg.PublicURL + CallbackPath},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"scope":                      strings.Join(a.cfg.Scopes, " "),
		"merqa":                      merqa,
	}
}

func (a *App) serveMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a.Metadata())
}

// Handler serves the metadata, the app's pages and the webhook endpoint.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	id, _ := url.Parse(a.cfg.ClientID)
	mux.HandleFunc("GET "+id.Path, a.serveMetadata)
	mux.HandleFunc("POST "+WebhookPath+"{hook}", a.receive)

	// Pages and their forms. Another site can link to them but cannot submit them.
	pages := http.NewServeMux()
	pages.HandleFunc("GET /{$}", a.home)
	pages.HandleFunc("GET "+OpenPath, a.open)
	pages.HandleFunc("POST /connect", a.connect)
	pages.HandleFunc("GET "+CallbackPath, a.callback)
	pages.HandleFunc("POST /stores/{store}/{action}", a.act)
	mux.Handle("/", pageHeaders(http.NewCrossOriginProtection().Handler(pages)))
	return mux
}

func pageHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "same-origin") // the callback's address holds a code
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func secret(size int) string {
	raw := make([]byte, size)
	rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// StoreStatus is what the app shows about a connected store. It holds no credential.
type StoreStatus struct {
	ID             string
	Issuer         string
	StoreID        uuid.UUID
	InstallationID uuid.UUID
	Scopes         []string
	State          string
	Webhook        string // the subscription's ID, or why there is none
	Events         []EventRecord
}

// NoteOwners are the kinds of resource the granted scopes let the app keep its note on.
func (s StoreStatus) NoteOwners() (kinds []string) {
	for _, o := range noteOwners {
		if o.scope == "" || slices.Contains(s.Scopes, o.scope) {
			kinds = append(kinds, o.kind)
		}
	}
	return kinds
}

// Stores lists every connected store, for tests and the operator.
func (a *App) Stores() []StoreStatus {
	a.mu.Lock()
	list := make([]*store, 0, len(a.stores))
	for _, s := range a.stores {
		list = append(list, s)
	}
	a.mu.Unlock()
	out := make([]StoreStatus, 0, len(list))
	for _, s := range list {
		out = append(out, a.status(s))
	}
	slices.SortFunc(out, func(x, y StoreStatus) int { return strings.Compare(x.Issuer+x.ID, y.Issuer+y.ID) })
	return out
}

func (a *App) status(s *store) StoreStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := StoreStatus{ID: s.id, Issuer: s.key.Issuer, StoreID: s.key.StoreID, InstallationID: s.installation, Scopes: slices.Clone(s.scopes), State: s.state, Webhook: s.webhook}
	a.mu.Lock()
	defer a.mu.Unlock()
	out.Events = slices.Clone(s.events)
	return out
}
