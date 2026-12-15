package externalappstub

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	pendingFor  = 10 * time.Minute
	sessionFor  = 12 * time.Hour
	maxPending  = 200
	maxSessions = 500
	cookieName  = "__Host-stub_session"
)

var (
	errBusy   = errors.New("too many connections in progress; try again in a minute")
	errStore  = errors.New("that address did not answer as a Merqa Admin; check it and try again")
	errIssuer = errors.New("enter the address of the store's Admin, for example https://admin.shop.example.com")
)

// session is one browser. It sees the stores whose authorization it completed itself, and no others.
type session struct {
	stores  map[string]bool
	expires time.Time
}

// pending is an authorization this app started and has not seen come back.
type pending struct {
	Session   string
	Discovery Discovery
	Verifier  string
	StoreHint string
	Expires   time.Time
}

// issuerOrigin accepts only an origin: nothing after the host. In development it also accepts http on
// this machine, which is where a store under development runs.
func (a *App) issuerOrigin(raw string) (string, error) {
	raw = strings.TrimSuffix(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Hostname() == "" || raw != u.Scheme+"://"+u.Host || raw != strings.ToLower(raw) {
		return "", errIssuer
	}
	if u.Scheme == "https" {
		return raw, nil
	}
	ip := net.ParseIP(u.Hostname())
	local := u.Hostname() == "localhost" || strings.HasSuffix(u.Hostname(), ".localhost") || ip != nil && ip.IsLoopback()
	if a.cfg.Development && u.Scheme == "http" && local {
		return raw, nil
	}
	return "", errIssuer
}

// Discovery is the part of the store's discovery document the app relies on.
type Discovery struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RevocationEndpoint    string   `json:"revocation_endpoint"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported"`
	IssuerInResponse      bool     `json:"authorization_response_iss_parameter_supported"`
	Merqa                 struct {
		APIBase string `json:"api_base"`
	} `json:"merqa"`
}

// snippet: discover
// discover reads the store's discovery document and refuses one that points anywhere but the store.
// Call it only after a person confirmed the address: anyone can make a link with any iss in it.
func (a *App) discover(ctx context.Context, issuer string) (Discovery, error) {
	var d Discovery
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/oauth-authorization-server", nil)
	if err != nil {
		return d, errIssuer
	}
	req.Header.Set("Accept", "application/json")
	res, err := a.client(issuer).Do(req) // public addresses only, pinned; no redirects, no proxy
	if err != nil {
		return d, fmt.Errorf("the store did not answer: %w", err)
	}
	defer res.Body.Close()
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32<<10+1))
	if err != nil || res.StatusCode != http.StatusOK || kind != "application/json" || len(raw) > 32<<10 || json.Unmarshal(raw, &d) != nil {
		return d, errors.New("that address is not a Merqa Admin")
	}
	if d.Issuer != issuer ||
		d.AuthorizationEndpoint != issuer+"/oauth/authorize" ||
		d.TokenEndpoint != issuer+"/api/oauth/token" ||
		d.RevocationEndpoint != issuer+"/api/oauth/revoke" ||
		d.Merqa.APIBase != issuer+"/api/public/v1" ||
		!slices.Contains(d.CodeChallengeMethods, "S256") || !d.IssuerInResponse {
		return d, errors.New("the store's discovery document does not match its address")
	}
	return d, nil
}

// endsnippet

// allowLookup bounds what anonymous visitors can make this server fetch.
func (a *App) allowLookup() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	a.lookups = slices.DeleteFunc(a.lookups, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	if len(a.lookups) >= 10 {
		return false
	}
	a.lookups = append(a.lookups, now)
	return true
}

// snippet: authorize
// authorizeURL starts an authorization: it remembers who started it, for which store and with which
// verifier, under a single-use state.
func (a *App) authorizeURL(session string, d Discovery, storeHint string, scopes []string) (string, error) {
	state, verifier := secret(32), secret(32)
	challenge := sha256.Sum256([]byte(verifier))
	if err := a.remember(state, pending{Session: session, Discovery: d, Verifier: verifier, StoreHint: storeHint}); err != nil {
		return "", err
	}
	return d.AuthorizationEndpoint + "?" + url.Values{
		"response_type":         {"code"},
		"client_id":             {a.cfg.ClientID},
		"redirect_uri":          {a.cfg.PublicURL + CallbackPath},
		"scope":                 {strings.Join(scopes, " ")},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}.Encode(), nil
}

