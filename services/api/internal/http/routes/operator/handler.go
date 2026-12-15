package operator

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	fontsmodule "tabcommerce.io/api/internal/modules/fonts"
	module "tabcommerce.io/api/internal/modules/operator"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domainfonts "tabcommerce.io/domain/fonts"
	platformhttp "tabcommerce.io/platform/http"
)

const Prefix = "/api/ops/v1"

type Handler struct {
	Fonts *fontsmodule.Service
	// FontSource is where a platform font is imported from.
	FontSource domainfonts.Fontsource
	DB         sqlc.DBTX
	// Token is OPERATOR_TOKEN; empty closes every operator operation.
	Token string
}

type actorKey struct{}

// Router is the operator API's handler, mounted at Prefix's parent.
func (h *Handler) Router(config huma.Config) http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			ctx := module.TrackRefusal(req.Context())
			if token, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer "); ok && h.holdsToken(token) {
				actor, err := module.Instance(ctx, h.DB)
				if err != nil {
					slog.ErrorContext(ctx, "failed to resolve the instance operator", "error", err)
					http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					return
				}
				ctx = context.WithValue(ctx, actorKey{}, actor)
			}
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	config.Transformers = append(config.Transformers, h.auditRefusedWrite)
	h.Register(humachi.New(r, config))
	return r
}

func (h *Handler) holdsToken(token string) bool {
	if h.Token == "" || h.DB == nil {
		return false
	}
	a, b := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(h.Token))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// ready is the operator behind the request.
func ready(ctx context.Context) (module.Actor, error) {
	actor, ok := ctx.Value(actorKey{}).(module.Actor)
	if !ok {
		return module.Actor{}, fail(module.ErrUnauthorized)
	}
	return actor, nil
}

func fail(err error) error {
	if errors.Is(err, fontsmodule.ErrExists) {
		return platformhttp.NewHumaError(http.StatusConflict, "font_exists", "This font is already in the library from another release")
	}
	for _, m := range []struct {
		target  error
		status  int
		code    string
		message string
	}{
		{module.ErrUnauthorized, 401, "operator_unauthorized", "Send the instance operator token"},
		{module.ErrForbidden, 403, "forbidden", "Operation forbidden"},
		{module.ErrReason, 422, "reason_required", "Give a reason (it goes in the audit log)"},
	} {
		if errors.Is(err, m.target) {
			return platformhttp.NewHumaError(m.status, m.code, m.message)
		}
	}
	return err
}

type out[T any] struct{ Body platformhttp.Envelope[T] }

func data[T any](v T, err error) (*out[T], error) {
	if err != nil {
		return nil, fail(err)
	}
	return &out[T]{Body: platformhttp.Data(v)}, nil
}

func (h *Handler) Register(api huma.API) {
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: Prefix + path, Tags: []string{"fonts"}, Errors: []int{401, 403, 409, 422}}
	}
	huma.Register(api, op("operatorListFonts", http.MethodGet, "/fonts"), func(ctx context.Context, in *struct {
		Q string `query:"q" maxLength:"100"`
	}) (*out[[]fontsmodule.PlatformFamily], error) {
		if _, err := ready(ctx); err != nil {
			return nil, err
		}
		return data(h.Fonts.Platform(ctx, in.Q))
	})
	huma.Register(api, op("operatorImportFont", http.MethodPost, "/fonts/import"), func(ctx context.Context, in *struct {
		Body struct {
			ID string `json:"id" pattern:"^[a-z0-9][a-z0-9-]{0,62}$"`
		}
	}) (*out[string], error) {
		actor, err := ready(ctx)
		if err != nil {
			return nil, err
		}
		if err := module.Require(actor, false, ""); err != nil {
			return nil, fail(err)
		}
		status, err := h.Fonts.ImportFrom(ctx, h.FontSource, in.Body.ID)
		h.record(ctx, actor, "font.import", "font", in.Body.ID, "", err)
		return data(status, err)
	})
	huma.Register(api, op("operatorSetFontStatus", http.MethodPost, "/fonts/{handle}/status"), func(ctx context.Context, in *struct {
		Handle string `path:"handle" pattern:"^[a-z0-9][a-z0-9_]{0,62}$"`
		Body   struct {
			Status string `json:"status" enum:"active,retired"`
			Reason string `json:"reason" maxLength:"500"`
		}
	}) (*out[bool], error) {
		actor, err := ready(ctx)
		if err != nil {
			return nil, err
		}
		if err := module.Require(actor, in.Body.Status == "retired", in.Body.Reason); err != nil {
			return nil, fail(err)
		}
		_, err = h.Fonts.SetStatus(ctx, in.Handle, in.Body.Status)
		action := "font.activate"
		if in.Body.Status == "retired" {
			action = "font.retire"
		}
		h.record(ctx, actor, action, "font", in.Handle, in.Body.Reason, err)
		return data(true, err)
	})
}

// record leaves the audit row of a write whose module keeps none of its own.
func (h *Handler) record(ctx context.Context, actor module.Actor, action, kind, id, reason string, outcome error) {
	if err := module.Audit(ctx, h.DB, actor, action, kind, id, reason, outcome); err != nil {
		slog.ErrorContext(ctx, "failed to record an operator write", "action", action, "error", err)
	}
}

// auditRefusedWrite records a refused operator write that the operation did not record itself.
func (h *Handler) auditRefusedWrite(ctx huma.Context, _ string, value any) (any, error) {
	response, ok := value.(*platformhttp.HumaErrorEnvelope)
	if !ok || response.GetStatus() < 400 || ctx.Method() == http.MethodGet {
		return value, nil
	}
	actor, ok := ctx.Context().Value(actorKey{}).(module.Actor)
	if !ok || module.RefusalRecorded(ctx.Context()) {
		return value, nil
	}
	op := ctx.Operation()
	var words strings.Builder
	words.WriteString("operator.")
	for i, r := range strings.TrimPrefix(op.OperationID, "operator") {
		if i > 0 && unicode.IsUpper(r) {
			words.WriteByte('_')
		}
		words.WriteRune(unicode.ToLower(r))
	}
	action := words.String()
	if err := module.Audit(ctx.Context(), h.DB, actor, action, "operation", ctx.Param("handle"), "", errors.New(response.ErrorBody.Code)); err != nil {
		slog.ErrorContext(ctx.Context(), "failed to record a refused operator write", "operation", op.OperationID, "error", err)
	}
	return value, nil
}
