package imports

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// The app and the shop must belong to the same Shopify organization.
// Keep the credentials and short-lived token together under the session seal.
// Bind them to the exact shop so a different address cannot receive a secret.
type shopCredentials struct {
	Base, ClientID, ClientSecret string
	AccessToken                  string
	ExpiresAt                    time.Time
}

func validCredential(v string) bool {
	return len(v) > 0 && len(v) <= 4096 && !strings.ContainsAny(v, " \t\r\n")
}

func readOnlyScopes(scopes []string) bool {
	have := map[string]bool{}
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if strings.HasPrefix(scope, "write_") {
			return false
		}
		have[scope] = true
	}
	for _, scope := range []string{"read_products", "read_inventory", "read_orders", "read_customers", "read_content", "read_online_store_navigation"} {
		if !have[scope] {
			return false
		}
	}
	return true
}

// Shopify grants all installed scopes. Do not send the secret in a URL, follow
// a redirect, or surface the upstream response body in a job or error.
func (s *Service) grantShopify(ctx context.Context, row *sqlc.MigratorRun, c shopCredentials) (sourceReader, error) {
	if !validShopURL(c.Base) || !validCredential(c.ClientID) || !validCredential(c.ClientSecret) {
		return sourceReader{}, sourceFailure(SourcePairingRejected)
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.ClientID}, "client_secret": {c.ClientSecret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/admin/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return sourceReader{}, sourceFailure(SourceURLInvalid)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := *s.deps.SourceHTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	now := s.now()
	res, err := client.Do(req)
	if err != nil {
		return sourceReader{}, sourceFailure(transportClass(err))
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests {
			return sourceReader{}, sourceFailure(SourcePairingRejected)
		}
		return sourceReader{}, sourceFailure(statusClass(res.StatusCode, nil))
	}
	var grant struct {
		Token     string `json:"access_token"`
		ExpiresIn int64  `json:"expires_in"`
		Scope     string `json:"scope"`
	}
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return sourceReader{}, sourceFailure(transportClass(err))
	}
	if len(raw) > limit || json.Unmarshal(raw, &grant) != nil || !validCredential(grant.Token) || grant.ExpiresIn <= 60 || grant.ExpiresIn > 86400 || !readOnlyScopes(strings.Split(grant.Scope, ",")) {
		return sourceReader{}, sourceFailure(SourcePairingRejected)
	}
	c.AccessToken = grant.Token
	c.ExpiresAt = now.Add(time.Duration(grant.ExpiresIn) * time.Second)
	plaintext, err := json.Marshal(c)
	if err != nil {
		return sourceReader{}, err
	}
	sealed, err := s.deps.Sealing.Public().Seal(plaintext)
	if err != nil {
		return sourceReader{}, err
	}
	row.SealedKey = sealed
	return sourceReader{base: c.Base, http: s.deps.SourceHTTP, shopToken: c.AccessToken}, nil
}

func (s *Service) shopReader(ctx context.Context, row *sqlc.MigratorRun, base string, plaintext []byte) (sourceReader, error) {
	var c shopCredentials
	if !validShopURL(base) || json.Unmarshal(plaintext, &c) != nil || c.Base != base || !validCredential(c.AccessToken) {
		return sourceReader{}, sourceFailure(SourcePairingRejected)
	}
	if !s.now().Add(time.Minute).Before(c.ExpiresAt) {
		// The caller persists a replacement with the same CAS as the page cursor.
		return s.grantShopify(ctx, row, c)
	}
	return sourceReader{http: s.deps.SourceHTTP, base: base, shopToken: c.AccessToken}, nil
}
