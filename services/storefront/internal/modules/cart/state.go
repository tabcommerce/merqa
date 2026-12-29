package cart

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/platform/db"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

const (
	maxLines      = 100
	maxQuantity   = 999
	maxCodes      = 3
	cartLifetime  = 48 * time.Hour
	abandonAfter  = time.Hour
	tokenBytes    = 32
	changeRetries = 3
)

var tokenShape = regexp.MustCompile(`^[a-f0-9]{64}$`)

// line is one cart line as the shopper chose it. ID is a concrete id: a
// published variant's id, or a simple product's.
type line struct {
	Customization map[string]string           `json:"customization,omitempty"`
	Key           string                      `json:"key"`
	ID            int64                       `json:"id"`
	Quantity      int64                       `json:"quantity"`
	Properties    []storeapi.LineItemProperty `json:"properties,omitempty"`
}

// selection is what the shopper chose: the persisted cart. The amounts are
// never stored as an authority; every read prices it again.
type selection struct {
	LocationID string `json:"company_location_id,omitempty"`
	Buyer      int64  `json:"buyer,omitempty"`
	// The placed order owns the lines. Only a confirmed decline can make
	// these choices visible again to the same cart session.
	Retry    *selection     `json:"retry,omitempty"`
	Lines    []line         `json:"lines"`
	Codes    []string       `json:"codes,omitempty"`
	Note     string         `json:"note,omitempty"`
	Billing  map[string]any `json:"billing,omitempty"`
	Shipping map[string]any `json:"shipping,omitempty"`
	// Method is the chosen delivery ("merqa_shipping:<option id>").
	Point  *verifiedPoint `json:"point,omitempty"`
	Method string         `json:"method,omitempty"`
}

// selectLocation drops the previous destination and any billing information
// supplied by the previous company. Pricing verifies and binds the new buyer.
func (s *selection) selectLocation(id string) {
	if s.LocationID != "" {
		s.Billing = nil
	}
	s.LocationID = id
	s.Buyer = 0
	s.Shipping = nil
	s.Method = ""
	s.Point = nil
}

func (s selection) empty() bool { return len(s.Lines) == 0 }

