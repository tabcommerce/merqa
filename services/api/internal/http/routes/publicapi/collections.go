package publicapi

import (
	"context"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

type Collection struct {
	ID             int64                       `json:"id"`
	Title          string                      `json:"title"`
	Slug           string                      `json:"slug"`
	Content        string                      `json:"content"`
	Excerpt        string                      `json:"excerpt"`
	Status         string                      `json:"status"`
	ImageID        int64                       `json:"image_id"`
	ImageURL       string                      `json:"image_url"`
	Version        string                      `json:"version"`
	URL            string                      `json:"url"`
	TemplateSuffix string                      `json:"template_suffix"`
	Collection     *content.CollectionSettings `json:"collection"`
}
type CollectionInput struct {
	Title          string                     `json:"title" minLength:"1" maxLength:"200"`
	Slug           string                     `json:"slug" maxLength:"200"`
	Content        string                     `json:"content" maxLength:"200000"`
	Excerpt        string                     `json:"excerpt" maxLength:"5000"`
	Status         string                     `json:"status" enum:"publish,draft,pending,private"`
	ImageID        int64                      `json:"image_id" minimum:"0"`
	TemplateSuffix *string                    `json:"template_suffix,omitempty" maxLength:"100" pattern:"^[a-z0-9_-]*$"`
	Collection     content.CollectionSettings `json:"collection"`
}

func (in CollectionInput) input() content.ContentInput {
	return content.ContentInput{Title: in.Title, Slug: in.Slug, Content: in.Content, Excerpt: in.Excerpt, Status: in.Status, ImageID: in.ImageID, TemplateSuffix: in.TemplateSuffix, Collection: &in.Collection}
}
func collectionDTO(r content.ContentEntry) Collection {
	return Collection{ID: r.ID, Title: r.Title, Slug: r.Slug, Content: r.Content, Excerpt: r.Excerpt, Status: r.Status, ImageID: r.ImageID, ImageURL: r.ImageURL, Version: r.Version, URL: r.URL, TemplateSuffix: r.TemplateSuffix, Collection: r.Collection}
}

type collectionPath struct {
	ID int64 `path:"collection_id" minimum:"1"`
}
type collectionsInput struct {
	Page    int    `query:"page" minimum:"1" maximum:"100000" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q       string `query:"q" maxLength:"200"`
}
type collectionsOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[Collection]]
}
type collectionOutput struct {
	Body platformhttp.Envelope[Collection]
}
type createCollectionInput struct {
	Body struct {
		Entry          CollectionInput `json:"entry"`
		IdempotencyKey string          `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	}
}
type updateCollectionInput struct {
	ID   int64 `path:"collection_id" minimum:"1"`
	Body struct {
		Entry           CollectionInput `json:"entry"`
		ExpectedVersion string          `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}

func (h *Handler) collections(ctx context.Context, in *collectionsInput) (*collectionsOutput, error) {
	r, e := h.content.List(ctx, admission(ctx).StoreID, "collections", in.Q, "", in.Page, in.PerPage, 0)
	if e != nil {
		return nil, mapError(e)
	}
	out := make([]Collection, 0, len(r.Items))
	for _, v := range r.Items {
		out = append(out, collectionDTO(v))
	}
	return &collectionsOutput{Body: platformhttp.List(out, wooerr.PageInfo(in.Page, adminerr.Result{Total: r.Total, TotalPages: r.Pages}))}, nil
}
func (h *Handler) collection(ctx context.Context, in *collectionPath) (*collectionOutput, error) {
	r, e := h.content.Get(ctx, admission(ctx).StoreID, "collections", in.ID)
	if e != nil {
		return nil, mapError(e)
	}
	return &collectionOutput{Body: platformhttp.Data(collectionDTO(r))}, nil
}
func (h *Handler) createCollection(ctx context.Context, in *createCollectionInput) (*collectionOutput, error) {
	r, e := h.content.Save(ctx, actor(ctx), "collections", 0, "", in.Body.IdempotencyKey, in.Body.Entry.input())
	if e != nil {
		return nil, mapError(e)
	}
	return &collectionOutput{Body: platformhttp.Data(collectionDTO(r))}, nil
}
func (h *Handler) updateCollection(ctx context.Context, in *updateCollectionInput) (*collectionOutput, error) {
	r, e := h.content.Save(ctx, actor(ctx), "collections", in.ID, in.Body.ExpectedVersion, "", in.Body.Entry.input())
	if e != nil {
		return nil, mapError(e)
	}
	return &collectionOutput{Body: platformhttp.Data(collectionDTO(r))}, nil
}

type Membership products.ProductCollection
type membershipsOutput struct {
	Body platformhttp.Envelope[[]Membership]
}
type membershipOutput struct {
	Body platformhttp.Envelope[Membership]
}
type setMembershipInput struct {
	ID           int64 `path:"product_id" minimum:"1"`
	CollectionID int64 `path:"collection_id" minimum:"1"`
	Body         struct {
		ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
		Included        bool   `json:"included"`
	}
}

func (h *Handler) memberships(ctx context.Context, in *productPath) (*membershipsOutput, error) {
	rows, e := h.products.Collections(ctx, admission(ctx).StoreID, in.ID)
	if e != nil {
		return nil, mapError(e)
	}
	out := make([]Membership, 0, len(rows))
	for _, r := range rows {
		out = append(out, Membership(r))
	}
	return &membershipsOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) setMembership(ctx context.Context, in *setMembershipInput) (*membershipOutput, error) {
	r, e := h.products.SetCollection(ctx, actor(ctx), in.ID, in.CollectionID, in.Body.ExpectedVersion, in.Body.Included)
	if e != nil {
		return nil, mapError(e)
	}
	return &membershipOutput{Body: platformhttp.Data(Membership(r))}, nil
}
