package shippo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"

	labels "tabcommerce.io/platform/shippinglabels"
)

var _ labels.Provider = (*Client)(nil)

func (a *Client) SearchPoints(context.Context, string, labels.Search) ([]labels.Point, error) {
	return nil, errors.New("Shippo does not support pickup points")
}

func (a *Client) Document(ctx context.Context, key string, rec labels.Receipt) ([]byte, error) {
	if problem := a.lookup(ctx, key, rec.TransactionID, &rec); problem != nil {
		if problem.Status == 410 {
			return nil, labels.ErrDocumentExpired
		}
		return nil, problem
	}
	u, err := url.Parse(rec.LabelURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host != "deliver.goshippo.com" {
		return nil, errors.New("unrecognized Shippo document URL")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 || resp.StatusCode == 410 {
		return nil, labels.ErrDocumentExpired
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (10<<20)+1))
	if err != nil || resp.StatusCode != 200 || len(data) > 10<<20 || !bytes.HasPrefix(data, []byte("%PDF")) {
		return nil, errors.New("invalid Shippo document")
	}
	return data, nil
}
