package metaconversions

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"tabcommerce.io/domain/merchantfeed"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/metagraph"
)

const maxAge = 7 * 24 * time.Hour

var hash = regexp.MustCompile(`^[a-f0-9]{64}$`)
var currency = regexp.MustCompile(`^[A-Z]{3}$`)
var checkoutPath = regexp.MustCompile(`^/(?:[a-zA-Z0-9_-]+/)*checkout/?$`)
var fbp = regexp.MustCompile(`^fb\.1\.[0-9]{13}\.[0-9]{1,20}$`)
var fbc = regexp.MustCompile(`^fb\.1\.[0-9]{13}\.[A-Za-z0-9_-]{1,500}$`)

// Build the wire event from an allowlist. Extensions or unexpected raw billing fields in a Bridge response never travel to Graph.
func purchaseEvent(ref Args, p Purchase) (map[string]any, bool) {
	u, err := url.Parse(p.EventSourceURL)
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || !checkoutPath.MatchString(u.EscapedPath()) || !currency.MatchString(p.Currency) || p.Value < 0 {
		return nil, false
	}
	u.RawQuery, u.Fragment, u.ForceQuery = "", "", false
	ua := p.UserData["client_user_agent"]
	if ua == "" || len(ua) > 512 {
		return nil, false
	}
	user := map[string]string{"client_user_agent": ua}
	for _, k := range []string{"em", "ph", "fn", "ln", "ct", "st", "zp", "country", "external_id"} {
		if v := p.UserData[k]; hash.MatchString(v) {
			user[k] = v
		}
	}
	if ip := p.UserData["client_ip_address"]; net.ParseIP(ip) != nil {
		user["client_ip_address"] = ip
	}
	if v := p.UserData["fbp"]; fbp.MatchString(v) {
		user["fbp"] = v
	}
	if v := p.UserData["fbc"]; fbc.MatchString(v) {
		user["fbc"] = v
	}
	if len(user) < 2 {
		return nil, false
	}
	var ids []string
	mapped := false
	contents := make([]map[string]any, 0, len(p.Lines))
	for _, l := range p.Lines {
		if l.ProductID < 1 || l.Quantity < 1 || l.ItemPrice < 0 || l.VariationID < 0 {
			return nil, false
		}
		id := l.ProductID
		if l.VariationID > 0 {
			id = l.VariationID
		}
		value := strconv.FormatInt(id, 10)
		if v, ok := l.FeedIDs["meta"]; ok {
			if !merchantfeed.ValidOfferID(v) {
				return nil, false
			}
			value = v
			mapped = true
		}
		ids = append(ids, value)
		contents = append(contents, map[string]any{"id": value, "quantity": l.Quantity, "item_price": l.ItemPrice})
	}
	custom := map[string]any{"value": p.Value, "currency": p.Currency, "content_type": "product", "contents": contents}
	if mapped {
		custom["content_ids"] = ids
	}
	return map[string]any{"event_name": "Purchase", "event_time": p.EventTime, "action_source": "website", "event_source_url": u.String(), "event_id": ref.StoreID.String() + "-" + strconv.FormatInt(ref.OrderID, 10), "user_data": user, "custom_data": custom}, true
}

// River owns the execution lease. Each database operation below ends before either external request starts.
func (s *Service) Deliver(ctx context.Context, ref Args) (time.Duration, error) {
	q := sqlc.New(s.DB)
	d, err := q.GetPurchaseDelivery(ctx, sqlc.GetPurchaseDeliveryParams{OrderID: ref.OrderID, ExpectedIdentity: ref.StoreID})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if d.State != "held" && d.State != "pending" {
		return 0, nil
	}
	finish := func(state, reason string, delay time.Duration) (time.Duration, error) {
		n, err := q.UpdatePurchaseDelivery(ctx, sqlc.UpdatePurchaseDeliveryParams{OrderID: ref.OrderID, NewState: state, Reason: reason, At: s.Now()})
		// An API change won the race. Re-read even when this attempt intended a terminal state:
		// a newly held row must keep its job to resume or expire.
		if n == 0 && err == nil {
			return time.Second, nil
		}
		return delay, err
	}
	remaining := d.EventTime.Add(maxAge).Sub(s.Now())
	if remaining <= 0 {
		return finish("skipped", "too_old", 0)
	}
	backoff := min(remaining, time.Minute*(1<<min(d.Attempts, int32(5))))
	if d.State == "held" {
		return min(remaining, 5*time.Minute), nil
	}
	setting, err := q.GetPurchaseSetting(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return finish("skipped", "settings_removed", 0)
	}
	if err != nil {
		return 0, err
	}
	if !setting.Enabled || setting.State == "needs_token" {
		return min(remaining, 5*time.Minute), nil
	}
	raw, err := q.NativeMetaPurchase(ctx, sqlc.NativeMetaPurchaseParams{OrderID: ref.OrderID, EventID: d.EventID})
	if errors.Is(err, pgx.ErrNoRows) {
		return finish("skipped", "order_gone", 0)
	}
	if err != nil {
		return 0, err
	}
	var p Purchase
	if json.Unmarshal(raw, &p) != nil || !p.MarketingConsent {
		return finish("skipped", "context_unavailable", 0)
	}
	paid := time.Unix(p.EventTime, 0)
	if !paid.Add(maxAge).After(s.Now()) {
		return finish("skipped", "too_old", 0)
	}
	event, valid := purchaseEvent(ref, p)
	if !valid {
		return finish("skipped", "context_unavailable", 0)
	}
	if paid.After(s.Now().Add(time.Minute)) {
		return finish("failed", "invalid_purchase", 0)
	}
	token, err := s.Key.Open(setting.SealedToken)
	if err != nil {
		return finish("failed", "credential_unreadable", 0)
	}
	// A remove, disable, or replacement during the Bridge read invalidates this attempt.
	n, err := q.BeginPurchaseAttempt(ctx, sqlc.BeginPurchaseAttemptParams{OrderID: ref.OrderID, Revision: setting.Revision, At: s.Now()})
	if err != nil || n == 0 {
		return time.Second, err
	}
	body := map[string]any{"data": []any{event}}
	if setting.TestEventCode != "" {
		body["test_event_code"] = setting.TestEventCode
	}
	var ack struct {
		Received int `json:"events_received"`
	}
	err = s.Graph.Dataset(ctx, setting.PixelID, string(token), body, &ack)
	switch {
	case err == nil && ack.Received == 1:
		return finish("sent", "", 0)
	case errors.Is(err, metagraph.ErrReauth):
		err = q.HoldPurchaseToken(ctx, setting.Revision)
		return min(remaining, 5*time.Minute), err
	case errors.Is(err, metagraph.ErrRejected) || errors.Is(err, metagraph.ErrDenied):
		return finish("failed", "event_rejected", 0)
	default:
		return finish("pending", "meta_unavailable", backoff)
	}
}
