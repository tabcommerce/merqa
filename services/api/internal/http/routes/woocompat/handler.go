// Package woocompat serves the admin origin's Woo REST v3 subset.
package woocompat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
	woo "tabcommerce.io/api/internal/modules/woocompat"
)

type Handler struct {
	host    string
	tokens  *integrations.Service
	service *woo.Service
}

func New(adminAuthority string, t *integrations.Service, s *woo.Service) *Handler {
	return &Handler{adminAuthority, t, s}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json")
	rt := lookup(r.Method, r.URL.EscapedPath())
	if h.host == "" || !strings.EqualFold(r.Host, h.host) || rt.operation == "" {
		sendError(w, 404, "rest_no_route", "No matching route.")
		return
	}
	q, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil {
		sendError(w, 400, "rest_invalid_param", "Invalid query.")
		return
	}
	key, secret, ok := r.BasicAuth()
	if len(r.Header.Values("Authorization")) > 0 {
		ok = ok && len(r.Header.Values("Authorization")) == 1 && !q.Has("consumer_key") && !q.Has("consumer_secret")
	} else {
		key = q.Get("consumer_key")
		secret = q.Get("consumer_secret")
		ok = len(q["consumer_key"]) == 1 && len(q["consumer_secret"]) == 1
	}
	if r.TLS == nil || !ok {
		sendError(w, 401, "woocommerce_rest_authentication_error", "HTTPS and valid credentials are required.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), integrations.RequestTimeout)
	defer cancel()
	a, e := h.tokens.BeginWoo(ctx, key, secret, rt.scope, "woo "+rt.operation)
	if e != nil {
		failure(w, e)
		return
	}
	status := 500
	defer func() { h.tokens.Finish(ctx, a, status) }()
	data, e := h.execute(w, r.WithContext(ctx), a, rt, q)
	if e != nil {
		status = failure(w, e)
		return
	}
	status = 200
	if r.Method == "POST" {
		status = 201
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
func sendError(w http.ResponseWriter, status int, code, message string) int {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message, "data": map[string]int{"status": status}})
	return status
}
func failure(w http.ResponseWriter, e error) int {
	var native *adminerr.Error
	var refusal *orders.Refusal
	var conflict *adminerr.ConflictError
	var changed *adminerr.InventoryChangedError
	var rate *integrations.RateError
	switch {
	case errors.Is(e, integrations.ErrUnauthorized):
		return sendError(w, 401, "woocommerce_rest_authentication_error", "Invalid credentials.")
	case errors.Is(e, integrations.ErrScope):
		return sendError(w, 403, "woocommerce_rest_cannot_access", "Insufficient permissions.")
	case errors.As(e, &rate):
		w.Header().Set("Retry-After", strconv.Itoa(rate.RetryAfter))
		return sendError(w, 429, "woocommerce_rest_rate_limit", "Too many requests.")
	case errors.Is(e, products.ErrNotFound), errors.Is(e, orders.ErrNotFound), errors.Is(e, orders.ErrShipmentNotFound):
		return sendError(w, 404, "woocommerce_rest_invalid_id", "Resource not found.")
	case errors.As(e, &native):
		return sendError(w, native.Status, native.Code, native.Message)
	case errors.As(e, &refusal):
		return sendError(w, refusal.Status, refusal.Code, refusal.Message)
	case errors.As(e, &conflict), errors.As(e, &changed):
		return sendError(w, 409, "woocommerce_rest_conflict", "Resource changed.")
	case errors.Is(e, context.DeadlineExceeded):
		return sendError(w, 504, "rest_timeout", "Request timed out.")
	default:
		return sendError(w, 500, "rest_error", "Request failed.")
	}
}
func invalid() error {
	return &adminerr.Error{Status: 400, Code: "rest_invalid_param", Message: "Invalid request parameters."}
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(&struct{}{}) != io.EOF {
		return invalid()
	}
	return nil
}
func number(q url.Values, key string, fallback, max int) (int, error) {
	if !q.Has(key) {
		return fallback, nil
	}
	n, e := strconv.Atoi(q.Get(key))
	if len(q[key]) != 1 || e != nil || n < 1 || n > max {
		return 0, invalid()
	}
	return n, nil
}
func headers(w http.ResponseWriter, r *http.Request, page, size, total int, cursor string) {
	pages := (total + size - 1) / size
	w.Header().Set("X-WP-Total", strconv.Itoa(total))
	w.Header().Set("X-WP-TotalPages", strconv.Itoa(pages))
	links := []string{}
	link := func(n int, rel string) {
		u := url.URL{Scheme: "https", Host: r.Host, Path: r.URL.Path}
		q := url.Values{}
		for _, k := range []string{"per_page", "status", "modified_after"} {
			if value := r.URL.Query().Get(k); value != "" {
				q.Set(k, value)
			}
		}
		q.Set("page", strconv.Itoa(n))
		if rel == "next" && cursor != "" {
			q.Set("cursor", cursor)
		}
		u.RawQuery = q.Encode()
		links = append(links, fmt.Sprintf("<%s>; rel=%q", u.String(), rel))
	}
	if page > 1 {
		link(page-1, "prev")
	}
	if (strings.TrimSuffix(r.URL.Path, "/") == Prefix+"orders" && cursor != "") || (strings.TrimSuffix(r.URL.Path, "/") != Prefix+"orders" && page < pages) {
		link(page+1, "next")
	}
	if len(links) > 0 {
		w.Header().Set("Link", strings.Join(links, ", "))
	}
}
func (h *Handler) execute(w http.ResponseWriter, r *http.Request, a integrations.Admission, rt route, q url.Values) (any, error) {
	ctx := r.Context()
	actor := audit.Actor{StoreID: a.StoreID, UserID: a.UserID, IntegrationID: a.ID}
	can := func(s string) bool { return slices.Contains(a.Scopes, s) }
	page, e := number(q, "page", 1, 21474836)
	if e != nil {
		return nil, e
	}
	size, e := number(q, "per_page", 10, 100)
	if e != nil {
		return nil, e
	}
	key := a.RequestID
	if raw := r.Header.Get("Idempotency-Key"); raw != "" {
		if len(raw) > 100 {
			return nil, invalid()
		}
		key = uuid.NewSHA1(a.ID, []byte(rt.operation+"/"+strconv.FormatInt(rt.id, 10)+"/"+raw))
	}
	switch rt.operation {
	case "GET orders", "GET products", "GET products/id/variations":
		var rows []woo.Object
		var total int
		var next string
		switch rt.operation {
		case "GET orders":
			var after time.Time
			if q.Has("modified_after") {
				after, e = time.Parse(time.RFC3339, q.Get("modified_after"))
				if e != nil {
					after, e = time.Parse("2006-01-02T15:04:05", q.Get("modified_after"))
				}
				if e != nil {
					return nil, invalid()
				}
			}
			status := q.Get("status")
			if status == "any" {
				status = ""
			}
			in := orders.ERPQuery{Page: page, Size: size, Status: status, After: after}
			if q.Has("cursor") {
				date, id, ok := strings.Cut(q.Get("cursor"), ",")
				if !ok {
					return nil, invalid()
				}
				in.Cursor.Updated, e = time.Parse(time.RFC3339Nano, date)
				if e != nil {
					return nil, invalid()
				}
				in.Cursor.ID, e = strconv.ParseInt(id, 10, 64)
				if e != nil || in.Cursor.ID <= 0 {
					return nil, invalid()
				}
			}
			var pos orders.ERPPosition
			rows, total, pos, e = h.service.OrderList(ctx, in)
			if pos.ID != 0 {
				next = pos.Updated.UTC().Format(time.RFC3339Nano) + "," + strconv.FormatInt(pos.ID, 10)
			}
		case "GET products":
			rows, total, e = h.service.ProductList(ctx, a.StoreID, page, size)
		default:
			rows, total, e = h.service.VariationList(ctx, a.StoreID, rt.id, page, size)
		}
		if e == nil {
			headers(w, r, page, size, total, next)
		}
		return rows, e
	case "GET orders/id":
		return h.service.Order(ctx, a.StoreID, rt.id)
	case "GET products/id":
		return h.service.Product(ctx, a.StoreID, rt.id)
	case "GET orders/id/shipment-trackings":
		return h.service.Trackings(ctx, a.StoreID, rt.id)
	case "PUT orders/id":
		var in struct {
			Status string `json:"status"`
		}
		if decode(w, r, &in) != nil || in.Status == "" {
			return nil, invalid()
		}
		if !can("orders.read") || in.Status == "completed" && !can("shipments.write") {
			return nil, integrations.ErrScope
		}
		return h.service.Status(ctx, actor, rt.id, in.Status)
	case "POST orders/id/notes":
		var in struct {
			Note     string `json:"note"`
			Customer bool   `json:"customer_note"`
		}
		if decode(w, r, &in) != nil || strings.TrimSpace(in.Note) == "" || len(in.Note) > 4000 {
			return nil, invalid()
		}
		return h.service.Note(ctx, actor, rt.id, in.Note, in.Customer, key.String())
	case "POST orders/id/shipment-trackings":
		var in woo.Tracking
		if decode(w, r, &in) != nil || strings.TrimSpace(in.Number) == "" || len(in.Number) > 100 || len(in.Carrier) > 100 || len(in.URL) > 500 {
			return nil, invalid()
		}
		if in.URL != "" {
			u, err := url.Parse(in.URL)
			if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
				return nil, invalid()
			}
		}
		return h.service.Track(ctx, actor, rt.id, in, can("orders.write"))
	default:
		var in woo.ProductPatch
		if decode(w, r, &in) != nil || (in.Quantity != nil) == (in.Regular != nil || in.Sale != nil) {
			return nil, invalid()
		}
		scope := "products.write"
		if in.Quantity != nil {
			scope = "inventory.write"
		}
		if !can(scope) {
			return nil, integrations.ErrScope
		}
		return h.service.WriteProduct(ctx, actor, rt.id, rt.vid, in, key)
	}
}
