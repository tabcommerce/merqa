package themes

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/domain/themedev"
	platformhttp "tabcommerce.io/platform/http"
)

type ThemeCodeManifest themedev.RevisionManifest
type ThemeCodeSave themes.CodeSaveRequest
type ThemeCodeReceipt themes.Upload
type ThemeCodeContext struct {
	Theme    Theme             `json:"theme"`
	Manifest ThemeCodeManifest `json:"manifest"`
	Writable bool              `json:"writable"`
}
type codeContextOutput struct {
	Body platformhttp.Envelope[ThemeCodeContext]
}
type codeSaveInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    ThemeCodeSave
}
type codeOperationInput struct {
	OperationID uuid.UUID `path:"operation_id"`
}
type codeReceiptOutput struct {
	Body platformhttp.Envelope[ThemeCodeReceipt]
}
type codeFileInput struct {
	RevisionID uuid.UUID `path:"revision_id"`
	Path       string    `query:"path" minLength:"1" maxLength:"200"`
}
type ThemeCodeFile struct {
	Content string `json:"content"`
}
type codeFileOutput struct {
	Body platformhttp.Envelope[ThemeCodeFile]
}

func (h *Handler) registerCode(api huma.API) {
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/themes" + path, Tags: []string{"themes"}, MaxBodyBytes: 2 << 20, Errors: []int{401, 403, 404, 409, 410, 422, 429, 503}, Middlewares: huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
			c.SetHeader("Cache-Control", "private, no-store")
			next(c)
		}}}
	}
	huma.Register(api, op("getThemeCode", "GET", "/{theme_id}/code"), h.codeContext)
	huma.Register(api, WithWriteBudget(api, op("saveThemeCode", "POST", "/{theme_id}/code")), h.codeSave)
	huma.Register(api, op("getThemeCodeFile", "GET", "/code/revisions/{revision_id}/file"), h.codeFile)
	huma.Register(api, op("getThemeCodeOperation", "GET", "/code/operations/{operation_id}"), h.codeStatus)
	huma.Register(api, op("cancelThemeCodeOperation", "POST", "/code/operations/{operation_id}/cancel"), h.codeCancel)
}
func (h *Handler) codeContext(ctx context.Context, in *themeIDPath) (*codeContextOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	out, e := h.themes.CodeContext(ctx, store, in.ThemeID)
	if e != nil {
		return nil, MapError(e)
	}
	return &codeContextOutput{Body: platformhttp.Data(ThemeCodeContext{Theme: ToTheme(out.Theme), Manifest: ThemeCodeManifest(out.Manifest), Writable: out.Writable})}, nil
}
func (h *Handler) codeFile(ctx context.Context, in *codeFileInput) (*codeFileOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	out, e := h.themes.CodeFile(ctx, store, in.RevisionID, in.Path)
	if e != nil {
		return nil, MapError(e)
	}
	return &codeFileOutput{Body: platformhttp.Data(ThemeCodeFile{Content: out})}, nil
}
func (h *Handler) codeSave(ctx context.Context, in *codeSaveInput) (*codeReceiptOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	out, e := h.themes.SaveCode(actorContext(ctx), store, in.ThemeID, themes.CodeSaveRequest(in.Body))
	if e != nil {
		return nil, MapError(e)
	}
	return &codeReceiptOutput{Body: platformhttp.Data(ThemeCodeReceipt(out))}, nil
}
func (h *Handler) codeStatus(ctx context.Context, in *codeOperationInput) (*codeReceiptOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	out, e := h.themes.UploadStatus(ctx, store, in.OperationID)
	if e != nil {
		return nil, MapError(e)
	}
	return &codeReceiptOutput{Body: platformhttp.Data(ThemeCodeReceipt(out))}, nil
}
func (h *Handler) codeCancel(ctx context.Context, in *codeOperationInput) (*codeReceiptOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	out, e := h.themes.AbortUpload(ctx, store, in.OperationID)
	if e != nil {
		return nil, MapError(e)
	}
	return &codeReceiptOutput{Body: platformhttp.Data(ThemeCodeReceipt(out))}, nil
}
