package translations

import (
	"context"
	"errors"
	"net/http"
	themeroutes "tabcommerce.io/api/internal/http/routes/themes"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/translations"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *translations.Service }

func NewHandler(s *translations.Service) *Handler { return &Handler{service: s} }

type getInput struct {
	ObjectType string `path:"object_type" enum:"product,collection,merqa_collection,page,post,menu_item,product_option,product_option_value,metafield_definition,metafield_value,image,checkout"`
	ObjectID   int64  `path:"object_id" minimum:"1"`
	Locale     string `query:"locale" required:"true" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$" doc:"A market language other than the site language"`
}
type translationSaveInput struct {
	ObjectType string `path:"object_type" enum:"product,collection,merqa_collection,page,post,menu_item,product_option,product_option_value,metafield_definition,metafield_value,image,checkout"`
	ObjectID   int64  `path:"object_id" minimum:"1"`
	Body       struct {
		Locale          string             `json:"locale" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$"`
		ExpectedVersion string             `json:"expected_version" minLength:"1" maxLength:"64"`
		Values          map[string]*string `json:"values" doc:"Field → translated text; null clears it. Legacy stores also accept empty text to clear a field."`
	}
}
type listInput struct {
	ObjectType string `query:"object_type" required:"true" enum:"product,collection,merqa_collection,page,post,menu_item,product_option,product_option_value,metafield_definition,metafield_value,image,checkout"`
	Locale     string `query:"locale" required:"true" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$"`
	Q          string `query:"q" maxLength:"200"`
	Page       int    `query:"page" minimum:"1" default:"1"`
	PerPage    int    `query:"per_page" minimum:"1" maximum:"50" default:"20"`
}
type listOutput struct {
	Body platformhttp.Envelope[TranslationList]
}
type output struct {
	Body platformhttp.Envelope[Translation]
}

func (h *Handler) Register(api huma.API) {
	tags := []string{"translations"}
	h.registerTransfer(api)
	h.registerCheckout(api)
	errs := []int{400, 401, 403, 404, 409, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "listTranslations", Method: http.MethodGet, Path: "/api/v1/translations", Summary: "Objects of a type with their translation status in a language", Tags: tags, Errors: errs}, h.list)
	huma.Register(api, huma.Operation{OperationID: "getTranslation", Method: http.MethodGet, Path: "/api/v1/translations/{object_type}/{object_id}", Summary: "An object's source fields and their translation into a language", Tags: tags, Errors: errs}, h.get)
	huma.Register(api, huma.Operation{OperationID: "saveTranslation", Method: http.MethodPut, Path: "/api/v1/translations/{object_type}/{object_id}", Summary: "Set or clear translated fields when the version still matches", Tags: tags, Errors: errs}, h.save)
}

func translationError(err error) error {
	switch {
	case errors.Is(err, translations.ErrFieldConflict):
		return platformhttp.NewHumaError(http.StatusConflict, "edit_conflict", "The source or translation changed. Reload before saving.",
			platformhttp.ErrorDetail{Field: "body.expected_version", Message: "stale"})
	case errors.Is(err, translations.ErrScopeUnavailable):
		return platformhttp.NewHumaError(http.StatusServiceUnavailable, "capability_unavailable", "This translation editor is unavailable for the requested resource.")
	case errors.Is(err, translations.ErrTitleSourceUnavailable):
		return platformhttp.NewHumaError(http.StatusServiceUnavailable, "service_unavailable", "The current page translation source or language directory is not ready.")
	case errors.Is(err, translations.ErrTitlePageMissing):
		return platformhttp.NewHumaError(http.StatusNotFound, "not_found", "Translation resource not found.")
	case errors.Is(err, translations.ErrInvalidField):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_request", "Choose an available target language and submit supported fields or null to clear them.")
	default:
		return wooerr.Map(err)
	}
}

func (h *Handler) list(ctx context.Context, in *listInput) (*listOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.List(ctx, store, in.ObjectType, in.Locale, in.Q, in.Page, in.PerPage)
	if err != nil {
		return nil, translationError(err)
	}
	return &listOutput{Body: platformhttp.Data(listDTO(out))}, nil
}

func (h *Handler) get(ctx context.Context, in *getInput) (*output, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Get(ctx, store, in.ObjectType, in.ObjectID, in.Locale)
	if err != nil {
		return nil, translationError(err)
	}
	return &output{Body: platformhttp.Data(translationDTO(out))}, nil
}

