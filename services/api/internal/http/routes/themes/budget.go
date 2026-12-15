package themes

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

// WithWriteBudget describes the shared daily limit on routes that stage private theme objects.
func WithWriteBudget(api huma.API, op huma.Operation) huma.Operation {
	if op.Responses == nil {
		op.Responses = map[string]*huma.Response{}
	}
	// Huma replaces responses listed in Errors with the generic error schema.
	op.Errors = slices.DeleteFunc(slices.Clone(op.Errors), func(code int) bool { return code == 429 })
	op.Responses["429"] = &huma.Response{
		Description: "Too many requests. For theme_object_write_limit, retry after the next UTC midnight.",
		Headers:     map[string]*huma.Param{"Retry-After": {Description: "Seconds until the next UTC day when the store's theme object write budget is exhausted.", Schema: &huma.Schema{Type: "integer"}}},
		Content:     map[string]*huma.MediaType{"application/json": {Schema: api.OpenAPI().Components.Schemas.Schema(reflect.TypeOf(huma.NewError(429, "")).Elem(), true, "")}},
	}
	return op
}

func BudgetResponse(err error) error {
	var budget *themes.WriteBudgetError
	if !errors.As(err, &budget) {
		return nil
	}
	response := platformhttp.NewHumaError(429, "theme_object_write_limit", budget.Error(), platformhttp.ErrorDetail{Message: "Wait until the next UTC day.", Details: map[string]any{"retry_after": budget.RetryAfter}})
	return huma.ErrorWithHeaders(response, http.Header{"Retry-After": {strconv.Itoa(int(budget.RetryAfter))}})
}
