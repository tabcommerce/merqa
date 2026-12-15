package externalappstub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	StateConnected   = "connected"
	StateReauthorize = "reauthorization_required"
	StateUninstalled = "uninstalled"
)

var (
	ErrInvalidGrant = errors.New("invalid_grant")
	ErrReauthorize  = errors.New("the store no longer accepts this app's tokens; the owner has to authorize it again")
)

// store is one installation, keyed by the issuer and the store's identity together.
type store struct {
	id  string
	key storeKey

	// mu makes token use single-file. Two refreshes at once would present the same refresh token twice,
	// and the store would revoke both.
	mu           sync.Mutex
	discovery    Discovery
	installation uuid.UUID
	scopes       []string
	access       string
	refresh      string
	expires      time.Time
	notBefore    time.Time
	state        string
	webhook      string

	events []EventRecord // guarded by App.mu
}

type grant struct {
	AccessToken    string    `json:"access_token"`
	TokenType      string    `json:"token_type"`
	ExpiresIn      int       `json:"expires_in"`
	RefreshToken   string    `json:"refresh_token"`
	Scope          string    `json:"scope"`
	StoreID        uuid.UUID `json:"store_id"`
	InstallationID uuid.UUID `json:"installation_id"`
	APIBase        string    `json:"api_base"`
}

// errNoAnswer says the request may or may not have taken effect.
type errNoAnswer struct{ error }

func (e errNoAnswer) Unwrap() error { return e.error }

// BusyError is a 429: nothing may be sent to the store before the time it names.
type BusyError struct{ Until time.Time }

func (e BusyError) Error() string {
	return "the store asked the app to wait until " + e.Until.UTC().Format(time.RFC3339)
}

func (a *App) busy(res *http.Response) BusyError {
	seconds, err := strconv.Atoi(res.Header.Get("Retry-After"))
	if err != nil || seconds < 1 {
		seconds = 60
	}
	return BusyError{a.cfg.Now().Add(time.Duration(seconds) * time.Second)}
}

// token posts one grant. Errors never carry the form: it holds the code or the refresh token.
func (a *App) token(ctx context.Context, d Discovery, form url.Values) (grant, error) {
	var g grant
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return g, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := a.client(d.Issuer).Do(req)
	if err != nil {
		return g, errNoAnswer{err}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return g, errNoAnswer{err}
	}
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		return g, a.busy(res)
	case res.StatusCode != http.StatusOK:
		var refusal struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &refusal) == nil && refusal.Error == "invalid_grant" {
			return g, ErrInvalidGrant
		}
		return g, fmt.Errorf("token endpoint answered %d", res.StatusCode)
	}
	if json.Unmarshal(raw, &g) != nil || !strings.EqualFold(g.TokenType, "Bearer") || g.AccessToken == "" || g.RefreshToken == "" ||
		g.ExpiresIn < 1 || g.StoreID == uuid.Nil || g.InstallationID == uuid.Nil || g.APIBase != d.Merqa.APIBase {
		return grant{}, errors.New("the token response is not complete")
	}
	return g, nil
}

// keep stores a new grant. The same store authorized again keeps its record and gets the new tokens.
func (a *App) keep(d Discovery, g grant) *store {
	key := storeKey{d.Issuer, g.StoreID}
	a.mu.Lock()
	s := a.stores[key]
	if s == nil {
		s = &store{id: secret(12), key: key}
		a.stores[key] = s
	}
	a.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discovery = d
	if s.installation != g.InstallationID {
		s.webhook = "" // a new installation starts without the old one's subscriptions
	}
	s.hold(g, a.cfg.Now())
	return s
}

func (s *store) hold(g grant, now time.Time) {
	s.installation, s.scopes = g.InstallationID, strings.Fields(g.Scope)
	s.access, s.refresh, s.expires = g.AccessToken, g.RefreshToken, now.Add(time.Duration(g.ExpiresIn)*time.Second)
	s.state = StateConnected
}

func (s *store) drop(state string) {
	s.access, s.refresh, s.state = "", "", state
}

// snippet: refresh
// rotate trades the refresh token for a new pair. Both tokens change. If the answer is lost, the same
// token may be sent once more within a minute; any other second use revokes the whole installation's
// credentials.
func (a *App) rotate(ctx context.Context, s *store) error {
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {a.cfg.ClientID}, "refresh_token": {s.refresh}}
	g, err := a.token(ctx, s.discovery, form)
	var lost errNoAnswer
	if errors.As(err, &lost) && ctx.Err() == nil {
		g, err = a.token(ctx, s.discovery, form)
	}
	if errors.Is(err, ErrInvalidGrant) {
		s.drop(StateReauthorize)
		return ErrReauthorize
	}
	if err != nil {
		return err
	}
	if g.StoreID != s.key.StoreID || g.InstallationID != s.installation {
		return errors.New("the refreshed tokens belong to another installation")
	}
	s.hold(g, a.cfg.Now())
	return nil
}

