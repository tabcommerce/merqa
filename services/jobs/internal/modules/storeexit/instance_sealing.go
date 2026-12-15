package storeexit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/platform/sealedbox"
)

type paymentKeysKey struct{}

func WithPaymentKeys(ctx context.Context, source, target *sealedbox.PrivateKey) context.Context {
	if source == nil || target == nil {
		return ctx
	}
	return context.WithValue(ctx, paymentKeysKey{}, restoreKeys{source, target.Public()})
}

type sealedRelation struct {
	table, column string
	payment       bool
}

var sealedRelations = []sealedRelation{
	{"commerce.payment_grants", "sealed", true},
	{"public.notification_settings", "sealed_config", false},
	{"public.email_feedback_settings", "sealed_secret", false},
	{"public.application_installations", "config", false},
	{"public.review_settings", "admin_key", false},
}

func (r sealedRelation) keys(ctx context.Context) (restoreKeys, error) {
	var key any = restoreKeyContext{}
	if r.payment {
		key = paymentKeysKey{}
	}
	keys, ok := ctx.Value(key).(restoreKeys)
	if !ok {
		return keys, errors.New("missing archive key for " + r.table)
	}
	return keys, nil
}
func validateInstanceSeals(ctx context.Context, dir string) error {
	for _, r := range sealedRelations {
		f, err := os.Open(filepath.Join(dir, instanceName(r.table)))
		if err != nil {
			return err
		}
		d := json.NewDecoder(f)
		_, err = d.Token()
		for err == nil && d.More() {
			var row map[string]json.RawMessage
			if err = d.Decode(&row); err != nil {
				break
			}
			raw := row[r.column]
			if string(raw) == "null" {
				continue
			}
			var value string
			if json.Unmarshal(raw, &value) != nil || !strings.HasPrefix(value, `\x`) {
				err = ErrInvalidBundle
				break
			}
			var box []byte
			box, err = hex.DecodeString(value[2:])
			if err != nil {
				break
			}
			var keys restoreKeys
			keys, err = r.keys(ctx)
			if err != nil {
				break
			}
			var plain []byte
			plain, err = keys.source.Open(box)
			clear(plain)
		}
		f.Close()
		if err != nil {
			return errors.Join(ErrInvalidBundle, err)
		}
	}
	return nil
}

// PostgreSQL holds the restore locks throughout the read/rewrap/write. Physical
// IDs are valid for this transaction and are paired with their source relation.
type sealedChange struct {
	Family     string `json:"family"`
	RowID      string `json:"row_id"`
	Ciphertext []byte `json:"ciphertext"`
	Storefront []byte `json:"storefront,omitempty"`
	KeyID      string `json:"key_id,omitempty"`
}

func (keys restoreKeys) storefrontBox(sourceFingerprint string, adminBox []byte) ([]byte, error) {
	raw := os.Getenv("STOREFRONT_SEALING_PUBLIC_KEY")
	if raw == "" {
		if sourceFingerprint != "" || keys.source.Public() != keys.target {
			return nil, errors.New("restoring review settings with new keys requires STOREFRONT_SEALING_PUBLIC_KEY")
		}
		return nil, nil
	}
	pub, err := sealedbox.ParsePublicKey(raw)
	if err != nil {
		return nil, err
	}
	if sourceFingerprint == fmt.Sprintf("%x", sha256.Sum256(pub[:])) {
		return nil, nil
	}
	plain, err := keys.source.Open(adminBox)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	return pub.Seal(plain)
}

func resealArchive(ctx context.Context, q *exitrestore.Queries, general restoreKeys, sourceFront string) error {
	rows, err := q.ArchiveSealedRows(ctx)
	if err != nil {
		return err
	}
	changes := make([]sealedChange, 0, len(rows))
	for _, row := range rows {
		keys := general
		if row.Family == "payment" {
			var ok bool
			keys, ok = ctx.Value(paymentKeysKey{}).(restoreKeys)
			if !ok {
				return errors.New("missing archive key for payment grants")
			}
		}
		change := sealedChange{Family: row.Family, RowID: row.RowID}
		if row.Family == "review" {
			change.Storefront, err = keys.storefrontBox(sourceFront, row.Ciphertext)
			if err != nil {
				return err
			}
		}
		switch row.Family {
		case "klaviyo", "shipping", "media":
			change.KeyID = hex.EncodeToString(keys.target.KeyID())
		default:
			if keys.source.Public() == keys.target && change.Storefront == nil {
				continue
			}
		}
		change.Ciphertext, err = keys.rewrap(row.Ciphertext)
		if err != nil {
			return fmt.Errorf("invalid sealed credential in %s: %w", row.Family, err)
		}
		changes = append(changes, change)
	}
	if len(changes) > 0 {
		raw, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		if err = q.ApplyArchiveSealedRows(ctx, raw); err != nil {
			return err
		}
	}
	return general.rekeyPrevious(ctx, q)
}

// An export with live payment authority must bind its independently supplied
// recipient. An operator can omit the payment key for stores with no sealed grants.
func checkPaymentRecipient(ctx context.Context, tx pgx.Tx, metadata ExportMetadata) error {
	if metadata.Sealing["PAYMENTS_SEALING_KEY"] != "" {
		return nil
	}
	needed, err := exitrestore.New(tx).ArchiveHasSealedPayments(ctx)
	if err != nil {
		return err
	}
	if needed {
		return errors.New("PAYMENTS_SEALING_KEY is required to export sealed payment grants")
	}
	return nil
}
