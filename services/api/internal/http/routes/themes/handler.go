package themes

import (
	"context"
	"errors"
	"net/http"
	"path"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/domain/themeeditor"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	themes *themes.Service
	// feature checks the store's plan (cloud, billing.md "Plan features"); nil allows.
	feature func(context.Context, uuid.UUID, string) error
}

func NewHandler(svc *themes.Service) *Handler {
	return &Handler{themes: svc}
}

// WithFeatureCheck refuses file saves that change Liquid files when the store's plan lacks theme_code.
func (h *Handler) WithFeatureCheck(check func(context.Context, uuid.UUID, string) error) *Handler {
	h.feature = check
	return h
}

func (h *Handler) Register(api huma.API) {
	h.registerCode(api)
	h.registerSchedules(api)
	h.registerImport(api)
	h.registerDeletionReview(api)
	h.registerSnapshot(api)
	huma.Register(api, huma.Operation{
		OperationID: "getThemeCapabilities", Method: http.MethodGet, Path: "/api/v1/themes/capabilities",
		Summary: "Read available theme features for this store", Tags: []string{"themes"},
	}, h.capabilities)
	huma.Register(api, huma.Operation{
		OperationID: "listThemes", Method: http.MethodGet, Path: "/api/v1/themes",
		Summary: "List the store's theme library", Tags: []string{"themes"},
	}, h.list)
	huma.Register(api, WithWriteBudget(api, huma.Operation{
		OperationID: "createTheme", Method: http.MethodPost, Path: "/api/v1/themes",
		Summary: "Add a theme to the library", Tags: []string{"themes"}, DefaultStatus: http.StatusCreated,
		Errors: []int{http.StatusConflict},
	}), h.create)
	huma.Register(api, huma.Operation{
		OperationID: "getTheme", Method: http.MethodGet, Path: "/api/v1/themes/{theme_id}",
		Summary: "Get a theme and its file manifest", Tags: []string{"themes"}, Errors: []int{http.StatusNotFound},
	}, h.get)
	huma.Register(api, huma.Operation{
		OperationID: "renameTheme", Method: http.MethodPatch, Path: "/api/v1/themes/{theme_id}",
		Summary: "Rename a theme", Tags: []string{"themes"}, Errors: []int{http.StatusNotFound},
	}, h.rename)
	huma.Register(api, huma.Operation{
		OperationID: "deleteTheme", Method: http.MethodDelete, Path: "/api/v1/themes/{theme_id}",
		Summary: "Delete an unpublished theme", Tags: []string{"themes"}, DefaultStatus: http.StatusNoContent,
		Errors: []int{http.StatusNotFound, http.StatusConflict},
	}, h.delete)
	huma.Register(api, huma.Operation{
		OperationID: "copyTheme", Method: http.MethodPost, Path: "/api/v1/themes/{theme_id}/copy",
		Summary: "Duplicate a theme as an unpublished copy", Tags: []string{"themes"}, DefaultStatus: http.StatusCreated,
		Errors: []int{http.StatusNotFound, http.StatusConflict},
	}, h.copy)
	huma.Register(api, huma.Operation{
		OperationID: "publishTheme", Method: http.MethodPost, Path: "/api/v1/themes/{theme_id}/publish",
		Summary:     "Make a theme the live theme",
		Description: "Publish the reviewed immutable candidate with main/source CAS and a durable operation receipt. Stale reviews return 409.",
		Tags:        []string{"themes"}, Errors: []int{http.StatusNotFound, http.StatusConflict},
	}, h.publish)
	huma.Register(api, huma.Operation{OperationID: "reviewThemePublication", Method: "GET", Path: "/api/v1/themes/{theme_id}/publication-review", Tags: []string{"themes"}, Errors: []int{404, 409}}, h.publicationReview)
	huma.Register(api, huma.Operation{OperationID: "getThemePublication", Method: "GET", Path: "/api/v1/themes/publications/{operation_id}", Tags: []string{"themes"}, Errors: []int{404, 409}}, h.publicationStatus)

	huma.Register(api, WithWriteBudget(api, huma.Operation{
		OperationID: "saveThemeFiles", Method: http.MethodPut, Path: "/api/v1/themes/{theme_id}/files",
		Summary:     "Save theme files",
		Description: "Every file carries the hash the editor last read; any mismatch fails the whole save with 409 theme_file_conflict. The resulting theme is validated; problems fail with 422 theme_invalid. Saving the live theme publishes immediately. Market override files (config/markets.json, *.context.<market>.json) fail with 403 theme_market_overrides_unavailable in editions without them.",
		Tags:        []string{"themes"}, MaxBodyBytes: 4 << 20,
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}), h.save)
	huma.Register(api, WithWriteBudget(api, huma.Operation{
		OperationID: "updateTheme", Method: http.MethodPost, Path: "/api/v1/themes/{theme_id}/update",
		Summary:     "Add an updated draft from the same theme release family",
		Description: "Three-way merges the installed release, current store files and an eligible target release. Conflicts return 409 theme_upgrade_conflict and invalid results return 422 theme_invalid. Success adds a new unpublished theme to the library. Clients can pin the official target with release_id.",
		Tags:        []string{"themes"}, DefaultStatus: http.StatusCreated,
		Errors: []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}), h.update)
}

