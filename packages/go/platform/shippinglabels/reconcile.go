package shippinglabels

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"tabcommerce.io/platform/sealedbox"
)

// A delayed job commits with the claim. Its delay exceeds the foreground carrier deadline.
const RecoveryDelay = 2 * time.Minute

type ReconcileArgs struct {
	LabelID int64 `json:"label_id"`
}

func (ReconcileArgs) Kind() string { return "shipping_label_reconcile" }

type Credential struct{ Provider, Mode, Key string }

func OpenCredential(ring *sealedbox.PrivateKey, provider string, box []byte) (Credential, error) {
	raw, err := ring.Open(box)
	if err != nil {
		return Credential{}, err
	}
	var c Credential
	if json.Unmarshal(raw, &c) != nil || c.Provider != provider || c.Key == "" {
		return Credential{}, errors.New("invalid shipping credential")
	}
	return c, nil
}

func Resolve(ctx context.Context, p Provider, key string, r *Receipt) error {
	switch r.State {
	case "requested":
		found, err := p.Recover(ctx, key, r)
		if err != nil {
			return err
		}
		if !found {
			r.State = "failed"
			r.Reason = "purchase_not_found"
		}
	case "void_requested":
		return p.FollowVoid(ctx, key, r)
	}
	return nil
}

func (c Credential) ID() string {
	sum := sha256.Sum256([]byte(c.Provider + "\x00" + c.Mode + "\x00" + c.Key))
	return hex.EncodeToString(sum[:])
}

var ErrDocumentExpired = errors.New("shipping label document expired")

// Stored omits temporary document links, carrier diagnostics and personal addresses.
// Recovery needs the request identity and carrier references; it never repeats the purchase.
func (r Receipt) Stored() ([]byte, error) {
	r.LabelURL = ""
	r.Messages = nil
	r.Sender = nil
	r.Recipient = nil
	r.Customs = nil
	r.Rates = nil
	return json.Marshal(r)
}
