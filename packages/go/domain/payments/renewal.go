package payments

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

const renewalAudience = "merqa-payments:jobs:renewal:v1"
const ReplaceCardAudience = "merqa-payments:storefront:replace-card:v1"
const ReplaceCardPath = "/internal/storefront/replace-card"

type RenewalQuote struct {
	Unit, Shipping, Tax, Total int64
	Currency                   string
}

type renewalPayload struct {
	Audience                      string
	Intent                        CheckoutIntent
	Contract                      uuid.UUID
	Cycle                         int32
	Version, Authorization, Order int64
	Quote                         RenewalQuote
	DueMicroseconds               int64
}

// The signed bytes must survive jsonb storage without key reordering.
type renewalEnvelope struct{ Body, Signature []byte }

func renewalFor(a CheckoutIntent, contract uuid.UUID, cycle int32, version, auth, order int64, quote json.RawMessage, due time.Time) (renewalPayload, error) {
	var q RenewalQuote
	if due.IsZero() || a.Store == uuid.Nil || a.Checkout == "" || a.Change == uuid.Nil || a.Prepare == uuid.Nil || a.Attempt != 1 || a.Revision < 1 || a.Consent != nil || a.Provider != "stripe" || a.Mode != "test" ||
		contract == uuid.Nil || cycle < 2 || version < 1 || auth < 1 || order < 1 || json.Unmarshal(quote, &q) != nil || q.Unit <= 0 || q.Total <= 0 || q.Shipping < 0 || q.Tax < 0 || q.Currency == "" {
		return renewalPayload{}, ErrConflict
	}
	return renewalPayload{renewalAudience, a, contract, cycle, version, auth, order, q, due.UnixMicro()}, nil
}

func SignRenewal(key ed25519.PrivateKey, a CheckoutIntent, contract uuid.UUID, cycle int32, version, auth, order int64, quote json.RawMessage, due time.Time) (json.RawMessage, error) {
	p, err := renewalFor(a, contract, cycle, version, auth, order, quote, due)
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, ErrConflict
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, ErrConflict
	}
	return json.Marshal(renewalEnvelope{body, ed25519.Sign(key, body)})
}

// VerifyRenewal checks the worker signature and independently loaded cycle
// facts. Checkout admission also checks PG expiry, stock and current consent.
func VerifyRenewal(key ed25519.PublicKey, raw []byte, contract uuid.UUID, cycle int32, version, auth, order int64, quote json.RawMessage, due time.Time) (CheckoutIntent, error) {
	var envelope renewalEnvelope
	var p renewalPayload
	if len(key) != ed25519.PublicKeySize || len(raw) > 1<<20 || json.Unmarshal(raw, &envelope) != nil || !ed25519.Verify(key, envelope.Body, envelope.Signature) || json.Unmarshal(envelope.Body, &p) != nil {
		return CheckoutIntent{}, ErrConflict
	}
	want, err := renewalFor(p.Intent, contract, cycle, version, auth, order, quote, due)
	if err != nil || p.Audience != renewalAudience || p.Contract != contract || p.Cycle != cycle || p.Version != version || p.Authorization != auth || p.Order != order || p.Quote != want.Quote || p.DueMicroseconds != want.DueMicroseconds {
		return CheckoutIntent{}, ErrConflict
	}
	return p.Intent, nil
}

type ReplaceCardRequest struct {
	Audience            string
	Contract            uuid.UUID
	CustomerID, Version int64
	Method              string
	Issued              int64
	Admission           CheckoutAdmission
}

func (c *CheckoutClient) ReplaceCard(ctx context.Context, contract uuid.UUID, customerID, version int64, method string) error {
	admission, ok := ctx.Value(checkoutAdmissionKey{}).(CheckoutAdmission)
	if c == nil || !ok || contract == uuid.Nil || customerID < 1 || version < 1 || !strings.HasPrefix(method, "pm_") || len(method) > 200 {
		return ErrConflict
	}
	admission.Request = uuid.New()
	body, err := json.Marshal(ReplaceCardRequest{ReplaceCardAudience, contract, customerID, version, method, time.Now().Unix(), admission})
	if err != nil {
		return ErrConflict
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.endpoint, CheckoutPath)+ReplaceCardPath, bytes.NewReader(body))
	if err != nil {
		return ErrConflict
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Signature "+base64.RawURLEncoding.EncodeToString(ed25519.Sign(c.signer, body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return ErrConflict
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return ErrConflict
	}
	return nil
}

// PurchaseRetry is the shopper's explicit approval of a new card and the
// unchanged amount on an existing, definitively declined order.
type PurchaseRetry struct {
	Contract            uuid.UUID
	CustomerID, Version int64
	Cycle               int32
	Quote               RenewalQuote
}

const PurchaseRetryAudience = "merqa-payments:storefront:retry-purchase:v1"

func (in CheckoutSubmission) ValidAudience() bool {
	r := in.Retry
	if r == nil {
		return in.Audience == CheckoutAudience
	}
	a := in.Intent
	return !in.Continue && in.Audience == PurchaseRetryAudience && a.Store != uuid.Nil && a.Checkout != "" && a.Revision == 1 && a.Attempt == 2 && a.Provider == "stripe" && a.Mode == "test" && a.Consent == nil &&
		r.Contract != uuid.Nil && r.CustomerID > 0 && r.Version > 0 && r.Cycle > 0 && r.Quote.Unit > 0 && r.Quote.Total > 0 && r.Quote.Tax >= 0 && r.Quote.Shipping >= 0 && r.Quote.Currency != ""
}

func (c *CheckoutClient) RetryPurchase(ctx context.Context, a CheckoutIntent, method string, retry PurchaseRetry) (CheckoutResult, error) {
	if c == nil || !strings.HasPrefix(method, "pm_") || len(method) > 200 {
		return CheckoutResult{}, ErrConflict
	}
	return c.send(ctx, a, method, false, &retry)
}
