package commerceread

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"time"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/discovery"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/storeapi"
)

const cursorTTL = 15 * time.Minute

func badCursor() error {
	return &storeapi.Error{Code: "merqa_bad_cursor", Status: 400, Message: "Invalid catalog pagination."}
}

// Sign the position and scope together. A valid cursor for a different
// generation or query is stale, while a malformed token is a bad request.
type catalogCursor struct {
	key   string
	scope [sha256.Size]byte
}

func (c catalogCursor) sign(body []byte) []byte {
	mac := hmac.New(sha256.New, []byte(c.key))
	mac.Write([]byte("merqa:catalog:cursor:v1\x00"))
	mac.Write(body)
	return mac.Sum(nil)
}

func (c catalogCursor) encode(pos int, now time.Time) *string {
	body := binary.BigEndian.AppendUint64(nil, uint64(now.Add(cursorTTL).Unix()))
	body = binary.BigEndian.AppendUint32(body, uint32(pos))
	body = append(body, c.scope[:]...)
	token := base64.RawURLEncoding.EncodeToString(append(body, c.sign(body)...))
	return &token
}

func (c catalogCursor) decode(token string, now time.Time) (int, error) {
	const size = 12 + sha256.Size
	b, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(b) != size+sha256.Size || !hmac.Equal(c.sign(b[:size]), b[size:]) {
		return 0, badCursor()
	}
	if now.Unix() >= int64(binary.BigEndian.Uint64(b)) {
		return 0, &storeapi.Error{Code: "merqa_cursor_expired", Status: 409, Message: "Catalog cursor expired."}
	}
	if !hmac.Equal(b[12:size], c.scope[:]) {
		return 0, &storeapi.Error{Code: "merqa_stale_cursor", Status: 409, Message: "Catalog changed. Reload the listing."}
	}
	return int(binary.BigEndian.Uint32(b[8:12])), nil
}

func (s *snapshot) cursorPage(catalog discovery.Catalog, key *sealedbox.PrivateKey, q data.ProductQuery) (*data.ProductQueryResult, []int64, error) {
	forward, backward := q.First > 0, q.Last > 0
	if forward == backward || q.Page != 0 || q.PerPage != 0 || q.Sort != "" || forward && q.Before != "" || backward && q.After != "" {
		return nil, nil, badCursor()
	}
	if key == nil {
		return nil, nil, &storeapi.Error{Code: "merqa_cursor_unavailable", Status: 503, Message: "Catalog pagination is unavailable."}
	}
	generation, err := s.q.GetCacheGeneration(s.ctx)
	if err != nil {
		return nil, nil, err
	}
	scope := q
	scope.First, scope.Last, scope.After, scope.Before = 0, 0, "", ""
	out, ids, err := catalog.Window(s.ctx, scope)
	if err != nil {
		return nil, nil, err
	}
	// Include the ordered result so a stock or price change that affects
	// membership between requests cannot cause omissions or duplicates.
	binding, err := json.Marshal([]any{s.store, catalog.Market.ID, catalog.Locale, generation, scope, ids})
	if err != nil {
		return nil, nil, err
	}
	cur := catalogCursor{key: key.Encode(), scope: sha256.Sum256(binding)}
	now := time.Now()
	start, end := 0, len(ids)
	if token := q.After + q.Before; token != "" {
		pos, err := cur.decode(token, now)
		if err != nil {
			return nil, nil, err
		}
		if pos >= end {
			return nil, nil, badCursor()
		}
		if forward {
			start = pos + 1
		} else {
			end = pos
		}
	}
	if forward {
		end = min(end, start+q.First)
	} else {
		start = max(0, end-q.Last)
	}
	info := &data.CatalogPageInfo{HasPreviousPage: start > 0, HasNextPage: end < len(ids)}
	if start < end {
		info.StartCursor = cur.encode(start, now)
		info.EndCursor = cur.encode(end-1, now)
	}
	out.PageInfo = info
	return out, ids[start:end], nil
}
