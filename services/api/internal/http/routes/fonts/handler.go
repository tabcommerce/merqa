// Package fonts serves the font library to the theme editors (architecture
// §4.4.1): Admin's (session) and the local editor's in `merqa theme dev`
// (developer grant), plus store font uploads from Admin.
package fonts

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	themeroutes "tabcommerce.io/api/internal/http/routes/themes"
	"tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/fonts"
	domain "tabcommerce.io/domain/fonts"
	platformhttp "tabcommerce.io/platform/http"
	protofonts "tabcommerce.io/themeproto/fonts"
)

type Handler struct {
	service   *fonts.Service
	developer *developer.Service
}

func NewHandler(s *fonts.Service, d *developer.Service) *Handler {
	return &Handler{service: s, developer: d}
}

// maxSearchOffset bounds the search cursor (an offset into the catalog).
const maxSearchOffset = 100000

type searchInput struct {
	Query    string `query:"q" maxLength:"100"`
	Category string `query:"category" enum:"sans_serif,serif,display,handwriting,monospace"`
	Cursor   string `query:"cursor" maxLength:"10" pattern:"^[0-9]*$"`
}

// familiesBody is named: an anonymous body struct here took the schema name
// of another package's body (Huma names schemas by type name), so requests
// were validated against the resources lookup body.
type familiesBody struct {
	Families []string `json:"families" maxItems:"20"`
}

type lookupInput struct {
	Body familiesBody
}

type pageOutput struct {
	Body platformhttp.Envelope[fonts.Page]
}
type familiesOutput struct {
	Body platformhttp.Envelope[[]fonts.Family]
}
type facesOutput struct {
	Body platformhttp.Envelope[[]protofonts.FontFamily]
}
type familyOutput struct {
	Body platformhttp.Envelope[fonts.Family]
}

type uploadForm struct {
	File   huma.FormFile `form:"file" contentType:"font/woff2,font/woff,application/font-woff,application/octet-stream" required:"true"`
	Name   string        `form:"name" required:"true" minLength:"1" maxLength:"100"`
	Weight int           `form:"weight" required:"true" minimum:"100" maximum:"900"`
	Style  string        `form:"style" required:"true" enum:"normal,italic"`
	Rights bool          `form:"rights" required:"true"`
}

type uploadInput struct {
	RawBody huma.MultipartFormFiles[uploadForm]
}

// developerSearchInput repeats searchInput's fields: Huma does not read
// parameters from an embedded struct.
type developerSearchInput struct {
	Authorization string `header:"Authorization" maxLength:"128"`
	Query         string `query:"q" maxLength:"100"`
	Category      string `query:"category" enum:"sans_serif,serif,display,handwriting,monospace"`
	Cursor        string `query:"cursor" maxLength:"10" pattern:"^[0-9]*$"`
}

type developerFamiliesInput struct {
	Authorization string `header:"Authorization" maxLength:"128"`
	Body          familiesBody
}

func (h *Handler) Register(api huma.API) {
	tags := []string{"fonts"}
	errs := []int{400, 401, 403, 409, 413, 422}
	huma.Register(api, huma.Operation{OperationID: "listFonts", Method: http.MethodGet, Path: "/api/v1/fonts", Tags: tags, Errors: errs,
		Summary: "Search the font library: active platform fonts and the store's own, the store's first"}, func(ctx context.Context, in *searchInput) (*pageOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return h.search(ctx, store, in)
	})
	huma.Register(api, huma.Operation{OperationID: "lookupFonts", Method: http.MethodPost, Path: "/api/v1/fonts/lookup", Tags: tags, Errors: errs, MaxBodyBytes: 4096,
		Summary: "Describe saved font families (retired ones too: saved settings keep rendering)"}, func(ctx context.Context, in *lookupInput) (*familiesOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return h.lookup(ctx, store, in)
	})
	huma.Register(api, themeroutes.WithWriteBudget(api, huma.Operation{OperationID: "uploadFont", Method: http.MethodPost, Path: "/api/v1/fonts", Tags: tags, Errors: errs, DefaultStatus: http.StatusCreated, MaxBodyBytes: domain.MaxFileBytes + 1<<16,
		Summary:     "Add a font file to the store's fonts",
		Description: "WOFF2 or WOFF up to 2 MB, with the merchant's confirmation that they may use it. The family is custom_<name>; each style and weight once."}), h.upload)

	headers := huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
		c.SetHeader("Cache-Control", "private, no-store")
		c.SetHeader("Referrer-Policy", "no-referrer")
		next(c)
	}}
	devErrs := []int{http.StatusUnauthorized}
	huma.Register(api, huma.Operation{OperationID: "listDeveloperFonts", Method: http.MethodGet, Path: "/api/v1/developer/fonts", Tags: []string{"developer"}, Errors: devErrs, Middlewares: headers,
		Summary: "Search the font library for the local theme editor (theme.read grant)"}, func(ctx context.Context, in *developerSearchInput) (*pageOutput, error) {
		id, err := h.grant(ctx, in.Authorization)
		if err != nil {
			return nil, err
		}
		return h.search(ctx, id.StoreID, &searchInput{Query: in.Query, Category: in.Category, Cursor: in.Cursor})
	})
	huma.Register(api, huma.Operation{OperationID: "lookupDeveloperFonts", Method: http.MethodPost, Path: "/api/v1/developer/fonts/lookup", Tags: []string{"developer"}, Errors: devErrs, Middlewares: headers, MaxBodyBytes: 4096,
		Summary: "Describe saved font families for the local theme editor and preview (theme.read grant)"}, func(ctx context.Context, in *developerFamiliesInput) (*familiesOutput, error) {
		id, err := h.grant(ctx, in.Authorization)
		if err != nil {
			return nil, err
		}
		return h.lookup(ctx, id.StoreID, &lookupInput{Body: in.Body})
	})
	huma.Register(api, huma.Operation{OperationID: "developerFontFaces", Method: http.MethodPost, Path: "/api/v1/developer/fonts/faces", Tags: []string{"developer"}, Errors: devErrs, Middlewares: headers, MaxBodyBytes: 4096,
		Summary: "Font files of saved families, as the local preview renders them (theme.read grant)"}, func(ctx context.Context, in *developerFamiliesInput) (*facesOutput, error) {
		id, err := h.grant(ctx, in.Authorization)
		if err != nil {
			return nil, err
		}
		if err := validFamilies(in.Body.Families); err != nil {
			return nil, err
		}
		library, err := h.service.Library(ctx, id.StoreID, in.Body.Families)
		if err != nil {
			return nil, err
		}
		out := make([]protofonts.FontFamily, 0, len(library))
		for _, handle := range in.Body.Families {
			if family, ok := library[handle]; ok {
				out = append(out, family)
				delete(library, handle)
			}
		}
		return &facesOutput{Body: platformhttp.Data(out)}, nil
	})
}

