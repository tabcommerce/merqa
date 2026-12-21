package imports

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"

	"github.com/google/uuid"
)

// Stage images before the page transaction. Replaying the same CDN object
// uses the media library's idempotency key. Never forward credentials.
func (s *Service) shopImages(ctx context.Context, store uuid.UUID, base string, page sourcePage) error {
	return s.importImages(ctx, store, base, page, true)
}

func (s *Service) importImages(ctx context.Context, store uuid.UUID, base string, page sourcePage, shopify bool) error {
	for i, raw := range page.Items {
		var p struct {
			Images []string
			Skip   string
		}
		if json.Unmarshal(raw, &p) != nil {
			return sourceFailure(SourceInvalid)
		}
		if len(p.Images) == 0 || p.Skip != "" {
			continue
		}
		var ids []int64
		for _, src := range p.Images {
			u, err := url.Parse(src)
			if err != nil || u.Scheme != "https" || shopify && u.Host != "cdn.shopify.com" || u.User != nil || s.deps.ImportMedia == nil {
				return sourceFailure(SourceInvalid)
			}
			hash := sha256.Sum256([]byte(base + "\n" + src))
			id, err := s.deps.ImportMedia(ctx, store, src, hex.EncodeToString(hash[:]))
			if err != nil {
				return sourceFailure(SourceUnavailable)
			}
			ids = append(ids, id)
		}
		var item map[string]json.RawMessage
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		item["image_ids"], _ = json.Marshal(ids)
		page.Items[i], _ = json.Marshal(item)
	}
	return nil
}
