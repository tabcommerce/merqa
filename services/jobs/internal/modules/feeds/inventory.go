package feeds

import (
	"context"
	"encoding/json"
)

type InventoryResult struct {
	Scanned int    `json:"scanned"`
	Queued  int64  `json:"queued"`
	Ignored int    `json:"ignored"`
	Next    string `json:"next"`
	Done    bool   `json:"done"`
}

// Inventory enqueues one storage page. Only the ordinary collector can delete objects.
func (s *Service) Inventory(ctx context.Context, after string, limit int) (InventoryResult, error) {
	page, err := s.Objects.ListFeedObjects(ctx, after, limit)
	if err != nil {
		return InventoryResult{}, err
	}
	result := InventoryResult{Scanned: len(page.Keys), Next: page.Next, Done: page.Next == ""}
	versions := make([]version, 0, len(page.Keys))
	for _, key := range page.Keys {
		id, hash, valid := s.Objects.FeedObjectVersion(key)
		if !valid {
			result.Ignored++
			continue
		}
		versions = append(versions, version{ObjectID: id, Digest: hash})
	}
	if len(versions) > 0 {
		data, err := json.Marshal(versions)
		if err != nil {
			return InventoryResult{}, err
		}
		result.Queued, err = s.Queries.EnqueueInventoriedFeeds(ctx, data)
		if err != nil {
			return InventoryResult{}, err
		}
	}
	return result, nil
}
