package payments

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"tabcommerce.io/platform/sealedbox"
)

type paypalCredential struct {
	ClientID string `json:"client_id"`
	Secret   string `json:"client_secret"`
}

var paypalKey = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,512}$`)

func (c paypalCredential) valid() bool {
	return paypalKey.MatchString(c.ClientID) && paypalKey.MatchString(c.Secret)
}

type PayPalDirect struct {
	merchant       Merchant
	credential     paypalCredential
	endpoint, host string
	transport      http.RoundTripper
}

func (p *PayPalDirect) cacheKey() string {
	return digest([]string{p.endpoint, p.credential.ClientID, p.credential.Secret})
}

type tokenFlight struct {
	done    chan struct{}
	value   string
	expires time.Time
	err     error
}

var paypalTokens = struct {
	sync.Mutex
	entries map[string]*tokenFlight
}{entries: make(map[string]*tokenFlight)}

func (p *PayPalDirect) token(ctx context.Context, rejected string) (string, error) {
	key := p.cacheKey()
	now := time.Now()
	paypalTokens.Lock()
	entry := paypalTokens.entries[key]
	if entry != nil && (entry.done != nil || (entry.expires.After(now) && (rejected == "" || entry.value != rejected))) {
		done := entry.done
		paypalTokens.Unlock()
		if done != nil {
			select {
			case <-ctx.Done():
				return "", ErrUnknown
			case <-done:
			}
		}
		return entry.value, entry.err
	}
	for k, v := range paypalTokens.entries {
		if v.done == nil && !v.expires.After(now) {
			delete(paypalTokens.entries, k)
		}
	}
	entry = &tokenFlight{done: make(chan struct{})}
	paypalTokens.entries[key] = entry
	paypalTokens.Unlock()
	var response paypalTokenResponse
	header := http.Header{"Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte(p.credential.ClientID+":"+p.credential.Secret))}, "Content-Type": {"application/x-www-form-urlencoded"}}
	err := exchange(ctx, p.transport, "POST", p.endpoint+"/v1/oauth2/token", header, strings.NewReader("grant_type=client_credentials"), &response)
	if err == nil && (response.Token == "" || response.Expires <= 0 || response.Expires > 86400*30 || !strings.EqualFold(response.Type, "Bearer")) {
		err = ErrUnknown
	}
	paypalTokens.Lock()
	entry.err = err
	entry.expires = now.Add(5 * time.Second)
	if err == nil {
		entry.value = response.Token
		entry.expires = now.Add(time.Duration(response.Expires)*time.Second - 5*time.Minute)
	}
	close(entry.done)
	entry.done = nil
	paypalTokens.Unlock()
	return entry.value, err
}

type paypalTokenResponse struct {
	Token   string `json:"access_token"`
	Expires int64  `json:"expires_in"`
	Type    string `json:"token_type"`
}

func (*paypalTokenResponse) rejected(status int, _ http.Header, body []byte) error {
	var e struct{ Error string }
	if status == 400 && json.Unmarshal(body, &e) == nil && e.Error == "invalid_client" {
		return ErrUnauthorized
	}
	return nil
}

func NewPayPalDirect(ctx context.Context, m Merchant, credential string, transport http.RoundTripper) (*PayPalDirect, error) {
	p := &PayPalDirect{merchant: m, transport: transport, endpoint: "https://api-m.sandbox.paypal.com"}
	if !m.valid() || m.Provider != "paypal" || json.Unmarshal([]byte(credential), &p.credential) != nil || !p.credential.valid() {
		return nil, ErrInvalid
	}
	if m.Mode == "live" {
		p.endpoint = "https://api-m.paypal.com"
	}
	_, err := p.token(ctx, "")
	if err != nil {
		return nil, err
	}
	return p, nil
}
func (p *PayPalDirect) request(ctx context.Context, method, path, key string, body any, out any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return ErrInvalid
		}
	}
	rejected := ""
	for i := 0; i < 2; i++ {
		token, err := p.token(ctx, rejected)
		if err != nil {
			return err
		}
		h := http.Header{"Authorization": {"Bearer " + token}, "Content-Type": {"application/json"}}
		if key != "" {
			h.Set("PayPal-Request-Id", key)
		}
		err = exchange(ctx, p.transport, method, p.endpoint+path, h, strings.NewReader(string(payload)), out)
		if err != errExpiredCredential {
			return err
		}
		rejected = token
		paypalTokens.Lock()
		key := p.cacheKey()
		if current := paypalTokens.entries[key]; current != nil && current.done == nil && current.value == token {
			delete(paypalTokens.entries, key)
		}
		paypalTokens.Unlock()
	}
	return ErrUnauthorized
}

type PayPalEnrollment struct {
	Key       *sealedbox.PrivateKey
	Transport http.RoundTripper
}

func (p PayPalEnrollment) Start(_ context.Context, m Merchant, _ string, _ bool) (string, error) {
	if !m.valid() || m.Provider != "paypal" || p.Key == nil {
		return "", ErrInvalid
	}
	return "", nil
}
func (p PayPalEnrollment) Verify(ctx context.Context, m Merchant, host, state, proof string) (Grant, time.Duration, error) {
	if _, err := p.Start(ctx, m, state, false); err != nil {
		return Grant{}, 0, err
	}
	if state == "" || len(proof) > 4096 || !validPayPalHost(host) {
		return Grant{}, 0, ErrInvalid
	}
	box, err := base64.StdEncoding.Strict().DecodeString(proof)
	if err != nil {
		return Grant{}, 0, ErrInvalid
	}
	plain, err := p.Key.Open(box)
	var envelope struct {
		State string
		paypalCredential
	}
	if err != nil || json.Unmarshal(plain, &envelope) != nil || envelope.State != state {
		return Grant{}, 0, ErrUnauthorized
	}
	credential, _ := json.Marshal(envelope.paypalCredential)
	if _, err := NewPayPalDirect(ctx, m, string(credential), p.Transport); err != nil {
		return Grant{}, 0, err
	}
	return Grant{Merchant: m, Credential: string(credential), VerifiedHost: host}, 0, nil
}
func validPayPalHost(host string) bool {
	u, err := url.Parse("https://" + host)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Host == host && !strings.ContainsAny(host, "/?#@")
}
func (p *PayPalDirect) WithStorefront(host string) (*PayPalDirect, error) {
	if !validPayPalHost(host) {
		return nil, ErrInvalid
	}
	client := *p
	client.host = host
	return &client, nil
}
