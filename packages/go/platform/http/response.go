package platformhttp

import (
	"encoding/json"
	"github.com/danielgtaylor/huma/v2"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
)

// REST 响应外形见 packages/contracts/openapi/response-format.md。

type Envelope[T any] struct {
	Data T `json:"data"`
}

// OptionalData is a successful lookup that may have no current record.
type OptionalData[T any] struct {
	Data *T `json:"data"`
}

func (OptionalData[T]) Schema(r huma.Registry) *huma.Schema {
	value := r.Schema(reflect.TypeFor[T](), true, "")
	return &huma.Schema{Type: "object", Required: []string{"data"}, Properties: map[string]*huma.Schema{
		"data": {AnyOf: []*huma.Schema{value, {Type: "null"}}},
	}}
}

type Connection[T any] struct {
	Nodes    []T      `json:"nodes"`
	PageInfo PageInfo `json:"page_info"`
}

type PageInfo struct {
	HasNextPage     bool   `json:"has_next_page"`
	HasPreviousPage bool   `json:"has_previous_page"`
	StartCursor     string `json:"start_cursor"`
	EndCursor       string `json:"end_cursor"`
	// TotalCount is set by sources that know it (Woo list routes).
	TotalCount *int `json:"total_count,omitempty"`
	// TotalCountMore says more rows match than TotalCount: the source stopped counting there.
	TotalCountMore bool `json:"total_count_more,omitempty"`
}

type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

type ErrorBody struct {
	Code      string        `json:"code"`
	Message   string        `json:"message"`
	Details   []ErrorDetail `json:"details,omitempty"`
	RequestID string        `json:"request_id,omitempty"`
}

type ErrorDetail struct {
	Field   string         `json:"field,omitempty"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func Data[T any](value T) Envelope[T] {
	return Envelope[T]{Data: value}
}

func List[T any](nodes []T, pageInfo PageInfo) Envelope[Connection[T]] {
	return Data(Connection[T]{Nodes: nodes, PageInfo: pageInfo})
}

func Error(code string, message string, details ...ErrorDetail) ErrorEnvelope {
	return ErrorEnvelope{Error: ErrorBody{Code: code, Message: message, Details: details}}
}

// WriteError writes the error envelope from plain net/http code (middleware
// that runs before Huma).
func WriteError(w http.ResponseWriter, status int, code string, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Error(code, message, retryDetails(status, nil, w.Header().Get("Retry-After"))...))
}

// When the limiter has no exact reset time, recommend waiting one minute.
// Preserve an upstream interval or a more precise Retry-After response header.
func retryDetails(status int, details []ErrorDetail, header string) []ErrorDetail {
	if status != http.StatusTooManyRequests {
		return details
	}
	wait, _ := strconv.Atoi(header)
	for i, d := range details {
		if _, ok := d.Details["retry_after"]; ok {
			if wait <= 0 {
				return details
			}
			details = slices.Clone(details)
			details[i].Details = maps.Clone(d.Details)
			details[i].Details["retry_after"] = wait
			return details
		}
	}
	if wait <= 0 {
		wait = 60
	}
	return append(slices.Clone(details), ErrorDetail{Message: "Wait before retrying.", Details: map[string]any{"retry_after": wait}})
}
