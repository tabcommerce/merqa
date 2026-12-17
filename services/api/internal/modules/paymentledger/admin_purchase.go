package paymentledger

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
)

const PurchaseCapabilityPath = "/internal/admin/purchase-capability"
const purchaseCapabilityAudience = "merqa-payments:admin:purchase-capability:v1/"

type purchaseCapability struct {
	Missing []string `json:"missing"`
}

func (c *AdminClient) PurchaseCapability(ctx context.Context) ([]string, error) {
	if c == nil {
		return nil, errAdminUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.endpoint, AdminRefundPath)+PurchaseCapabilityPath, nil)
	if err != nil {
		return nil, errAdminUnavailable
	}
	issued := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("X-Issued", issued)
	req.Header.Set("Authorization", "Signature "+base64.RawURLEncoding.EncodeToString(ed25519.Sign(c.key, []byte(purchaseCapabilityAudience+issued))))
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errAdminUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	var result purchaseCapability
	d := json.NewDecoder(io.LimitReader(resp.Body, 1024))
	d.DisallowUnknownFields()
	if resp.StatusCode != http.StatusConflict || d.Decode(&result) != nil || d.Decode(&struct{}{}) != io.EOF || len(result.Missing) == 0 {
		return nil, errAdminUnavailable
	}
	for _, resource := range result.Missing {
		switch resource {
		case "stripe_test", "jobs_verify_key", "customers", "payment_intents", "setup_intents", "payment_methods":
		default:
			return nil, errAdminUnavailable
		}
	}
	return result.Missing, nil
}

func PurchaseCapabilityHandler(db *pgxpool.Pool, store uuid.UUID, key ed25519.PublicKey, jobs bool, resolve CheckoutResolver) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		raw := r.Header.Get("X-Issued")
		issued, err := strconv.ParseInt(raw, 10, 64)
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Signature ")
		sig, e := base64.RawURLEncoding.Strict().DecodeString(token)
		now := time.Now().Unix()
		if err != nil || e != nil || !ok || issued > now+5 || issued <= now-60 || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, []byte(purchaseCapabilityAudience+raw), sig) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		grant, err := ledgerdb.New(db).PurchaseGrant(r.Context())
		var result purchaseCapability
		if errors.Is(err, pgx.ErrNoRows) {
			result.Missing = []string{"stripe_test"}
		} else if err == nil {
			stripe, e := resolveStripe(r.Context(), resolve, store.String(), grant.Source, grant.Merchant, grant.Generation)
			if e != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			result.Missing, err = stripe.MissingRecurringReads(r.Context())
			if err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if !jobs {
			result.Missing = append(result.Missing, "jobs_verify_key")
		}
		if len(result.Missing) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(result)
	})
}
