package woocompat_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestOrderListPaginationHeaders(t *testing.T) {
	f := setup(t)
	w := f.call("GET", "orders?modified_after=2026-01-01T00:00:00Z&per_page=1", "")
	if w.Code != 200 || w.Header().Get("X-WP-Total") != "2" || w.Header().Get("X-WP-TotalPages") != "2" || !strings.Contains(w.Header().Get("Link"), "page=2") || strings.Contains(w.Body.String(), `"id":712`) {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	link := w.Header().Get("Link")
	target, _, _ := strings.Cut(strings.TrimPrefix(link, "<"), ">")
	u, err := url.Parse(target)
	if err != nil || u.Query().Get("cursor") == "" {
		t.Fatal(link)
	}
	if _, err = f.db.Exec(t.Context(), `INSERT INTO commerce.orders(id,order_state,updated_at) VALUES(713,'processing',now())`); err != nil {
		t.Fatal(err)
	}
	w = f.call("GET", "orders?"+u.RawQuery, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":711`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.call("GET", "orders?per_page=101", ""); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
