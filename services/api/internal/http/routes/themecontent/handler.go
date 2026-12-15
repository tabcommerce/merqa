package themecontent

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"net/http"
	"tabcommerce.io/api/internal/http/identity"
	themeroutes "tabcommerce.io/api/internal/http/routes/themes"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ themes *themes.Service }

func NewHandler(s *themes.Service) *Handler { return &Handler{themes: s} }
func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getThemeContent", Method: http.MethodGet, Path: "/api/v1/themes/{theme_id}/content",
		Summary:     "Theme text settings and their translation into a language",
		Description: "Every text setting of the theme's JSON templates and section groups (headings, announcements) with the translation stored in config/content.<locale>.json.",
		Tags:        []string{"themes", "translations"}, Errors: []int{http.StatusNotFound},
	}, h.content)
	huma.Register(api, themeroutes.WithWriteBudget(api, huma.Operation{
		OperationID: "saveThemeContent", Method: http.MethodPut, Path: "/api/v1/themes/{theme_id}/content",
		Summary:     "Set or clear theme text translations",
		Description: "Writes config/content.<locale>.json like a theme file save: a changed source_digest or stale expected_version fails with 409 theme_file_conflict; unknown or non-text settings fail with 422 theme_invalid. Saving the live theme publishes immediately.",
		Tags:        []string{"themes", "translations"}, Errors: []int{http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}), h.saveContent)

}

type contentInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Locale  string    `query:"locale" required:"true" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$" doc:"A market language other than the site language"`
}
type saveContentInput struct {
	ThemeID uuid.UUID `path:"theme_id"`
	Body    struct {
		Locale          string         `json:"locale" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$"`
		ExpectedVersion string         `json:"expected_version" maxLength:"64" doc:"The version last read; empty before the language has any translation"`
		Values          []ContentValue `json:"values" minItems:"1" maxItems:"200"`
	}
}
type contentOutput struct {
	Body platformhttp.Envelope[ThemeContent]
}

func (h *Handler) content(ctx context.Context, in *contentInput) (*contentOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.themes.Content(ctx, store, in.ThemeID, in.Locale)
	if err != nil {
		return nil, themeroutes.MapError(err)
	}
	return &contentOutput{Body: platformhttp.Data(contentDTO(out))}, nil
}

func (h *Handler) saveContent(ctx context.Context, in *saveContentInput) (*contentOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.themes.SaveContent(themes.WithActor(ctx, actor.UserID), store, in.ThemeID, in.Body.Locale, in.Body.ExpectedVersion, contentValues(in.Body.Values))
	if err != nil {
		return nil, themeroutes.MapError(err)
	}
	return &contentOutput{Body: platformhttp.Data(contentDTO(out))}, nil
}
