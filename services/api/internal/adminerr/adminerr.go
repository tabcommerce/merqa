// Package adminerr holds the errors and list results the Admin's native modules hand to the HTTP layer:
// a refusal with a status and code, a stale-version conflict, a stock quantity that moved, and a write whose
// outcome nobody knows. They carry no transport: a module that reads and writes PostgreSQL returns them
// without importing a Woo or Bridge client. integrations/woo aliases them, so the modules that still call a
// store's Woo return the same types and http/wooerr maps both.
package adminerr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrUnreachable: the outcome of a write is unknown, so it is not retried blindly.
var ErrUnreachable = errors.New("the WooCommerce site did not answer")

// Error is a refusal: an HTTP status, a stable code and a message a merchant can read.
type Error struct {
	Status  int
	Code    string
	Message string
	Path    string
	Data    map[string]any
}

func (e *Error) Error() string { return fmt.Sprintf("woo %d %s: %s", e.Status, e.Code, e.Message) }

// ConflictError: the document changed since the caller read its version; nothing was written.
type ConflictError struct{ CurrentVersion string }

func (e *ConflictError) Error() string {
	return "this was changed elsewhere since you loaded it"
}

// InventoryChangedError: the stock quantity changed since the caller read it (a sale, another
// adjustment); nothing was written. Current is the quantity now.
type InventoryChangedError struct {
	Current int
}

func (e *InventoryChangedError) Error() string {
	return "the quantity changed since you loaded it"
}

// Result is what a list read answers besides its rows.
type Result struct {
	// Total and TotalPages are the list's paging totals.
	Total      int
	TotalPages int
	// Data is the raw body; Before the object before a replace or delete.
	Data   json.RawMessage
	Before json.RawMessage
}

// ID formats a numeric id for a route or an audit row.
func ID(id int64) string { return strconv.FormatInt(id, 10) }

// Outcome says what a failed write means for the write: a 5xx or a claim still held (merqa_in_progress)
// leaves it unknown, which is ErrUnreachable; every other error is returned as is.
func Outcome(err error) error {
	var we *Error
	if !errors.As(err, &we) {
		return err
	}
	if we.Status >= 500 {
		return fmt.Errorf("%w: the store answered %d", ErrUnreachable, we.Status)
	}
	if we.Code == "merqa_in_progress" {
		return errors.Join(ErrUnreachable, err)
	}
	return err
}

// OutcomeUnknown says whether a failed write may still have been applied: nothing answered, the request
// was cut off, or a server error that is not a refusal came back. Callers record such an outcome as unknown
// and resolve it by reading again.
func OutcomeUnknown(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUnreachable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var we *Error
	return errors.As(err, &we) && we.Status >= 500 && !strings.HasPrefix(we.Code, "merqa_")
}