// lineKey names a line by what it holds, so adding the same item again raises its quantity.
func lineKey(id int64, properties []storeapi.LineItemProperty) string {
	raw, _ := json.Marshal([]any{id, properties})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// propertiesOf orders a line's properties by name: the same properties always make the same line.
func propertiesOf(m map[string]string) []storeapi.LineItemProperty {
	var out []storeapi.LineItemProperty
	for name, value := range m {
		out = append(out, storeapi.LineItemProperty{Name: name, Value: value})
	}
	slices.SortFunc(out, func(a, b storeapi.LineItemProperty) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func newToken() (string, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// sessionHash is how a cart token is stored: the token itself never is.
func sessionHash(token string) []byte {
	sum := sha256.Sum256([]byte("cart-session\x00" + token))
	return sum[:]
}

// held is a cart row read inside a transaction.
type held struct {
	checkout     uuid.UUID
	revision     int64
	state        selection
	found        bool
	quoteExpires time.Time
}

// lock reads and locks the cart a token names. A token that names no cart is an empty one.
func lock(ctx context.Context, q *sqlc.Queries, store uuid.UUID, token string) (held, error) {
	if !tokenShape.MatchString(token) {
		return held{}, nil
	}
	row, err := q.LockCart(ctx, sqlc.LockCartParams{SourceID: store, SessionHash: sessionHash(token)})
	if errors.Is(err, pgx.ErrNoRows) {
		return held{}, nil
	}
	if err != nil {
		return held{}, err
	}
	out := held{checkout: row.CheckoutID, revision: row.Revision, found: true, quoteExpires: row.QuoteExpires}
	if json.Unmarshal(row.Selection, &out.state) != nil {
		// A row this code did not write holds no cart.
		out.state = selection{}
	}
	return out, nil
}

// save creates the cart on its first line or an explicit company selection.
func (s *Service) save(ctx context.Context, q *sqlc.Queries, store uuid.UUID, token string, h held, summary any) (string, uuid.UUID, error) {
	now := s.now()
	state, err := json.Marshal(h.state)
	if err != nil {
		return "", uuid.Nil, err
	}
	quote, err := json.Marshal(summary)
	if err != nil {
		return "", uuid.Nil, err
	}
	digest := sha256.Sum256(state)
	expires := pgtype.Timestamptz{Time: now.Add(cartLifetime), Valid: true}
	abandon := pgtype.Timestamptz{Time: now.Add(abandonAfter), Valid: true}
	if h.found {
		n, err := q.SaveCart(ctx, sqlc.SaveCartParams{Selection: state, QuoteDigest: digest[:], Quote: quote, QuoteExpires: expires, AbandonAt: abandon,
			SourceID: store, SessionHash: sessionHash(token), Revision: h.revision})
		if err != nil {
			return "", uuid.Nil, cartWriteError(err)
		}
		if n != 1 {
			return "", uuid.Nil, errChanged
		}
		return token, h.checkout, nil
	}
	if token, err = newToken(); err != nil {
		return "", uuid.Nil, err
	}
	row, err := q.CreateCart(ctx, sqlc.CreateCartParams{SourceID: store, SessionHash: sessionHash(token), Selection: state,
		QuoteDigest: digest[:], Quote: quote, QuoteExpires: expires, AbandonAt: abandon})
	if err != nil {
		return "", uuid.Nil, cartWriteError(err)
	}
	return token, row.CheckoutID, nil
}

func cartWriteError(err error) error {
	switch {
	case platformdb.Raised(err, "restoration outcome pending"):
		return &storeapi.CheckoutError{Status: 409, Code: "cart_restoring", Message: "Cart recovery is in progress. Try again shortly."}
	case platformdb.Raised(err, "checkout has an original payment attempt"):
		return &storeapi.CheckoutError{Status: 409, Code: "checkout_in_progress", Message: "A payment has started for this cart. Check the order before changing your cart."}
	}
	return err
}

// errChanged: another request changed the cart between this one's read and write.
var errChanged = errors.New("cart changed concurrently")

// Change is one edit of a cart.
type Change struct {
	Customization map[string]string
	// Add puts Quantity of a concrete item in the cart.
	Add        int64
	Quantity   int
	Properties map[string]string
	// Update sets the quantity of the line Key; Remove drops it.
	Update, Remove string
	// ApplyCode and RemoveCode enter and take out a discount code.
	ApplyCode, RemoveCode string
	// Note replaces the order note when SetNote is set.
	Note    string
	SetNote bool
}

func (c Change) key() string {
	k := lineKey(c.Add, propertiesOf(c.Properties))
	if len(c.Customization) == 0 {
		return k
	}
	b, _ := json.Marshal(c.Customization)
	h := sha256.Sum256(append([]byte(k), b...))
	return hex.EncodeToString(h[:16])
}

func (c Change) none() bool {
	return c.Add == 0 && c.Update == "" && c.Remove == "" && c.ApplyCode == "" && c.RemoveCode == "" && !c.SetNote
}

func refusal(status int, code, message string) error {
	return &storeapi.Error{Status: status, Code: code, Message: message}
}

// apply edits the selection. Whether an item can be bought is the quote's question, not this one's.
func (c Change) apply(s *selection) error {
	switch {
	case c.Add != 0:
		if c.Quantity < 1 || c.Quantity > maxQuantity {
			return refusal(400, "invalid_quantity", "Choose a quantity between 1 and 999.")
		}
		properties := propertiesOf(c.Properties)
		key := c.key()
		if i := slices.IndexFunc(s.Lines, func(l line) bool { return l.Key == key }); i >= 0 {
			s.Lines[i].Quantity = min(s.Lines[i].Quantity+int64(c.Quantity), maxQuantity)
			return nil
		}
		if len(s.Lines) >= maxLines {
			return refusal(400, "cart_full", "Your cart can't hold more items.")
		}
		if len(c.Customization) > 0 {
			size := 0
			for _, l := range s.Lines {
				for _, v := range l.Customization {
					size += len(v)
				}
			}
			for _, v := range c.Customization {
				size += len(v)
			}
			if size > 3<<20 {
				return refusal(422, "cart_full", "The files in this cart are too large.")
			}
		}
		s.Lines = append(s.Lines, line{Customization: c.Customization, Key: key, ID: c.Add, Quantity: int64(c.Quantity), Properties: properties})
	case c.Update != "":
		i := slices.IndexFunc(s.Lines, func(l line) bool { return l.Key == c.Update })
		if i < 0 {
			return refusal(404, "cart_item_not_found", "This item is no longer in your cart.")
		}
		if c.Quantity < 1 || c.Quantity > maxQuantity {
			return refusal(400, "invalid_quantity", "Choose a quantity between 1 and 999.")
		}
		s.Lines[i].Quantity = int64(c.Quantity)
	case c.Remove != "":
		i := slices.IndexFunc(s.Lines, func(l line) bool { return l.Key == c.Remove })
		if i < 0 {
			return refusal(404, "cart_item_not_found", "This item is no longer in your cart.")
		}
		s.Lines = slices.Delete(s.Lines, i, i+1)
	case c.ApplyCode != "":
		code := strings.TrimSpace(c.ApplyCode)
		if slices.ContainsFunc(s.Codes, func(have string) bool { return strings.EqualFold(have, code) }) {
			return refusal(400, "coupon_applied", "This discount code is already applied.")
		}
		if len(s.Codes) >= maxCodes {
			return refusal(400, "coupon_limit", "Remove a discount code before adding another one.")
		}
		s.Codes = append(s.Codes, code)
	case c.RemoveCode != "":
		i := slices.IndexFunc(s.Codes, func(have string) bool { return strings.EqualFold(have, c.RemoveCode) })
		if i < 0 {
			return refusal(404, "coupon_not_applied", "This discount code is not applied.")
		}
		s.Codes = slices.Delete(s.Codes, i, i+1)
	case c.SetNote:
		s.Note = strings.TrimSpace(c.Note)
	}
	return nil
}
