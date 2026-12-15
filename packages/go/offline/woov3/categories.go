package woov3

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Category carries original Woo term IDs, canonical source paths and direct product IDs.
type Category struct {
	ID, ParentID     int64
	Name, Slug, Path string
	ProductIDs       []int64
}
type Redirect struct {
	From, To string
	Status   int
}
type Collection struct {
	SourceID      int64
	Title, Handle string
	ProductIDs    []int64
	Redirect      Redirect
}

var separators = regexp.MustCompile(`[^\pL\pN]+`)

// Collections plans one snapshot, parents first and then by term ID. Missing
// parents are roots. The writer resolves SourceID against its durable receipts.
func Collections(categories []Category, occupied []string) ([]Collection, error) {
	byID := map[int64]Category{}
	paths := map[string]bool{}
	for _, c := range categories {
		if c.ID <= 0 || c.ParentID < 0 || byID[c.ID].ID != 0 || paths[c.Path] || !strings.HasPrefix(c.Path, "/") || strings.HasPrefix(c.Path, "//") || strings.TrimSpace(c.Name) == "" {
			return nil, fmt.Errorf("invalid or duplicate category %d", c.ID)
		}
		for _, id := range c.ProductIDs {
			if id <= 0 {
				return nil, fmt.Errorf("invalid product in category %d", c.ID)
			}
		}
		byID[c.ID] = c
		paths[c.Path] = true
	}
	depth := map[int64]int{}
	for _, c := range categories {
		var chain []int64
		for at := c; at.ID != 0 && depth[at.ID] == 0; at = byID[at.ParentID] {
			chain = append(chain, at.ID)
			if len(chain) > len(categories) {
				return nil, fmt.Errorf("category cycle at %d", at.ID)
			}
		}
		for _, id := range slices.Backward(chain) {
			depth[id] = 1 + depth[byID[id].ParentID]
		}
	}
	ordered := slices.Clone(categories)
	slices.SortFunc(ordered, func(a, b Category) int { return cmp.Or(cmp.Compare(depth[a.ID], depth[b.ID]), cmp.Compare(a.ID, b.ID)) })
	members := map[int64][]int64{}
	for _, c := range slices.Backward(ordered) {
		ids := append(members[c.ID], c.ProductIDs...)
		slices.Sort(ids)
		members[c.ID] = slices.Compact(ids)
		if byID[c.ParentID].ID != 0 {
			members[c.ParentID] = append(members[c.ParentID], members[c.ID]...)
		}
	}
	taken := map[string]bool{"all": true}
	for _, s := range occupied {
		taken[s] = true
	}
	out := make([]Collection, 0, len(ordered))
	for _, c := range ordered {
		base := strings.Trim(separators.ReplaceAllString(strings.ToLower(c.Slug), "-"), "-")
		if base == "" {
			base = "collection"
		}
		handle := base
		for n := 2; taken[handle]; n++ {
			handle = base + "-" + strconv.Itoa(n)
		}
		taken[handle] = true
		out = append(out, Collection{c.ID, c.Name, handle, members[c.ID], Redirect{c.Path, "/collections/" + handle, 301}})
	}
	return out, nil
}
