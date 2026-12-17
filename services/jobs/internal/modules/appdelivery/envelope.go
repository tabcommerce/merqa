package appdelivery

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/sealedbox"
)

// The headers of every delivery (application-events.md "Delivery protocol").
const (
	HeaderEvent     = "X-Merqa-Event-ID"
	HeaderDelivery  = "X-Merqa-Delivery-ID"
	HeaderTopic     = "X-Merqa-Topic"
	HeaderSignature = "X-Merqa-Signature"
)

// topicSyncRequired tells every subscriber the store could not record a change: read the current state.
const topicSyncRequired = "catalog.sync_required"

// Signature is the X-Merqa-Signature value: t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<body>")>.
func Signature(secret string, at time.Time, body []byte) string {
	stamp := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "."))
	mac.Write(body)
	return "t=" + stamp + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

// destination is where a webhook's events go and the secret they are signed with, as the API sealed it
// (integrations module): the document names its webhook, so a sealed value moved to another row does not
// open for it.
type destination struct {
	Webhook uuid.UUID `json:"application_id"`
	URL     string    `json:"url"`
	Secret  string    `json:"secret"`
}

func openDestination(key *sealedbox.PrivateKey, webhook uuid.UUID, sealed []byte) (destination, error) {
	plain, err := key.Open(sealed)
	if err != nil {
		return destination{}, err
	}
	var d destination
	if err := json.Unmarshal(plain, &d); err != nil || d.Webhook != webhook || d.URL == "" || d.Secret == "" {
		return destination{}, errors.New("the sealed destination is not this webhook's")
	}
	return d, nil
}

// receives says whether a webhook holding topics gets an event of the topic: one of its topics, or the
// capture gap every webhook is told about. The API lets a webhook hold published topics only.
func receives(topic string, topics []string) bool {
	return topic == topicSyncRequired || slices.Contains(topics, topic)
}

// resource is the resource object subscribers receive, with integer identities.
type resource struct {
	ID *int64 `json:"id,omitempty"`

	ParentID       int64 `json:"parent_id,omitempty"`
	SubscriptionID int64 `json:"subscription_id,omitempty"`
	RefundID       int64 `json:"refund_id,omitempty"`
}

var errIdentity = errors.New("the event does not carry the identities its topic needs")

func number(raw string) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, errIdentity
	}
	return n, nil
}

func optionalNumber(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	return number(raw)
}

// storeBody is the exact body every subscriber of an event receives (application-events.md "Delivery protocol and network boundary"):
// {id, version:1, type, store_id, time, resource} with the event's ID and time and the resource's
// identities as integers, and nothing else about the resource.
func storeBody(e Event) ([]byte, error) {
	var out resource
	in := e.Resource
	switch e.Type {
	case topicSyncRequired:
		zero := int64(0)
		out.ID = &zero
	default:
		id, err := number(in.ID)
		if err != nil {
			return nil, err
		}
		out.ID = &id
		if out.ParentID, err = optionalNumber(in.ParentID); err != nil {
			return nil, err
		}
		if e.Type == "product.viewed" || e.Type == "cart.added" {
			if in.Kind != "subscribed_product" || id == 0 || out.ParentID == 0 {
				return nil, errIdentity
			}
			out.SubscriptionID, out.ParentID = out.ParentID, 0
		}
		if out.RefundID, err = optionalNumber(in.RefundID); err != nil {
			return nil, err
		}
	}
	return eventBody(e, out)
}

type purchaseResource struct {
	ID      uuid.UUID `json:"id"`
	Version int64     `json:"version"`
	Cycle   int32     `json:"cycle,omitempty"`
	OrderID int64     `json:"order_id,omitempty"`
}

func eventBody(e Event, out any) ([]byte, error) {
	return json.Marshal(struct {
		ID       uuid.UUID `json:"id"`
		Version  int       `json:"version"`
		Type     string    `json:"type"`
		StoreID  uuid.UUID `json:"store_id"`
		Time     string    `json:"time"`
		Resource any       `json:"resource"`
	}{ID: e.ID, Version: 1, Type: e.Type, StoreID: e.StoreID, Time: e.Time.UTC().Format(time.RFC3339), Resource: out})
}
