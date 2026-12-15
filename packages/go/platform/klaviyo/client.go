// Package klaviyo maps consented store events to the private Klaviyo API.
package klaviyo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var ErrUnavailable = errors.New("Klaviyo unavailable")
var ErrTimeout = errors.New("Klaviyo timeout")
var ErrList = errors.New("unknown Klaviyo list")

type Client struct{ Transport http.RoundTripper }
type Failure struct {
	Status  int
	RetryAt time.Time
}

func (e *Failure) Error() string { return fmt.Sprintf("klaviyo HTTP %d", e.Status) }

func (c Client) request(ctx context.Context, key, method, path string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "https://a.klaviyo.com/api/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Klaviyo-API-Key "+key)
	req.Header.Set("revision", "2026-10-15")
	req.Header.Set("Accept", "application/vnd.api+json")
	if body != nil {
		req.Header.Set("Content-Type", "application/vnd.api+json")
	}
	client := http.Client{Transport: c.Transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return ErrTimeout
		}
		return ErrUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		fail := &Failure{Status: res.StatusCode}
		header := res.Header.Get("Retry-After")
		if n, err := strconv.ParseUint(header, 10, 32); err == nil {
			fail.RetryAt = time.Now().Add(time.Duration(n) * time.Second)
		} else {
			fail.RetryAt, _ = http.ParseTime(header)
		}
		return fail
	}
	if out != nil && json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(out) != nil {
		return ErrUnavailable
	}
	return nil
}

type KlaviyoList struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DoubleOptIn bool   `json:"double_opt_in"`
}

func (c Client) Lists(ctx context.Context, key string) ([]KlaviyoList, error) {
	lists := []KlaviyoList{}
	path := "lists?page[size]=10"
	for range 10 {
		var page struct {
			Data []struct {
				ID         string
				Attributes struct {
					Name  string
					OptIn string `json:"opt_in_process"`
				}
			}
			Links struct{ Next string }
		}
		if err := c.request(ctx, key, "GET", path, nil, &page); err != nil {
			return nil, err
		}
		for _, l := range page.Data {
			lists = append(lists, KlaviyoList{l.ID, l.Attributes.Name, l.Attributes.OptIn == "double_opt_in"})
		}
		if page.Links.Next == "" {
			break
		}
		next, err := url.Parse(page.Links.Next)
		if err != nil || strings.TrimSuffix(next.Path, "/") != "/api/lists" {
			return nil, errors.New("invalid list pagination")
		}
		path = "lists?" + next.RawQuery
	}
	return lists, nil
}
func (c Client) Verify(ctx context.Context, key, list string) (string, error) {
	var result struct {
		Data []struct {
			ID         string
			Attributes struct {
				Contact struct {
					Name string `json:"organization_name"`
				} `json:"contact_information"`
			}
		}
	}
	if err := c.request(ctx, key, "GET", "accounts", nil, &result); err != nil {
		return "", err
	}
	if len(result.Data) == 0 || result.Data[0].ID == "" {
		return "", ErrUnavailable
	}
	name := result.Data[0].Attributes.Contact.Name
	if list == "" {
		return name, nil
	}
	if strings.ContainsAny(list, "./?#%") {
		return "", ErrList
	}
	var selected struct{ Data struct{ ID string } }
	if err := c.request(ctx, key, "GET", "lists/"+url.PathEscape(list), nil, &selected); err != nil {
		return "", err
	}
	if selected.Data.ID != list {
		return "", ErrList
	}
	return name, nil
}

var metrics = map[string]string{"order.created": "Placed Order", "order.placed": "Placed Order", "order.paid": "Paid Order", "order.fulfilled": "Fulfilled Order", "product.viewed": "Viewed Product", "cart.added": "Added to Cart"}

type DiscountAllocation struct {
	RuleID      int64       `json:"rule_id"`
	RuleName    string      `json:"rule_name"`
	Code        *string     `json:"code"`
	AmountMinor json.Number `json:"amount_minor"`
}

type OrderFacts struct {
	Number              string               `json:"number"`
	Total               string               `json:"total"`
	Currency            string               `json:"currency"`
	DiscountAllocations []DiscountAllocation `json:"discount_allocations,omitempty"`
}

func Map(topic, id, email string, resource int64, when time.Time, order *OrderFacts) (string, []byte, error) {
	doc := func(kind string, attributes map[string]any) map[string]any {
		return map[string]any{"data": map[string]any{"type": kind, "attributes": attributes}}
	}
	profile := doc("profile", map[string]any{"email": email})
	if strings.HasPrefix(topic, "customer.") {
		raw, err := json.Marshal(profile)
		return "profile-import", raw, err
	}
	name, ok := metrics[topic]
	if !ok {
		return "", nil, errors.New("unsupported Klaviyo metric")
	}
	field := "OrderId"
	if !strings.HasPrefix(topic, "order.") {
		field = "ProductID"
	}
	props := map[string]any{"$event_id": id, field: resource}
	attrs := map[string]any{"unique_id": id, "time": when.UTC().Format(time.RFC3339), "metric": doc("metric", map[string]any{"name": name}), "profile": profile, "properties": props}
	if order != nil {
		if len(order.DiscountAllocations) != 0 {
			props["discount_allocations"] = order.DiscountAllocations
		}
		if order.Number != "" {
			props["OrderNumber"] = order.Number
		}
		if order.Total != "" && order.Currency != "" {
			attrs["value"] = json.Number(order.Total)
			attrs["value_currency"] = order.Currency
		}
	}
	raw, err := json.Marshal(doc("event", attrs))
	return "events", raw, err
}
func (c Client) Send(ctx context.Context, key, topic string, body []byte) error {
	path := "events"
	if strings.HasPrefix(topic, "customer.") {
		path = "profile-import"
	}
	return c.request(ctx, key, "POST", path, body, nil)
}