// call makes one request to the public API. It refreshes only when a request needs it, waits out a 429,
// and stops for good on a 401: the owner has to authorize the app again.
func (a *App) call(ctx context.Context, s *store, method, path string, in, out any) (int, error) {
	if s.state != StateConnected {
		return 0, ErrReauthorize
	}
	now := a.cfg.Now()
	if now.Before(s.notBefore) {
		return 0, BusyError{s.notBefore}
	}
	if !now.Before(s.expires.Add(-time.Minute)) {
		if err := a.rotate(ctx, s); err != nil {
			s.holdOff(err)
			return 0, err
		}
	}
	status, err := a.send(ctx, s, method, path, in, out)
	if status == http.StatusUnauthorized {
		s.drop(StateReauthorize)
		return status, ErrReauthorize
	}
	s.holdOff(err)
	return status, err
}

// endsnippet

func (s *store) holdOff(err error) {
	var busy BusyError
	if errors.As(err, &busy) {
		s.notBefore = busy.Until
	}
}

func (a *App) send(ctx context.Context, s *store, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.discovery.Merqa.APIBase+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.access)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client(s.key.Issuer).Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return res.StatusCode, err
	}
	if res.StatusCode == http.StatusTooManyRequests {
		return res.StatusCode, a.busy(res)
	}
	if res.StatusCode/100 != 2 {
		return res.StatusCode, fmt.Errorf("%s %s answered %d", method, path, res.StatusCode)
	}
	if out == nil {
		return res.StatusCode, nil
	}
	return res.StatusCode, json.Unmarshal(raw, &struct {
		Data any `json:"data"`
	}{out})
}

// confirm checks whose tokens these are before anything is done with them, then subscribes to events.
func (a *App) confirm(ctx context.Context, s *store) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var id struct {
		StoreID        uuid.UUID `json:"store_id"`
		InstallationID uuid.UUID `json:"installation_id"`
		ClientID       string    `json:"client_id"`
	}
	if _, err := a.call(ctx, s, http.MethodGet, "/identity", nil, &id); err != nil {
		return err
	}
	if id.StoreID != s.key.StoreID || id.InstallationID != s.installation || id.ClientID != a.cfg.ClientID {
		s.drop(StateReauthorize)
		return errors.New("the store's identity does not match its tokens")
	}
	if err := a.subscribe(ctx, s); err != nil {
		// The app works without events; its page says what is missing.
		a.cfg.Logger.Warn("webhook subscription failed", "store", s.key.StoreID, "error", err)
		s.webhook = err.Error()
	}
	return nil
}

func (a *App) find(id string) *store {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.stores {
		if s.id == id {
			return s
		}
	}
	return nil
}

// Get reads one public API path for a store.
func (a *App) Get(ctx context.Context, id, path string, out any) (int, error) {
	s := a.find(id)
	if s == nil {
		return 0, errors.New("unknown store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return a.call(ctx, s, http.MethodGet, path, nil, out)
}

// Refresh rotates now. A real app never does this on a schedule: call does it when a request needs it.
func (a *App) Refresh(ctx context.Context, id string) error {
	s := a.find(id)
	if s == nil {
		return errors.New("unknown store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != StateConnected {
		return ErrReauthorize
	}
	return a.rotate(ctx, s)
}

// SimulateReuse plays a stolen refresh token: it rotates, uses the new pair, then presents the spent
// token again. The store answers by revoking every token of the installation. For demonstrations only.
func (a *App) SimulateReuse(ctx context.Context, id string) error {
	s := a.find(id)
	if s == nil {
		return errors.New("unknown store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != StateConnected {
		return ErrReauthorize
	}
	spent := s.refresh
	if err := a.rotate(ctx, s); err != nil {
		return err
	}
	if _, err := a.call(ctx, s, http.MethodGet, "/identity", nil, nil); err != nil {
		return err
	}
	_, err := a.token(ctx, s.discovery, url.Values{"grant_type": {"refresh_token"}, "client_id": {a.cfg.ClientID}, "refresh_token": {spent}})
	if !errors.Is(err, ErrInvalidGrant) {
		return fmt.Errorf("the store did not refuse a spent refresh token: %w", err)
	}
	if _, err = a.call(ctx, s, http.MethodGet, "/identity", nil, nil); !errors.Is(err, ErrReauthorize) {
		return fmt.Errorf("the newest access token outlived the reuse: %w", err)
	}
	return nil
}

// Revoke uninstalls the app from the store and forgets its tokens.
func (a *App) Revoke(ctx context.Context, id string) error {
	s := a.find(id)
	if s == nil {
		return errors.New("unknown store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refresh == "" {
		return ErrReauthorize
	}
	form := url.Values{"client_id": {a.cfg.ClientID}, "token": {s.refresh}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.discovery.RevocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := a.client(s.key.Issuer).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the revocation endpoint answered %d", res.StatusCode)
	}
	s.drop(StateUninstalled)
	return nil
}
