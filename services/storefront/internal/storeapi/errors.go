package storeapi

import (
	"fmt"
	"net/http"

	"github.com/google/uuid"
)

// Error is a refusal a route answers as it is: Status and Code are the public ones.
type Error struct {
	Status     int
	Code       string
	Message    string
	Errors     []FieldError
	Reason     string
	Field      string
	RetryAfter string
}

type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("storefront %d %s: %s", e.Status, e.Code, e.Message)
}

// Unavailable is the answer of an operation this store does not offer.
func Unavailable() error {
	return &Error{Status: http.StatusServiceUnavailable, Code: "storefront_operation_unavailable", Message: "Operation unavailable"}
}

// NotFound is the answer for a resource that does not exist or is not the caller's to see.
func NotFound(message string) error {
	return &Error{Status: http.StatusNotFound, Code: "not_found", Message: message}
}

// Shopper is who a request came from, for rate limits and challenges.
type Shopper struct {
	IP        string
	UserAgent string
	Challenge string
}

// Store names the store a request is for.
type Store struct{ StoreID uuid.UUID }
