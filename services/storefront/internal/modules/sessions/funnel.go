package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/domain/merchantfeed"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// Only catalog identifiers and numeric amounts cross the commerce observer boundary.
type FunnelInput struct {
	Name       string   `json:"name"`
	IDs        []string `json:"ids,omitempty"`
	Quantities []int    `json:"quantities,omitempty"`
	Currency   string   `json:"currency,omitempty"`
	Value      *float64 `json:"value,omitempty"`
	Action     string   `json:"action,omitempty"`
}
type content struct {
	ID       string `json:"id"`
	Quantity int    `json:"quantity"`
}
type funnelCustom struct {
	Type     string    `json:"content_type"`
	IDs      []string  `json:"content_ids"`
	Contents []content `json:"contents,omitempty"`
	Currency string    `json:"currency,omitempty"`
	Value    *float64  `json:"value,omitempty"`
}
type wireEvent struct {
	Name   string            `json:"event_name"`
	ID     string            `json:"event_id"`
	Time   int64             `json:"event_time"`
	Source string            `json:"event_source_url"`
	Action string            `json:"action_source"`
	User   map[string]string `json:"user_data"`
	Custom *funnelCustom     `json:"custom_data,omitempty"`
}

var priorities = map[string]int32{"PageView": 1, "ViewContent": 2, "AddToCart": 3, "InitiateCheckout": 4}
var browserID = regexp.MustCompile(`^fb\.1\.[0-9]{13}\.[0-9]{1,20}$`)
var clickID = regexp.MustCompile(`^fb\.1\.[0-9]{13}\.[A-Za-z0-9_-]{1,500}$`)

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
var publicPath = regexp.MustCompile(`^/(?:[\pL\pN_.~-]+/)*[\pL\pN_.~-]*$`)
var privatePath = regexp.MustCompile(`(?i)/(?:account|my-account|order-pay|order-received|recovery|recover|reset-password|withdrawal|api|__merqa)(?:/|$)`)

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}
func WithdrawalKey(store uuid.UUID, fbp string) string { return digest(store.String(), fbp) }

// Keep only public same-origin paths. Query strings can contain checkout keys and contact details.
func funnelSource(source, origin string) string {
	u, err := url.Parse(source)
	if err != nil || u.User != nil || u.Scheme+"://"+u.Host != origin {
		return ""
	}
	if len(u.Path) > 256 || !publicPath.MatchString(u.Path) || privatePath.MatchString(u.Path) || strings.Contains(u.Path, "..") {
		return ""
	}
	u.RawPath, u.RawQuery, u.Fragment, u.ForceQuery = "", "", "", false
	return u.String()
}
func funnelEvent(b Beacon, in FunnelInput, source, fbp, fbc string, now time.Time) (wireEvent, bool) {
	canonical := funnelSource(source, b.Self)
	if canonical == "" || b.Origin != b.Self || isBot(b.UserAgent) || len(b.UserAgent) > 512 || !printable(b.UserAgent) {
		return wireEvent{}, false
	}
	if priorities[in.Name] == 0 || !browserID.MatchString(fbp) {
		return wireEvent{}, false
	}
	ip, err := netip.ParseAddr(b.ClientIP)
	if err != nil {
		return wireEvent{}, false
	}
	e := wireEvent{
		Name: in.Name, Time: now.Unix(), Source: canonical, Action: "website",
		User: map[string]string{"fbp": fbp, "client_ip_address": ip.String(), "client_user_agent": b.UserAgent},
	}
	if clickID.MatchString(fbc) {
		e.User["fbc"] = fbc
	}
	if in.Name != "PageView" {
		if len(in.IDs) == 0 || len(in.IDs) > 64 || len(in.Quantities) != 0 && len(in.Quantities) != len(in.IDs) {
			return wireEvent{}, false
		}
		c := &funnelCustom{Type: "product"}
		for i, id := range in.IDs {
			if !merchantfeed.ValidOfferID(id) {
				return wireEvent{}, false
			}
			c.IDs = append(c.IDs, id)
			if len(in.Quantities) > 0 {
				q := in.Quantities[i]
				if q < 1 || q > 1000000 {
					return wireEvent{}, false
				}
				c.Contents = append(c.Contents, content{id, q})
			}
		}
		if in.Value != nil {
			if *in.Value < 0 || *in.Value > 1e12 || math.IsNaN(*in.Value) || !currencyCode.MatchString(in.Currency) {
				return wireEvent{}, false
			}
			c.Value, c.Currency = in.Value, in.Currency
		}
		e.Custom = c
	}
	// The same page or checkout in two tabs in a half-hour window is one observation.
	// A successful cart mutation has its own nonce so two genuine additions survive.
	slot := strconv.FormatInt(now.Unix()/1800, 10)
	if in.Name == "AddToCart" {
		if _, err := uuid.Parse(in.Action); err != nil {
			return wireEvent{}, false
		}
		slot = in.Action
	}
	e.ID = digest(b.StoreID.String(), fbp, in.Name, e.Source, strings.Join(in.IDs, "\x00"), slot)
	return e, true
}
func (c *Collector) CollectFunnel(ctx context.Context, b Beacon, in FunnelInput, source, fbp, fbc string, expires int64) (bool, error) {
	now := c.deps.Now()
	e, ok := funnelEvent(b, in, source, fbp, fbc, now)
	if !ok {
		return false, nil
	}
	c.mu.Lock()
	allowed := c.allow("meta|"+b.StoreID.String()+"|"+rateSource(b.ClientIP), now)
	c.mu.Unlock()
	if !allowed {
		return false, nil
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return false, err
	}
	return sqlc.New(c.deps.DB).EnqueueFunnel(ctx, sqlc.EnqueueFunnelParams{Visitor: WithdrawalKey(b.StoreID, fbp), Priority: priorities[in.Name], EventID: e.ID, Payload: raw, Deadline: pgtype.Timestamptz{Time: time.Unix(expires, 0), Valid: expires > 0}})
}
func (c *Collector) WithdrawFunnel(ctx context.Context, store uuid.UUID, visitor string) error {
	return sqlc.New(c.deps.DB).WithdrawFunnel(ctx, visitor)
}