func (h *Handler) save(ctx context.Context, in *translationSaveInput) (*output, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Save(ctx, actor, in.ObjectType, in.ObjectID, in.Body.Locale, in.Body.ExpectedVersion, in.Body.Values)
	if err != nil {
		return nil, translationError(err)
	}
	return &output{Body: platformhttp.Data(translationDTO(out))}, nil
}

type exportOutput struct {
	Body platformhttp.Envelope[Export]
}
type transferInput struct {
	Body struct {
		CSV        string `json:"csv" minLength:"1" maxLength:"2097152"`
		ObjectType string `json:"object_type" enum:"product,collection,merqa_collection,page,post,menu_item,product_option,product_option_value,metafield_definition,metafield_value,image,checkout"`
		Locale     string `json:"locale" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$"`
		Mode       string `json:"mode" enum:"fill_missing,overwrite"`
		Apply      bool   `json:"apply"`
	}
}
type transferOutput struct {
	Body platformhttp.Envelope[TransferResults]
}

// JSON can expand one CSV byte into six bytes (for example a control escape).
// Bound the envelope separately; DecodeCSV still enforces the 2 MiB file limit.
const transferBodyLimit = 6*translations.MaxCSVBytes + 1024

func (h *Handler) registerTransfer(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "exportThemeTranslations", Method: http.MethodGet, Path: "/api/v1/themes/{theme_id}/content/export", Tags: []string{"translations"}, Summary: "Export theme translations as CSV"}, h.exportTheme)
	huma.Register(api, themeroutes.WithWriteBudget(api, huma.Operation{OperationID: "transferThemeTranslations", Method: http.MethodPost, Path: "/api/v1/themes/{theme_id}/content/transfer", Tags: []string{"translations"}, Summary: "Preview or apply theme translations", MaxBodyBytes: transferBodyLimit}), h.transferTheme)

	huma.Register(api, huma.Operation{OperationID: "exportTranslations", Method: http.MethodGet, Path: "/api/v1/translations/export", Tags: []string{"translations"}, Summary: "Export a filtered page of translations as CSV"}, h.export)
	huma.Register(api, huma.Operation{OperationID: "transferTranslations", Method: http.MethodPost, Path: "/api/v1/translations/transfer", Tags: []string{"translations"}, Summary: "Preview or apply a translation CSV", MaxBodyBytes: transferBodyLimit}, h.transfer)
}
func transferError(err error) error {
	var e *translations.InvalidTransfer
	if errors.As(err, &e) {
		return huma.Error422UnprocessableEntity(e.Message)
	}
	return translationError(err)
}
func (h *Handler) export(ctx context.Context, in *listInput) (*exportOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Export(ctx, store, in.ObjectType, in.Locale, in.Q, in.Page, in.PerPage)
	if err != nil {
		return nil, transferError(err)
	}
	return &exportOutput{Body: platformhttp.Data(Export(out))}, nil
}
func (h *Handler) transfer(ctx context.Context, in *transferInput) (*transferOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Transfer(ctx, actor, in.Body.CSV, in.Body.ObjectType, in.Body.Locale, in.Body.Mode, in.Body.Apply)
	if err != nil {
		return nil, transferError(err)
	}
	return &transferOutput{Body: platformhttp.Data(transferDTO(out))}, nil
}

type themeExportInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Locale  string    `query:"locale" required:"true" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$"`
}
type themeTransferInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    struct {
		CSV    string `json:"csv" minLength:"1" maxLength:"2097152"`
		Locale string `json:"locale" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$"`
		Mode   string `json:"mode" enum:"fill_missing,overwrite"`
		Apply  bool   `json:"apply"`
	}
}

func themeTransferError(err error) error {
	var e *translations.InvalidTransfer
	if errors.As(err, &e) {
		return huma.Error422UnprocessableEntity(e.Message)
	}
	return themeroutes.MapError(err)
}
func (h *Handler) exportTheme(ctx context.Context, in *themeExportInput) (*exportOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.ExportTheme(ctx, store, in.ThemeID, in.Locale)
	if err != nil {
		return nil, themeTransferError(err)
	}
	return &exportOutput{Body: platformhttp.Data(Export(out))}, nil
}
func (h *Handler) transferTheme(ctx context.Context, in *themeTransferInput) (*transferOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.TransferTheme(ctx, a, in.ThemeID, in.Body.Locale, in.Body.CSV, in.Body.Mode, in.Body.Apply)
	if err != nil {
		return nil, themeTransferError(err)
	}
	return &transferOutput{Body: platformhttp.Data(transferDTO(out))}, nil
}
