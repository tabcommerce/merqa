package payments

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"time"
)

// Dedicated process-to-process request. Only the authenticated Storefront may
// issue an intent. PaymentMethod is ephemeral and is never part of export or PG.
const CheckoutPath = "/internal/storefront/checkout"
const CheckoutAudience = "merqa-payments:storefront:checkout:v1"

type CheckoutSubmission struct {
	Audience      string
	Issued        int64
	Intent        CheckoutIntent
	PaymentMethod string
	Continue      bool
	Admission     CheckoutAdmission
	Retry         *PurchaseRetry `json:",omitempty"`
}
type CheckoutResult struct {
	Axes   Axes
	Order  int64
	Action *BuyerAction `json:",omitempty"`
}
type BuyerAction struct {
	Type     string
	Provider string
	Data     map[string]string
}

type CheckoutClient struct {
	http     *http.Client
	endpoint string
	signer   ed25519.PrivateKey
}

func NewCheckoutClient(address string, signer ed25519.PrivateKey) (*CheckoutClient, error) {
	a, err := netip.ParseAddrPort(address)
	if err != nil || !a.Addr().IsLoopback() || a.Port() == 0 || len(signer) != ed25519.PrivateKeySize {
		return nil, ErrConflict
	}
	return &CheckoutClient{http: &http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, endpoint: "http://" + a.String() + CheckoutPath, signer: signer}, nil
}

// WithShopper binds the shopper of one Storefront request to the calls made
// with ctx. The key of the shopper's pseudonym is derived from this
// Storefront's signing key: stable for the installation, never sent.
func (c *CheckoutClient) WithShopper(ctx context.Context, store uuid.UUID, address, verdict string) (context.Context, error) {
	key := sha256.Sum256(append([]byte("checkout-admission-key/v1\x00"), c.signer.Seed()...))
	return WithCheckoutShopper(ctx, key[:], store, address, verdict)
}

func (c *CheckoutClient) Submit(ctx context.Context, a CheckoutIntent, method string) (CheckoutResult, error) {
	return c.send(ctx, a, method, false, nil)
}
func (c *CheckoutClient) Continue(ctx context.Context, a CheckoutIntent) (CheckoutResult, error) {
	return c.send(ctx, a, "", true, nil)
}
func (c *CheckoutClient) send(ctx context.Context, a CheckoutIntent, method string, resume bool, retry *PurchaseRetry) (CheckoutResult, error) {
	var result CheckoutResult
	admission, ok := ctx.Value(checkoutAdmissionKey{}).(CheckoutAdmission)
	if !ok {
		return result, ErrConflict
	}
	admission.Request = uuid.New()
	in := CheckoutSubmission{CheckoutAudience, time.Now().Unix(), a, method, resume, admission, retry}
	if retry != nil {
		in.Audience = PurchaseRetryAudience
	}
	if !in.ValidAudience() {
		return result, ErrConflict
	}
	body, err := json.Marshal(in)
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	req.Header.Set("Authorization", "Signature "+base64.RawURLEncoding.EncodeToString(ed25519.Sign(c.signer, body)))
	req.Header.Set("Content-Type", "application/json")
	req.GetBody = nil
	resp, err := c.http.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnprocessableEntity {
		return result, ErrCheckoutPolicyChanged
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		n, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		if err != nil || n < 1 || n > 3600 {
			return result, ErrPaymentRate
		}
		return result, &PaymentCooldown{Seconds: n}
	}
	if resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-Merqa-Payment-Admission") == "challenge" {
		return result, ErrPaymentChallenge
	}
	if resp.StatusCode != http.StatusOK {
		return result, errors.New("checkout confirmation unavailable")
	}
	d := json.NewDecoder(io.LimitReader(resp.Body, 4096))
	if d.Decode(&result) != nil || d.Decode(&struct{}{}) != io.EOF {
		return CheckoutResult{}, ErrConflict
	}
	return result, nil
}
