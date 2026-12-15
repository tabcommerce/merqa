package themes

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/domain/themedev"
	platformhttp "tabcommerce.io/platform/http"
)

type importThemeForm struct {
	File        huma.FormFile `form:"file" contentType:"application/zip,application/x-zip-compressed,application/octet-stream" required:"true"`
	OperationID string        `form:"operation_id" required:"true" format:"uuid"`
	Name        string        `form:"name" required:"true" minLength:"1" maxLength:"100"`
}

type importThemeInput struct {
	RawBody huma.MultipartFormFiles[importThemeForm]
}

type CreatedThemeRevision struct {
	Theme      Theme     `json:"theme"`
	RevisionID uuid.UUID `json:"revision_id"`
}

type createdThemeRevisionOutput struct {
	Body platformhttp.Envelope[CreatedThemeRevision]
}

func (h *Handler) registerImport(api huma.API) {
	huma.Register(api, WithWriteBudget(api, huma.Operation{
		OperationID: "importThemeZIP", Method: http.MethodPost, Path: "/api/v1/themes/import",
		Summary: "Import a custom unpublished theme from ZIP", Tags: []string{"themes"},
		DefaultStatus: http.StatusCreated, MaxBodyBytes: themedev.MaxZIPBytes + (64 << 10),
		Errors:      []int{400, 401, 403, 409, 413, 422, 429, 503},
		Middlewares: huma.Middlewares{h.admitImport()},
	}), h.importZIP)
}

// admitImport runs before Huma reads the multipart body: the capability, one
// import per store, and a shared bound on bodies held in memory.
func (h *Handler) admitImport() func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		store, err := identity.Store(ctx.Context())
		if err != nil {
			platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(http.StatusUnauthorized, "unauthorized", "Sign in to continue"))
			return
		}
		if h.themes == nil || !h.themes.DevelopmentEnabled() {
			platformhttp.WriteEnvelope(ctx, MapError(themes.ErrDevelopmentDisabled))
			return
		}
		work, release, err := h.themes.AdmitUpload(ctx.Context(), store)
		switch {
		case errors.Is(err, themes.ErrUploadQuota):
			platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(http.StatusTooManyRequests, "theme_import_in_progress", "Another theme import is still running. Try again when it finishes"))
			return
		case errors.Is(err, themes.ErrUploadBusy):
			platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(http.StatusTooManyRequests, "theme_import_busy", "Other theme imports are running. Try again in a moment"))
			return
		case err != nil:
			platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(503, "theme_storage_unavailable", "Theme import admission is unavailable"))
			return
		}
		defer release()
		next(huma.WithContext(ctx, work))
	}
}

func (h *Handler) importZIP(ctx context.Context, in *importThemeInput) (*createdThemeRevisionOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	f := in.RawBody.Data()
	id, err := uuid.Parse(f.OperationID)
	if err != nil || id == uuid.Nil {
		return nil, platformhttp.NewHumaError(422, "invalid_operation_id", "Use a valid UUID for the import operation")
	}
	raw, err := io.ReadAll(io.LimitReader(f.File, themedev.MaxZIPBytes+1))
	if err != nil {
		return nil, huma.Error400BadRequest("Cannot read ZIP upload")
	}
	if len(raw) > themedev.MaxZIPBytes {
		return nil, platformhttp.NewHumaError(413, "upload_too_large", "Theme ZIP files are limited to 64 MiB")
	}
	result, err := h.themes.ImportZIP(actorContext(ctx), store, id, f.Name, raw)
	if err != nil {
		return nil, MapError(err)
	}
	return &createdThemeRevisionOutput{Body: platformhttp.Data(CreatedThemeRevision{Theme: ToTheme(result.Theme), RevisionID: result.RevisionID})}, nil
}

type deleteThemeInput struct {
	ThemeID         uuid.UUID `path:"theme_id"`
	ExpectedVersion int64     `query:"expected_version" minimum:"1"`
	ScheduleID      uuid.UUID `query:"schedule_id"`
}

type deletionReview struct {
	Version       int64      `json:"version"`
	Role          string     `json:"role" enum:"main,unpublished"`
	CurrentMainID *uuid.UUID `json:"current_main_id,omitempty"`
	ScheduleID    *uuid.UUID `json:"schedule_id,omitempty"`
}

type deletionReviewOutput struct {
	Body platformhttp.Envelope[deletionReview]
}

func (h *Handler) registerDeletionReview(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "reviewThemeDeletion", Method: http.MethodGet, Path: "/api/v1/themes/{theme_id}/deletion-review",
		Summary: "Review a theme and pending publication schedule before deletion",
		Tags:    []string{"themes"}, Errors: []int{401, 403, 404},
	}, func(ctx context.Context, in *themeIDPath) (*deletionReviewOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		review, err := h.themes.DeletionReview(ctx, store, in.ThemeID)
		if err != nil {
			return nil, MapError(err)
		}
		out := deletionReview{Version: review.Version, Role: review.Role}
		if review.ScheduleID != uuid.Nil {
			out.ScheduleID = &review.ScheduleID
		}
		if review.CurrentMainID != uuid.Nil {
			out.CurrentMainID = &review.CurrentMainID
		}
		return &deletionReviewOutput{Body: platformhttp.Data(out)}, nil
	})
}
