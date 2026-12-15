// Package meta checks a merchant's Meta Conversions API credential before it is saved
// (packages/contracts/customer-events.md). It never exposes upstream error bodies or tokens.
package meta

import (
	"context"
	"net/http"

	"tabcommerce.io/platform/metagraph"
)

type Client struct {
	Version string
	HTTP    *http.Client
}

// CheckDataset confirms that token can read the merchant's dataset (pixel) id.
func (c *Client) CheckDataset(ctx context.Context, id, token string) error {
	var out struct{ ID string }
	err := (&metagraph.Client{Version: c.Version, HTTP: c.HTTP}).Dataset(ctx, id, token, nil, &out)
	if err == nil && out.ID != id {
		return metagraph.ErrUnavailable
	}
	return err
}