// endsnippet

func (a *App) remember(state string, p pending) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	for k, v := range a.pending {
		if !now.Before(v.Expires) {
			delete(a.pending, k)
		}
	}
	if len(a.pending) >= maxPending {
		return errBusy
	}
	p.Expires = now.Add(pendingFor)
	a.pending[state] = p
	return nil
}

// take returns the authorization a state belongs to, once, and only to the browser that started it.
func (a *App) take(state, session string) (pending, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.pending[state]
	if !ok || session == "" || p.Session != session {
		return pending{}, false
	}
	delete(a.pending, state)
	return p, a.cfg.Now().Before(p.Expires)
}

// snippet: callback
// finish handles the browser's return from the store. The order matters: the state names the store the
// app sent this browser to, and iss must be that store before anything else in the address is believed.
func (a *App) finish(ctx context.Context, session string, q url.Values) (*store, error) {
	for _, name := range []string{"state", "iss", "code", "error"} {
		if len(q[name]) > 1 {
			return nil, errors.New("the store's answer is not valid")
		}
	}
	p, ok := a.take(q.Get("state"), session)
	if !ok {
		return nil, errors.New("this connection was not started here, or took too long; start again")
	}
	if q.Get("iss") != p.Discovery.Issuer {
		return nil, errors.New("the answer came from another store than the one you chose")
	}
	if reason := q.Get("error"); reason != "" {
		return nil, fmt.Errorf("the store did not connect the app: %s", reason)
	}
	// The code goes to the token endpoint found before the redirect, never to an address in the answer.
	// It is sent once: a second use of a code revokes what the first one issued.
	a.exchange.Lock()
	defer a.exchange.Unlock()
	g, err := a.token(ctx, p.Discovery, url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {a.cfg.ClientID},
		"redirect_uri":  {a.cfg.PublicURL + CallbackPath},
		"code":          {q.Get("code")},
		"code_verifier": {p.Verifier},
	})
	if err != nil {
		return nil, fmt.Errorf("the store did not issue tokens: %w", err)
	}
	if p.StoreHint != "" && g.StoreID.String() != p.StoreHint {
		return nil, errors.New("the store that answered is not the one in the link")
	}
	s := a.keep(p.Discovery, g)
	// Call /identity at once: it confirms the tokens arrived and whose they are.
	return s, a.confirm(ctx, s)
}

// endsnippet

func (a *App) session(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[c.Value]; s != nil && a.cfg.Now().Before(s.expires) {
		return c.Value
	}
	return ""
}

func (a *App) startSession(w http.ResponseWriter, r *http.Request) (string, error) {
	if id := a.session(r); id != "" {
		return id, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	for k, s := range a.sessions {
		if !now.Before(s.expires) {
			delete(a.sessions, k)
		}
	}
	if len(a.sessions) >= maxSessions {
		return "", errBusy
	}
	id := secret(32)
	a.sessions[id] = &session{stores: map[string]bool{}, expires: now.Add(sessionFor)}
	// Lax: the store's redirect back is a top-level navigation from another site.
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: id, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(sessionFor / time.Second)})
	return id, nil
}

func (a *App) admit(session, store string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[session]; s != nil {
		s.stores[store] = true
	}
}

// visible is the stores a browser may see.
func (a *App) visible(session string) []*store {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[session]
	if s == nil {
		return nil
	}
	var out []*store
	for _, st := range a.stores {
		if s.stores[st.id] {
			out = append(out, st)
		}
	}
	slices.SortFunc(out, func(x, y *store) int { return strings.Compare(x.key.Issuer+x.id, y.key.Issuer+y.id) })
	return out
}

type storeKey struct {
	Issuer  string
	StoreID uuid.UUID
}
