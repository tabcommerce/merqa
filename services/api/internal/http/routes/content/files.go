package content

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/upload"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/media"
	platformhttp "tabcommerce.io/platform/http"
)

type fileListInput struct {
	Q       string `query:"q" maxLength:"200"`
	Type    string `query:"type" enum:"all,image,video,document,other" default:"all"`
	Sort    string `query:"sort" enum:"date_desc,date_asc,name_asc,name_desc" default:"date_desc"`
	Page    int    `query:"page" minimum:"1" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}
type FileIDInput struct {
	ID int64 `path:"file_id" minimum:"1"`
}
type fileUpdateInput struct {
	FileIDInput
	Body struct {
		content.FileInput
		ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}
type fileDeleteInput struct {
	FileIDInput
	ExpectedVersion string `query:"expected_version" required:"true" minLength:"1" maxLength:"64"`
}
type fileUploadForm struct {
	File huma.FormFile `form:"file" contentType:"image/png,image/jpeg,image/webp,image/gif,video/mp4,video/webm,application/pdf" required:"true"`
}
type fileUploadInput struct {
	IdempotencyKey string `header:"X-Merqa-Idempotency-Key" required:"true" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	RawBody        huma.MultipartFormFiles[fileUploadForm]
}
type fileImportInput struct {
	Body struct {
		URL            string `json:"url" format:"uri" maxLength:"2048" pattern:"^https://"`
		IdempotencyKey string `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	}
}
type fileOutput struct {
	Body platformhttp.Envelope[content.FileEntry]
}
type fileListOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[content.FileEntry]]
}

func (h *Handler) registerFiles(api huma.API) {
	tags := []string{"content"}
	errs := []int{400, 403, 404, 409, 413, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "importFile", Method: "POST", Path: "/api/v1/files/import", Tags: tags, Errors: errs, DefaultStatus: 201, Summary: "Import a public HTTPS file to WordPress with safe redirects and a 20 MB cap"}, h.importFile)
	huma.Register(api, huma.Operation{OperationID: "listFiles", Method: "GET", Path: "/api/v1/files", Tags: tags, Errors: errs, Summary: "List WordPress media with source filtering and pagination"}, h.listFiles)
	huma.Register(api, huma.Operation{OperationID: "getFile", Method: "GET", Path: "/api/v1/files/{file_id}", Tags: tags, Errors: errs, Summary: "Read a WordPress file"}, h.getFile)
	huma.Register(api, huma.Operation{OperationID: "updateFile", Method: "PATCH", Path: "/api/v1/files/{file_id}", Tags: tags, Errors: errs, Summary: "Edit display name and image alt text; preserve file URL"}, h.updateFile)
	huma.Register(api, huma.Operation{OperationID: "deleteFile", Method: "DELETE", Path: "/api/v1/files/{file_id}", Tags: tags, Errors: errs, DefaultStatus: 204, Summary: "Permanently delete a WordPress attachment and its physical files"}, h.deleteFile)
	huma.Register(api, huma.Operation{OperationID: "uploadFile", Middlewares: huma.Middlewares{upload.Receive}, Method: "POST", Path: "/api/v1/files", Tags: tags, Errors: errs, DefaultStatus: 201, MaxBodyBytes: content.MaxFileBytes + (1 << 20), Summary: "Upload a file to WordPress with an idempotent retry key", Description: "PNG, JPEG, WebP, GIF, MP4, WebM or PDF, up to 20 MB. Platform stores no file copy."}, h.uploadFile)
}
func (h *Handler) listFiles(ctx context.Context, in *fileListInput) (*fileListOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.ListFiles(ctx, store, in.Q, in.Type, in.Sort, in.Page, in.PerPage)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &fileListOutput{Body: platformhttp.List(out.Items, wooerr.PageInfo(in.Page, adminerr.Result{Total: out.Total, TotalPages: out.Pages}))}, nil
}
func (h *Handler) getFile(ctx context.Context, in *FileIDInput) (*fileOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.GetFile(ctx, store, in.ID)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &fileOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) updateFile(ctx context.Context, in *fileUpdateInput) (*fileOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.SaveFile(ctx, a, in.ID, in.Body.ExpectedVersion, in.Body.FileInput)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &fileOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) deleteFile(ctx context.Context, in *fileDeleteInput) (*struct{}, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return nil, mediaWriteError(h.service.DeleteFile(ctx, a, in.ID, in.ExpectedVersion))
}

func mediaWriteError(err error) error {
	var refusal *adminerr.Error
	if errors.As(err, &refusal) && (refusal.Status == http.StatusConflict || refusal.Status == http.StatusForbidden) {
		return platformhttp.NewHumaError(refusal.Status, refusal.Code, refusal.Message)
	}
	return wooerr.Map(err)
}
func (h *Handler) uploadFile(ctx context.Context, in *fileUploadInput) (*fileOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	file := in.RawBody.Data().File
	defer file.Close()
	if file.Size > content.MaxFileBytes {
		return nil, platformhttp.NewHumaError(http.StatusRequestEntityTooLarge, "upload_too_large", "Files are limited to 20 MB")
	}
	out, err := h.service.UploadFile(ctx, a, file.Filename, file.ContentType, in.IdempotencyKey, file, file.Size)
	if errors.Is(err, media.ErrPDFValidatorUnavailable) {
		return nil, huma.Error502BadGateway(err.Error())
	}
	if err != nil {
		return nil, upload.Map(err)
	}
	return &fileOutput{Body: platformhttp.Data(out)}, nil
}

func (h *Handler) importFile(ctx context.Context, in *fileImportInput) (*fileOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.ImportFile(ctx, a, in.Body.URL, in.Body.IdempotencyKey)
	if errors.Is(err, media.ErrPDFValidatorUnavailable) {
		return nil, huma.Error502BadGateway(err.Error())
	}
	if errors.Is(err, media.ErrImportSource) {
		return nil, huma.Error502BadGateway("could not retrieve the source file", err)
	}
	if err != nil {
		return nil, upload.Map(err)
	}
	return &fileOutput{Body: platformhttp.Data(out)}, nil
}
