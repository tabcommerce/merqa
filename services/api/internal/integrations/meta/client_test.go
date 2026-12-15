package meta

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tabcommerce.io/platform/metagraph"
	"tabcommerce.io/platform/metagraph/metagraphtest"
)

// The dataset check sends the merchant's token as a bearer header only, never in the URL, and
// answers with package errors that carry no upstream text.
func TestCheckDatasetUsesTheMerchantToken(t *testing.T) {
	f := metagraphtest.New()
	defer f.Close()
	f.Datasets["123"] = "merchant-token"
	c := &Client{HTTP: f.HTTP()}
	ctx := context.Background()
	if err := c.CheckDataset(ctx, "123", "merchant-token"); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckDataset(ctx, "123", "other-token"); !errors.Is(err, metagraph.ErrReauth) && !errors.Is(err, metagraph.ErrDenied) {
		t.Fatalf("wrong token: %v", err)
	}
	if err := c.CheckDataset(ctx, "not-a-pixel", "merchant-token"); !errors.Is(err, metagraph.ErrDenied) {
		t.Fatalf("invalid pixel: %v", err)
	}
	if len(f.Leaks) != 0 {
		t.Fatalf("token in URL: %v", f.Leaks)
	}
	if err := c.CheckDataset(ctx, "123", "other-token"); err != nil && strings.Contains(err.Error(), "other-token") {
		t.Fatal("error carries the token")
	}
}
