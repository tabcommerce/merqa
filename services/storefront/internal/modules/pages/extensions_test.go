package pages

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/themeproto"
)

func TestAppExtensionsNegotiation(t *testing.T) {
	id := uuid.New()
	req := Request{ThemeKey: id.String() + "/1"}
	calls := 0
	s := New(Deps{AppExtensions: func(ctx context.Context, theme uuid.UUID, template string) (*themeproto.AppExtensions, error) {
		calls++
		if theme != id || template != "product" {
			t.Fatalf("wrong render: %s %s", theme, template)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing budget")
		}
		if calls > 1 {
			return nil, errors.New("offline")
		}
		return &themeproto.AppExtensions{}, nil
	}})
	for _, v := range []struct {
		version int
		kind    string
		fresh   bool
	}{
		{0, "product", false}, {2, "product", false}, {1, "product", true}, {1, "checkout", false}, {1, "account", false}, {1, "order_pay", false}, {1, "cart", false},
	} {
		in := req
		in.Fresh = v.fresh
		if batch := s.appExtensions(t.Context(), v.version, in, Route{Kind: v.kind}, "product"); batch != nil || calls > 0 {
			t.Fatal(v, batch)
		}
	}
	for i := 1; i <= 2; i++ {
		batch := s.appExtensions(t.Context(), 1, req, Route{Kind: "product"}, "product")
		if (i == 1) != (batch != nil) || calls != i {
			t.Fatal(i, batch, calls)
		}
	}
}