type ThemeCapabilities struct {
	Starter            *themes.StarterOffer `json:"starter,omitempty"`
	DevelopmentEnabled bool                 `json:"development_enabled"`
	CatalogEnabled     bool                 `json:"catalog_enabled"`
}

type themeCapabilitiesOutput struct {
	Body platformhttp.Envelope[ThemeCapabilities]
}

func (h *Handler) capabilities(ctx context.Context, _ *struct{}) (*themeCapabilitiesOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	offer, err := h.themes.StarterOffer(ctx)
	if err != nil {
		return nil, MapError(err)
	}
	return &themeCapabilitiesOutput{Body: platformhttp.Data(ThemeCapabilities{
		Starter:            offer,
		DevelopmentEnabled: h.themes.DevelopmentEnabled(),
		CatalogEnabled:     h.themes.CatalogAvailable(store),
	})}, nil
}

func (h *Handler) list(ctx context.Context, _ *struct{}) (*listOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.themes.Library(ctx, store)
	if err != nil {
		return nil, MapError(err)
	}
	out := make([]Theme, 0, len(list))
	for _, t := range list {
		out = append(out, ToTheme(t))
	}
	return &listOutput{Body: platformhttp.Data(out)}, nil
}

func (h *Handler) create(ctx context.Context, in *createInput) (*createdThemeOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	t, err := h.themes.AddStarter(actorContext(ctx), store, in.Body.Name)
	if err != nil {
		return nil, MapError(err)
	}
	return &createdThemeOutput{Status: http.StatusCreated, Body: platformhttp.Data(ToTheme(t))}, nil
}

func (h *Handler) get(ctx context.Context, in *themeIDPath) (*themeFilesOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	t, files, err := h.themes.Get(ctx, store, in.ThemeID)
	if err != nil {
		return nil, MapError(err)
	}
	return &themeFilesOutput{Body: platformhttp.Data(ThemeWithFiles{Theme: ToTheme(t), Files: toFiles(files)})}, nil
}

func (h *Handler) rename(ctx context.Context, in *renameInput) (*themeOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	t, err := h.themes.Rename(ctx, store, in.ThemeID, in.Body.Name)
	if err != nil {
		return nil, MapError(err)
	}
	return &themeOutput{Body: platformhttp.Data(ToTheme(t))}, nil
}

func (h *Handler) delete(ctx context.Context, in *deleteThemeInput) (*struct{}, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.themes.DeleteReviewed(ctx, store, in.ThemeID, in.ExpectedVersion, in.ScheduleID); err != nil {
		return nil, MapError(err)
	}
	return nil, nil
}

func (h *Handler) copy(ctx context.Context, in *copyInput) (*createdThemeOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	t, err := h.themes.Copy(actorContext(ctx), store, in.ThemeID, in.Body.Name)
	if err != nil {
		return nil, MapError(err)
	}
	return &createdThemeOutput{Status: http.StatusCreated, Body: platformhttp.Data(ToTheme(t))}, nil
}

type updateThemeInput struct {
	ThemeID   uuid.UUID `path:"theme_id"`
	ReleaseID uuid.UUID `query:"release_id"`
}

func (h *Handler) update(ctx context.Context, in *updateThemeInput) (*updateOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	report, err := h.themes.UpdateToRelease(actorContext(ctx), store, in.ThemeID, in.ReleaseID, identity.AdminLocale(ctx))
	if err != nil {
		return nil, MapError(err)
	}
	return &updateOutput{Status: http.StatusCreated, Body: platformhttp.Data(toUpdate(report))}, nil
}

