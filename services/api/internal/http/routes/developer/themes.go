package developer

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	themeroutes "tabcommerce.io/api/internal/http/routes/themes"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/domain/themedev"
	platformhttp "tabcommerce.io/platform/http"
)

type themeInput struct {
	BearerInput
	ThemeID uuid.UUID `path:"theme_id"`
}
type RevisionInput struct {
	BearerInput
	RevisionID uuid.UUID `path:"revision_id"`
}
type fileInput struct {
	RevisionInput
	Path string `query:"path" required:"true" minLength:"1" maxLength:"200"`
}
type restoreInput struct {
	RevisionInput
	Body struct {
		Name string `json:"name,omitempty" maxLength:"100"`
	}
}
type themeSummary struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Role    string    `json:"role"`
	Version int64     `json:"version"`
}
type themesOutput struct {
	Body platformhttp.Envelope[[]themeSummary]
}
type historyOutput struct {
	Body platformhttp.Envelope[[]themedev.Revision]
}
type manifestOutput struct {
	Body platformhttp.Envelope[themedev.RevisionManifest]
}
type fileBody struct {
	Content []byte `json:"content"`
}
type fileOutput struct {
	Body platformhttp.Envelope[fileBody]
}
type restoreOutput struct {
	Body platformhttp.Envelope[themeSummary]
}

func summary(t themes.Theme) themeSummary {
	return themeSummary{ID: t.ID, Name: t.Name, Role: t.Role, Version: t.Version}
}

func (h *Handler) registerThemes(api huma.API) {
	h.registerUploads(api)
	h.registerPublications(api)
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/developer" + path, Tags: []string{"developer"}, MaxBodyBytes: 2048, Errors: []int{401, 403, 404, 409, 422, 503}, Middlewares: huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
			c.SetHeader("Cache-Control", "private, no-store")
			c.SetHeader("Referrer-Policy", "no-referrer")
			next(c)
		}}}
	}
	huma.Register(api, op("getDeveloperRuntime", "GET", "/runtime"), h.runtime)
	huma.Register(api, op("listDeveloperThemes", "GET", "/themes"), h.listThemes)
	huma.Register(api, op("listDeveloperThemeHistory", "GET", "/themes/{theme_id}/history"), h.history)
	huma.Register(api, op("getDeveloperRevision", "GET", "/revisions/{revision_id}"), h.manifest)
	huma.Register(api, op("getDeveloperRevisionFile", "GET", "/revisions/{revision_id}/file"), h.file)
	huma.Register(api, op("restoreDeveloperRevision", "POST", "/revisions/{revision_id}/restore"), h.restore)
}
func (h *Handler) listThemes(ctx context.Context, in *BearerInput) (*themesOutput, error) {
	id, err := h.bearer(ctx, in)
	if err != nil {
		return nil, err
	}
	rows, err := h.themes.List(ctx, id.StoreID)
	if err != nil {
		return nil, themeroutes.MapError(err)
	}
	out := make([]themeSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, summary(r))
	}
	return &themesOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) history(ctx context.Context, in *themeInput) (*historyOutput, error) {
	id, err := h.bearer(ctx, &in.BearerInput)
	if err != nil {
		return nil, err
	}
	rows, err := h.themes.History(ctx, id.StoreID, in.ThemeID)
	if err != nil {
		return nil, themeroutes.MapError(err)
	}
	return &historyOutput{Body: platformhttp.Data(rows)}, nil
}
func (h *Handler) manifest(ctx context.Context, in *RevisionInput) (*manifestOutput, error) {
	id, err := h.bearer(ctx, &in.BearerInput)
	if err != nil {
		return nil, err
	}
	out, err := h.themes.RevisionManifest(ctx, id.StoreID, in.RevisionID)
	if err != nil {
		return nil, themeroutes.MapError(err)
	}
	return &manifestOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) file(ctx context.Context, in *fileInput) (*fileOutput, error) {
	id, err := h.bearer(ctx, &in.BearerInput)
	if err != nil {
		return nil, err
	}
	body, err := h.themes.RevisionFile(ctx, id.StoreID, in.RevisionID, in.Path)
	if err != nil {
		return nil, themeroutes.MapError(err)
	}
	return &fileOutput{Body: platformhttp.Data(fileBody{Content: body})}, nil
}
func (h *Handler) restore(ctx context.Context, in *restoreInput) (*restoreOutput, error) {
	id, err := h.bearerScope(ctx, &in.BearerInput, "theme.write")
	if err != nil {
		return nil, err
	}
	out, err := h.themes.Restore(themes.WithActor(ctx, id.UserID), id.StoreID, in.RevisionID, in.Body.Name)
	if err != nil {
		return nil, themeroutes.MapError(err)
	}
	return &restoreOutput{Body: platformhttp.Data(summary(out))}, nil
}
