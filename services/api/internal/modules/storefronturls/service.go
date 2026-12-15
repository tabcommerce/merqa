// Package storefronturls manages a store's URL redirects, which the storefront serves from PostgreSQL.
package storefronturls

import (
	"context"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
)

type Redirect struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	Kind       string `json:"kind"`
	ResourceID string `json:"resource_id"`
}
type PageInfo struct {
	HasNextPage bool    `json:"has_next_page"`
	EndCursor   *string `json:"end_cursor"`
}

// ImportReport is what an import did (storefront-urls.md "URL redirects"); rows are 1-based.
type ImportReport struct {
	Created  int            `json:"created"`
	Replaced int            `json:"replaced"`
	Failed   []ImportFailed `json:"failed"`
}
type ImportFailed struct {
	Row    int    `json:"row"`
	Source string `json:"source"`
	Error  string `json:"error"`
}
type Snapshot struct {
	Mode      string        `json:"mode"`
	Version   string        `json:"version"`
	Redirects []Redirect    `json:"redirects"`
	PageInfo  PageInfo      `json:"page_info"`
	Import    *ImportReport `json:"import,omitempty"`
}
type ImportRow struct {
	Source string `json:"source"`
	Target string `json:"target"`
}
type Mutation struct {
	Mode      string      `json:"mode,omitempty"`
	Source    string      `json:"source,omitempty"`
	Target    string      `json:"target,omitempty"`
	ID        string      `json:"id,omitempty"`
	IDs       []string    `json:"ids,omitempty"`
	Rows      []ImportRow `json:"rows,omitempty"`
	Overwrite bool        `json:"overwrite,omitempty"`
	Version   string      `json:"expected_version"`
	Key       string      `json:"idempotency_key"`
}

// List is one page of redirects: after a cursor, at most First, optionally matching Query or one ID.
type List struct {
	After string
	First string
	Query string
	ID    string
}
type Deps struct {
	Record func(context.Context, audit.Actor, audit.Write, error)

	Editor RedirectEditor
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{d} }
func (s *Service) Get(ctx context.Context, store uuid.UUID, in List) (Snapshot, error) {
	return s.deps.Editor.Get(ctx, RedirectScope{StoreID: store}, in)
}
func (s *Service) Change(ctx context.Context, actor audit.Actor, action string, in Mutation) (Snapshot, error) {
	var out struct {
		Data Snapshot `json:"data"`
	}
	var err error
	out.Data, err = s.deps.Editor.Change(ctx, RedirectScope{StoreID: actor.StoreID}, action, in)
	s.deps.Record(ctx, actor, audit.Write{Action: "storefront_urls." + action}, err)
	return out.Data, err
}
