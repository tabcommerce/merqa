package paymentledger

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
)

const AdminResolutionPath = "/internal/admin/checkout-resolution"
const resolutionAudience = "merqa-payments:admin:checkout-resolution"

type signedResolution struct {
	Audience string
	Issued   int64
	Command  ResolutionRequest
}

func (c *AdminClient) Resolution(ctx context.Context, r ResolutionRequest) (ResolutionResult, error) {
	var out ResolutionResult
	if c == nil {
		return out, errAdminUnavailable
	}
	body, err := json.Marshal(signedResolution{resolutionAudience, time.Now().Unix(), r})
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.endpoint, AdminRefundPath)+AdminResolutionPath, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Signature "+base64.RawURLEncoding.EncodeToString(ed25519.Sign(c.key, body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return out, errAdminUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return out, ErrCheckoutConflict
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&out) != nil || out.Command != r.Command || out.State == "" {
		return ResolutionResult{}, errAdminUnavailable
	}
	return out, nil
}
func ClaimSignedResolution(ctx context.Context, db *pgxpool.Pool, key ed25519.PublicKey, sig, body []byte) (ResolutionResult, error) {
	var m signedResolution
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, body, sig) || json.Unmarshal(body, &m) != nil || m.Audience != resolutionAudience {
		return ResolutionResult{}, ErrAdminDenied
	}
	now, err := ledgerdb.New(db).PaymentClock(ctx)
	if err != nil {
		return ResolutionResult{}, err
	}
	if m.Issued > now+signerClockLead || m.Issued <= now-60 {
		return ResolutionResult{}, ErrAdminDenied
	}
	return ClaimResolution(ctx, db, m.Command)
}
