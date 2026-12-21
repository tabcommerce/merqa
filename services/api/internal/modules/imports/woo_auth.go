package imports

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type wooKeys struct{ Base, Key, Secret string }
type wooGrant struct {
	Base, State string
	Owner       uuid.UUID
	Until       time.Time
}

func (s *Service) ConnectSource(ctx context.Context, actor audit.Actor, id uuid.UUID, revision int64, rawURL string) (Session, error) {
	row, session, err := s.usable(ctx, actor.StoreID, id, revision)
	if err != nil {
		return Session{}, err
	}
	if session.SourceKind == SourceShopify || session.Job != nil && (session.Job.State == JobRunning || session.Job.State == "queued") {
		return Session{}, ErrJobState
	}
	base, err := sourceBase(rawURL, s.deps.PrivateSources)
	if err != nil {
		return Session{}, err
	}
	origin := strings.TrimSuffix(s.deps.AdminOrigin, "/")
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return Session{}, sourceFailure(SourceURLInvalid)
	}
	grant := wooGrant{Base: base, State: rand.Text(), Owner: actor.UserID, Until: s.now().Add(15 * time.Minute)}
	raw, _ := json.Marshal(grant)
	row.SealedKey, err = s.deps.Sealing.Public().Seal(raw)
	if err != nil {
		return Session{}, err
	}
	row.SourcePlugin = SourceWooMigrator
	session.State, session.SourceURL, session.SourceID, session.Job = SessionPairing, "", uuid.New(), nil
	out, err := s.saveSession(ctx, actor, row, session, "import_session.authorization_started")
	if err != nil {
		return Session{}, err
	}
	q := url.Values{"app_name": {"Merqa"}, "scope": {"read"}, "user_id": {grant.State}, "return_url": {origin + "/settings/migration"}, "callback_url": {origin + "/api/v1/imports/woo/callback"}}
	out.AuthorizationURL = base + "/wc-auth/v1/authorize?" + q.Encode()
	return out, nil
}

// CompleteWoo accepts a Woo server callback, never the browser's success flag.
// The sealed grant is the only source of the destination for the proof request.
func (s *Service) CompleteWoo(ctx context.Context, state, scope, key, secret string) error {
	denied := sourceFailure(SourcePairingRejected)
	if scope != "read" || state == "" || !strings.HasPrefix(key, "ck_") || !strings.HasPrefix(secret, "cs_") || !validCredential(key) || !validCredential(secret) || strings.Contains(key, ":") {
		return denied
	}
	row, err := sqlc.New(s.db).GetImportSession(ctx)
	if err != nil || row.State != SessionPairing || row.SourcePlugin != SourceWooMigrator {
		return denied
	}
	raw, err := s.deps.Sealing.Open(row.SealedKey)
	var grant wooGrant
	if err != nil || json.Unmarshal(raw, &grant) != nil || subtle.ConstantTimeCompare([]byte(state), []byte(grant.State)) != 1 || !s.now().Before(grant.Until) {
		return denied
	}
	base, err := sourceBase(grant.Base, s.deps.PrivateSources)
	if err != nil {
		return denied
	}
	keys := wooKeys{Base: base, Key: key, Secret: secret}
	reader := sourceReader{base: base, http: s.deps.SourceHTTP, woo: keys}
	if _, _, err = reader.wooList(ctx, "wc/v3/orders", url.Values{"_fields": {"id"}}, 1, 1); err != nil {
		return err
	}
	if !s.now().Before(grant.Until) {
		return denied
	}
	raw, _ = json.Marshal(keys)
	row.SealedKey, err = s.deps.Sealing.Public().Seal(raw)
	if err != nil {
		return err
	}
	session, err := exposeSession(row)
	if err != nil {
		return err
	}
	session.State, session.SourceURL = SessionConnected, base
	_, err = s.saveSession(ctx, audit.Actor{UserID: grant.Owner}, row, session, "import_session.source_connected")
	return err
}

// Catalog prices carry no currency. Check the source immediately before
// queuing a write, even if the store changed after preview.
func (s *Service) verifyWooCurrency(ctx context.Context, m sourceReader) error {
	raw, _, err := m.getWoo(ctx, m.base+"/wp-json/wc/v3/settings/general/woocommerce_currency?_fields=id,value", true, 1<<16)
	if err != nil {
		return err
	}
	var setting struct{ ID, Value string }
	if json.Unmarshal(raw, &setting) != nil || setting.ID != "woocommerce_currency" || setting.Value == "" {
		return sourceFailure(SourceInvalid)
	}
	facts, err := sqlc.New(s.db).NativeShopFacts(ctx)
	if err != nil {
		return err
	}
	if facts.Currency != setting.Value {
		return ErrCurrencyMismatch
	}
	return nil
}
