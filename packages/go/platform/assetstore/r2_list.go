package assetstore

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ListPrefix returns the first bounded page of a directory-like prefix.
// Reclaimers can delete that page and start again without persisting a cursor.
func (r R2) ListPrefix(ctx context.Context, prefix string, limit int) ([]string, error) {
	page, err := r.listPage(ctx, prefix, "", limit)
	if err != nil {
		return nil, err
	}
	for _, key := range page.Keys {
		if !objectKey.MatchString(key) || strings.Contains(key, "..") {
			return nil, errors.New("assetstore: invalid R2 object key")
		}
	}
	return page.Keys, nil
}

func (r R2) listPage(ctx context.Context, prefix, after string, limit int) (FeedObjectPage, error) {
	if !objectKey.MatchString(strings.TrimSuffix(prefix, "/")) || strings.Contains(prefix, "..") || !strings.HasSuffix(prefix, "/") || limit < 1 || limit > 100 {
		return FeedObjectPage{}, errors.New("assetstore: invalid R2 listing bounds")
	}
	params := url.Values{"list-type": {"2"}, "max-keys": {strconv.Itoa(limit)}, "prefix": {prefix}}
	if after != "" {
		params.Set("start-after", after)
	}
	query := strings.ReplaceAll(params.Encode(), "+", "%20")
	res, err := r.bucketRequest(ctx, http.MethodGet, "/"+r.Bucket, query, nil, "", nil)
	if err != nil {
		return FeedObjectPage{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return FeedObjectPage{}, fmt.Errorf("assetstore: list R2 prefix returned HTTP %d", res.StatusCode)
	}
	var page struct {
		XMLName   xml.Name `xml:"ListBucketResult"`
		Truncated bool     `xml:"IsTruncated"`
		Contents  []struct {
			Key string `xml:"Key"`
		} `xml:"Contents"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, 512<<10)).Decode(&page); err != nil {
		return FeedObjectPage{}, fmt.Errorf("assetstore: decode R2 listing: %w", err)
	}
	if len(page.Contents) > limit || page.Truncated && len(page.Contents) == 0 {
		return FeedObjectPage{}, errors.New("assetstore: invalid bounded R2 listing")
	}
	keys := make([]string, 0, len(page.Contents))
	previous := after
	for _, item := range page.Contents {
		if !strings.HasPrefix(item.Key, prefix) || len(item.Key) > 1024 || item.Key <= previous {
			return FeedObjectPage{}, errors.New("assetstore: object outside the requested R2 prefix")
		}
		keys = append(keys, item.Key)
		previous = item.Key
	}
	out := FeedObjectPage{Keys: keys}
	if page.Truncated {
		out.Next = keys[len(keys)-1]
	}
	return out, nil
}
