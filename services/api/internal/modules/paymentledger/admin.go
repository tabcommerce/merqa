package paymentledger

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
)

const AdminRefundPath = "/internal/admin/refund"
const refundAudience = "merqa-payments:admin:refund"

// signerClockLead is how many seconds the Admin host's clock may run ahead of
// PostgreSQL's, which decides freshness of every signed command.
const signerClockLead = 5

type adminIntent struct {
	Audience string
	Issued   int64
	Command  RefundRequest
}

var ErrAdminDenied = errors.New("payment admin authorization rejected")
var errAdminUnavailable = errors.New("payment admin command unavailable")

// AdminClient only signs new merchant refund intents. It has no provider or
// payments database credentials and cannot attest to a financial outcome.
type AdminClient struct {
	endpoint string
	key      ed25519.PrivateKey
	http     *http.Client
}

func NewAdminClient(address, seed string) (*AdminClient, error) {
	if seed == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, errors.New("invalid ADMIN_PAYMENTS_SIGNING_SEED")
	}
	if address == "" {
		address = "127.0.0.1:8094"
	}
	a, err := netip.ParseAddrPort(address)
	if err != nil || !a.Addr().IsLoopback() || a.Port() == 0 {
		return nil, errors.New("invalid ADMIN_PAYMENTS_ADDRESS")
	}
	return &AdminClient{endpoint: "http://" + a.String() + AdminRefundPath, key: ed25519.NewKeyFromSeed(raw), http: &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *AdminClient) Refund(ctx context.Context, r RefundRequest) (RefundBalance, error) {
	if c == nil {
		return RefundBalance{}, errAdminUnavailable
	}
	body, err := json.Marshal(adminIntent{refundAudience, time.Now().Unix(), r})
	if err != nil {
		return RefundBalance{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return RefundBalance{}, errAdminUnavailable
	}
	req.Header.Set("Authorization", "Signature "+base64.RawURLEncoding.EncodeToString(ed25519.Sign(c.key, body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return RefundBalance{}, errAdminUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return RefundBalance{}, ErrRefundConflict
	}
	if resp.StatusCode != http.StatusOK {
		return RefundBalance{}, errAdminUnavailable
	}
	var balance RefundBalance
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&balance); err != nil || balance.Amount <= 0 || balance.State == "" {
		return RefundBalance{}, errAdminUnavailable
	}
	return balance, nil
}

// ClaimSignedRefund authenticates the exact envelope before using any caller
// identity. Stable command identity in ClaimRefund makes replay idempotent.
func ClaimSignedRefund(ctx context.Context, db *pgxpool.Pool, public ed25519.PublicKey, sig, body []byte) (RefundBalance, error) {
	var intent adminIntent
	if len(public) != ed25519.PublicKeySize || !ed25519.Verify(public, body, sig) || json.Unmarshal(body, &intent) != nil || intent.Audience != refundAudience {
		return RefundBalance{}, ErrAdminDenied
	}
	now, err := ledgerdb.New(db).PaymentClock(ctx)
	if err != nil {
		return RefundBalance{}, err
	}
	if intent.Issued > now+signerClockLead || intent.Issued <= now-60 {
		return RefundBalance{}, ErrAdminDenied
	}
	return ClaimRefund(ctx, db, intent.Command)
}
