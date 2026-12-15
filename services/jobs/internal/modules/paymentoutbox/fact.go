package paymentoutbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/platformevents"
)

const recheck = "payment.recheck"

var checkoutID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)
var timestamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$`)

// Use exact JSON member names, as in the database receipt check. Struct
// decoding accepts case-insensitive keys and treats a null string as absent.
func decodeFact(a Args, raw []byte) (string, bool) {
	if len(raw) > 16<<10 || a.StoreID == uuid.Nil || a.EventID == uuid.Nil {
		return "", false
	}
	sum := sha256.Sum256(raw)
	if a.Digest != hex.EncodeToString(sum[:]) {
		return "", false
	}
	var f map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !json.Valid(raw) || d.Decode(&f) != nil || len(f) != 7 || f["version"] != json.Number("1") || f["origin"] != platformevents.OriginPlatform || f["store_id"] != a.StoreID.String() || f["id"] != a.EventID.String() {
		return "", false
	}
	at, _ := f["time"].(string)
	when, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || when.IsZero() || !timestamp.MatchString(at) {
		return "", false
	}
	topic, _ := f["type"].(string)
	r, _ := f["resource"].(map[string]any)
	id, _ := r["id"].(string)
	switch topic {
	case recheck:
		return topic, len(r) == 2 && r["kind"] == "checkout" && checkoutID.MatchString(id)
	case "order.created", "order.paid", "order.cancelled", "order.fulfilled", "order.refunded":
		refund, _ := r["refund_id"].(string)
		return topic, r["kind"] == "order" && nativeID(id) && (len(r) == 2 || (len(r) == 3 && topic == "order.refunded" && nativeID(refund)))
	default:
		return "", false
	}
}

func nativeID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}