func (h *Handler) publish(ctx context.Context, in *publishInput) (*publicationOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	receipt, e := h.themes.PublishRevision(actorContext(ctx), store, in.ThemeID, in.Body)
	if e != nil {
		return nil, MapError(e)
	}
	return &publicationOutput{Body: platformhttp.Data(receipt)}, nil
}
func (h *Handler) publicationReview(ctx context.Context, in *publicationReviewInput) (*publicationReviewOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	review, e := h.themes.PublicationReview(ctx, store, in.ThemeID, in.RevisionID)
	if e != nil {
		return nil, MapError(e)
	}
	return &publicationReviewOutput{Body: platformhttp.Data(review)}, nil
}
func (h *Handler) publicationStatus(ctx context.Context, in *publicationInput) (*publicationOutput, error) {
	store, e := identity.Store(ctx)
	if e != nil {
		return nil, e
	}
	receipt, e := h.themes.PublicationStatus(ctx, store, in.OperationID)
	if e != nil {
		return nil, MapError(e)
	}
	return &publicationOutput{Body: platformhttp.Data(receipt)}, nil
}

func (h *Handler) save(ctx context.Context, in *themeSaveInput) (*themeFilesOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	changes := make([]themes.Change, 0, len(in.Body.Files))
	for _, f := range in.Body.Files {
		change := themes.Change{Path: f.Path, ExpectedSHA256: f.ExpectedSHA256}
		switch {
		case f.Delete && f.Content != nil:
			return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_change", "a change either sets content or deletes", platformhttp.ErrorDetail{Field: f.Path, Message: "content and delete are exclusive"})
		case f.Delete:
		case f.Content == nil:
			return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_change", "a change needs content or delete=true", platformhttp.ErrorDetail{Field: f.Path, Message: "missing content"})
		default:
			change.Content = []byte(*f.Content)
		}
		changes = append(changes, change)
	}
	// The visual editor saves JSON only. Support sessions have a stricter
	// deletion limit and must never enter the code editing path.
	_, support := identity.Support(ctx)
	removals := 0
	for _, change := range changes {
		if support && change.Content == nil {
			removals++
			if removals > 1 {
				return nil, platformhttp.NewHumaError(403, "support_forbidden", "Support cannot remove multiple templates at once")
			}
		}
		if path.Clean(change.Path) == change.Path && themeeditor.IsDocument(change.Path) {
			continue
		}
		if support {
			return nil, platformhttp.NewHumaError(403, "support_forbidden", "Only visual theme settings and templates are available")
		}
		if err := identity.Permit(ctx, "themes.code"); err != nil {
			return nil, err
		}
	}
	if h.feature != nil && slices.ContainsFunc(changes, func(c themes.Change) bool { return path.Ext(c.Path) != ".json" }) {
		if err := h.feature(ctx, store, "theme_code"); err != nil {
			return nil, err
		}
	}
	t, files, err := h.themes.Save(actorContext(ctx), store, in.ThemeID, changes)
	if err != nil {
		return nil, MapError(err)
	}
	return &themeFilesOutput{Body: platformhttp.Data(ThemeWithFiles{Theme: ToTheme(t), Files: toFiles(files)})}, nil
}