func validFamilies(families []string) error {
	for _, f := range families {
		if !protofonts.FontFamilyName.MatchString(f) {
			return huma.Error422UnprocessableEntity("Font family handles use a-z, 0-9 and _")
		}
	}
	return nil
}

func (h *Handler) search(ctx context.Context, store uuid.UUID, in *searchInput) (*pageOutput, error) {
	offset, err := strconv.Atoi(in.Cursor)
	if in.Cursor != "" && (err != nil || offset < 0 || offset > maxSearchOffset) {
		return nil, huma.Error422UnprocessableEntity("Start the search again")
	}
	page, err := h.service.Search(ctx, store, in.Query, in.Category, offset)
	if err != nil {
		return nil, err
	}
	return &pageOutput{Body: platformhttp.Data(page)}, nil
}

func (h *Handler) lookup(ctx context.Context, store uuid.UUID, in *lookupInput) (*familiesOutput, error) {
	if err := validFamilies(in.Body.Families); err != nil {
		return nil, err
	}
	out, err := h.service.Lookup(ctx, store, in.Body.Families)
	if err != nil {
		return nil, err
	}
	return &familiesOutput{Body: platformhttp.Data(out)}, nil
}

func (h *Handler) upload(ctx context.Context, in *uploadInput) (*familyOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	form := in.RawBody.Data()
	body, err := io.ReadAll(io.LimitReader(form.File, domain.MaxFileBytes+1))
	if err != nil {
		return nil, huma.Error400BadRequest("Cannot read upload", err)
	}
	if len(body) > domain.MaxFileBytes {
		return nil, platformhttp.NewHumaError(http.StatusRequestEntityTooLarge, "upload_too_large", "Font files are limited to 2 MB")
	}
	out, err := h.service.Upload(ctx, actor, fonts.Upload{Name: form.Name, Weight: form.Weight, Style: form.Style, Body: body, Rights: form.Rights})
	if response := themeroutes.BudgetResponse(err); response != nil {
		return nil, response
	}
	switch {
	case errors.Is(err, fonts.ErrExists):
		return nil, platformhttp.NewHumaError(http.StatusConflict, "font_style_exists", "This font already has that style and weight")
	case errors.Is(err, fonts.ErrInvalid):
		return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "font_invalid", uploadProblem(form, err))
	case errors.Is(err, fonts.ErrQuota):
		return nil, platformhttp.NewHumaError(http.StatusConflict, "font_quota", "Your store has reached its font limit.")
	case err != nil:
		return nil, err
	}
	return &familyOutput{Body: platformhttp.Data(out)}, nil
}

func uploadProblem(form *uploadForm, err error) string {
	switch {
	case !form.Rights:
		return "Confirm that you have the right to use this font on your store"
	case strings.Contains(err.Error(), "WOFF"):
		return "The file is not a WOFF or WOFF2 font"
	case form.Weight%100 != 0:
		return "The weight is a multiple of 100 from 100 to 900"
	}
	return "Name the font with letters or digits"
}

func (h *Handler) grant(ctx context.Context, header string) (developer.Identity, error) {
	parts := strings.Fields(header)
	if len(parts) != 2 || parts[0] != "Bearer" {
		return developer.Identity{}, platformhttp.NewHumaError(http.StatusUnauthorized, "device_unauthorized", "Developer authorization required")
	}
	id, err := h.developer.Authorize(ctx, parts[1], "theme.read")
	if err != nil {
		return developer.Identity{}, platformhttp.NewHumaError(http.StatusUnauthorized, "device_unauthorized", "Developer authorization ended")
	}
	return id, nil
}
