package platformhttp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/danielgtaylor/huma/v2"
)

type HumaErrorEnvelope struct {
	ErrorBody ErrorBody `json:"error"`

	status int
}

func InstallHumaErrorEnvelope() {
	InstallHumaErrorEnvelopeWithLogger(nil)
}

func InstallHumaErrorEnvelopeWithLogger(logger *slog.Logger) {
	huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
		logHumaServerError(context.Background(), logger, status, message, errs...)
		return newHumaErrorEnvelope(status, message, errs...)
	}
	huma.NewErrorWithContext = func(ctx huma.Context, status int, message string, errs ...error) huma.StatusError {
		logHumaContextServerError(ctx, logger, status, message, errs...)
		response := newHumaErrorEnvelope(status, message, errs...)
		if status == http.StatusTooManyRequests && ctx != nil {
			if header := responseRetryHeader(ctx); header != "" {
				e := response.(*HumaErrorEnvelope)
				e.ErrorBody.Details = retryDetails(status, e.ErrorBody.Details, header)
			}
		}
		return response
	}
}

func newHumaErrorEnvelope(status int, message string, errs ...error) huma.StatusError {
	details := make([]ErrorDetail, 0, len(errs))
	for _, err := range errs {
		if err == nil {
			continue
		}
		if detailer, ok := err.(huma.ErrorDetailer); ok {
			detail := detailer.ErrorDetail()
			details = append(details, ErrorDetail{
				Field:   detail.Location,
				Message: detail.Message,
			})
			continue
		}
		// Plain errors behind a 5xx are internal (driver, provider); they are
		// logged, not returned.
		if status >= http.StatusInternalServerError {
			continue
		}
		details = append(details, ErrorDetail{Message: err.Error()})
	}

	return NewHumaError(status, StatusCodeName(status), message, details...)
}

func NewHumaError(status int, code string, message string, details ...ErrorDetail) huma.StatusError {
	return &HumaErrorEnvelope{
		ErrorBody: ErrorBody{
			Code:    code,
			Message: message,
			Details: retryDetails(status, details, ""),
		},
		status: status,
	}
}

func (e *HumaErrorEnvelope) Error() string {
	return e.ErrorBody.Message
}

func (e *HumaErrorEnvelope) GetStatus() int {
	return e.status
}

func (e *HumaErrorEnvelope) ContentType(contentType string) string {
	if contentType == "application/problem+json" {
		return "application/json"
	}
	return contentType
}

func HumaErrorTransformer(_ huma.Context, status string, value any) (any, error) {
	switch err := value.(type) {
	case *huma.ErrorModel:
		return errorEnvelopeFromHuma(status, err), nil
	case huma.ErrorModel:
		return errorEnvelopeFromHuma(status, &err), nil
	default:
		return value, nil
	}
}

func errorEnvelopeFromHuma(status string, model *huma.ErrorModel) ErrorEnvelope {
	codeStatus := model.Status
	if codeStatus == 0 {
		codeStatus, _ = strconv.Atoi(status)
	}

	message := model.Detail
	if message == "" {
		message = model.Title
	}
	if message == "" {
		message = http.StatusText(codeStatus)
	}

	details := make([]ErrorDetail, 0, len(model.Errors))
	for _, detail := range model.Errors {
		if detail == nil {
			continue
		}
		details = append(details, ErrorDetail{
			Field:   detail.Location,
			Message: detail.Message,
		})
	}

	return Error(StatusCodeName(codeStatus), message, retryDetails(codeStatus, details, "")...)
}

// StatusCodeName is the API code for a generic HTTP error.
func StatusCodeName(status int) string {
	text := http.StatusText(status)
	if text == "" {
		return "http_error"
	}
	return snake(text)
}

func logHumaContextServerError(ctx huma.Context, logger *slog.Logger, status int, message string, errs ...error) {
	if ctx == nil {
		logHumaServerError(context.Background(), logger, status, message, errs...)
		return
	}

	attrs := []any{
		"status", status,
		"message", message,
		"method", ctx.Method(),
		"path", ctx.URL().Path,
	}
	if op := ctx.Operation(); op != nil && op.OperationID != "" {
		attrs = append(attrs, "operation_id", op.OperationID)
	}
	if requestID := strings.TrimSpace(ctx.Header("X-Request-Id")); requestID != "" {
		attrs = append(attrs, "request_id", requestID)
	}
	logHumaServerErrorWithAttrs(ctx.Context(), logger, status, attrs, errs...)
}

func logHumaServerError(ctx context.Context, logger *slog.Logger, status int, message string, errs ...error) {
	logHumaServerErrorWithAttrs(ctx, logger, status, []any{
		"status", status,
		"message", message,
	}, errs...)
}

func logHumaServerErrorWithAttrs(ctx context.Context, logger *slog.Logger, status int, attrs []any, errs ...error) {
	if logger == nil || status < http.StatusInternalServerError {
		return
	}

	errorMessages := make([]string, 0, len(errs))
	for _, err := range errs {
		if err == nil {
			continue
		}
		errorMessages = append(errorMessages, err.Error())
	}
	if len(errorMessages) == 1 {
		attrs = append(attrs, "error", errorMessages[0])
	} else if len(errorMessages) > 1 {
		attrs = append(attrs, "errors", errorMessages)
	}
	logger.ErrorContext(ctx, "http server error response", attrs...)
}

func snake(value string) string {
	var builder strings.Builder
	lastUnderscore := false
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			builder.WriteRune(unicode.ToLower(r))
			lastUnderscore = false
			continue
		}
		if !lastUnderscore && builder.Len() > 0 {
			builder.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.TrimSuffix(builder.String(), "_")
}

// WriteEnvelope writes an error built with NewHumaError as is (its code and
// details), where huma.WriteErr would rebuild it from the status. It reports
// false, writing nothing, for any other error.
func WriteEnvelope(ctx huma.Context, err error) bool {
	var envelope *HumaErrorEnvelope
	if !errors.As(err, &envelope) {
		return false
	}
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(envelope.GetStatus())
	_ = json.NewEncoder(ctx.BodyWriter()).Encode(ErrorEnvelope{Error: envelope.ErrorBody})
	return true
}

// Response headers already set by the limiter are authoritative. Huma
// middleware may wrap the Chi adapter context.
func responseRetryHeader(ctx huma.Context) string {
	for {
		if w, ok := ctx.(interface {
			Unwrap() (*http.Request, http.ResponseWriter)
		}); ok {
			_, writer := w.Unwrap()
			return writer.Header().Get("Retry-After")
		}
		wrapper, ok := ctx.(interface{ Unwrap() huma.Context })
		if !ok {
			return ""
		}
		ctx = wrapper.Unwrap()
	}
}