// MapError turns theme library errors into the REST error shape.
func MapError(err error) error {
	if response := BudgetResponse(err); response != nil {
		return response
	}
	var conflict *themes.ConflictError
	var publish *themes.PublishConflictError
	var invalid *themes.InvalidError
	var upgrade *themes.UpgradeConflictError
	switch {
	case errors.Is(err, themes.ErrCatalogUnavailable):
		return platformhttp.NewHumaError(503, "theme_catalog_unavailable", err.Error())
	case errors.Is(err, themecatalog.ErrDownload):
		return platformhttp.NewHumaError(503, "theme_download_failed", err.Error())
	case errors.Is(err, themecatalog.ErrUpgrade):
		return platformhttp.NewHumaError(409, "theme_engine_upgrade_required", err.Error())
	case errors.Is(err, themes.ErrContentReservation), errors.Is(err, themes.ErrUploadWorkTimeout):
		return platformhttp.NewHumaError(503, "theme_storage_unavailable", err.Error())
	case errors.Is(err, themes.ErrCatalogChanged):
		return platformhttp.NewHumaError(409, "theme_catalog_changed", err.Error())
	case errors.Is(err, themes.ErrPublicationChanged):
		return platformhttp.NewHumaError(409, "theme_publication_changed", err.Error())
	case errors.Is(err, themes.ErrPublicationPinned):
		return platformhttp.NewHumaError(409, "theme_publication_pinned", err.Error())
	case errors.Is(err, themes.ErrDevelopmentDisabled):
		return platformhttp.NewHumaError(503, "theme_development_unavailable", err.Error())
	case errors.Is(err, themes.ErrMarketOverridesUnavailable):
		return platformhttp.NewHumaError(http.StatusForbidden, "theme_market_overrides_unavailable", err.Error())
	case errors.Is(err, themes.ErrUploadBusy):
		return platformhttp.NewHumaError(429, "theme_upload_busy", err.Error())
	case errors.Is(err, themes.ErrUploadQuota):
		return platformhttp.NewHumaError(429, "theme_upload_quota", err.Error())
	case errors.Is(err, themes.ErrUploadClosed):
		return platformhttp.NewHumaError(410, "theme_upload_closed", err.Error())
	case errors.Is(err, themes.ErrUploadConflict):
		return platformhttp.NewHumaError(409, "theme_upload_conflict", err.Error())
	case errors.Is(err, themes.ErrUploadIncomplete):
		return platformhttp.NewHumaError(409, "theme_upload_incomplete", err.Error())
	case errors.Is(err, themes.ErrUploadInvalid):
		return platformhttp.NewHumaError(422, "theme_upload_invalid", err.Error())
	case errors.Is(err, themes.ErrRevisionIncomplete):
		return platformhttp.NewHumaError(http.StatusConflict, "theme_revision_incomplete", err.Error())
	case errors.Is(err, themes.ErrStoreExited):
		return platformhttp.NewHumaError(http.StatusConflict, "store_exited", err.Error())
	case errors.Is(err, themes.ErrNotFound), errors.Is(err, themes.ErrSnapshotNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "theme_not_found", "theme not found")
	case errors.Is(err, themes.ErrLibraryFull):
		return platformhttp.NewHumaError(http.StatusConflict, "theme_library_full", err.Error())
	case errors.Is(err, themes.ErrUpToDate):
		return platformhttp.NewHumaError(http.StatusConflict, "theme_up_to_date", err.Error())
	case errors.Is(err, themes.ErrNoLineage):
		return platformhttp.NewHumaError(http.StatusConflict, "theme_not_updatable", err.Error())
	case errors.Is(err, themes.ErrDeleteMain):
		return platformhttp.NewHumaError(http.StatusConflict, "theme_is_live", err.Error())
	case errors.As(err, &conflict):
		details := make([]platformhttp.ErrorDetail, 0, len(conflict.Files))
		for _, f := range conflict.Files {
			details = append(details, platformhttp.ErrorDetail{Field: f.Path, Message: "changed since it was loaded",
				Details: map[string]any{"expected_sha256": f.Expected, "current_sha256": f.Current}})
		}
		return platformhttp.NewHumaError(http.StatusConflict, "theme_file_conflict", err.Error(), details...)
	case errors.As(err, &publish):
		current := ""
		if publish.CurrentMain != nil {
			current = publish.CurrentMain.String()
		}
		return platformhttp.NewHumaError(http.StatusConflict, "live_theme_changed", err.Error(),
			platformhttp.ErrorDetail{Field: "expected_main_theme_id", Message: "stale", Details: map[string]any{"current_main_theme_id": current}})
	case errors.As(err, &upgrade):
		details := make([]platformhttp.ErrorDetail, 0, len(upgrade.Paths))
		for _, p := range upgrade.Paths {
			details = append(details, platformhttp.ErrorDetail{Field: p, Message: "custom code must be resolved before upgrading"})
		}
		return platformhttp.NewHumaError(http.StatusConflict, "theme_upgrade_conflict", err.Error(), details...)
	case errors.As(err, &invalid):
		details := make([]platformhttp.ErrorDetail, 0, len(invalid.Issues))
		for _, issue := range invalid.Issues {
			details = append(details, platformhttp.ErrorDetail{Field: issue.Path + issue.Pointer, Message: issue.Message})
		}
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "theme_invalid", err.Error(), details...)
	default:
		return huma.Error500InternalServerError("theme operation failed", err)
	}
}

// actorContext propagates only identity established by session middleware.
func actorContext(ctx context.Context) context.Context {
	if id, err := identity.User(ctx); err == nil {
		return themes.WithActor(ctx, id)
	}
	return ctx
}
