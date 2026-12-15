package wake

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Deadline reads the nullable minimum of a durable due column.
func Deadline(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, query string, args ...any) (time.Time, error) {
	var due *time.Time
	err := db.QueryRow(ctx, query, args...).Scan(&due)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil || due == nil {
		return time.Time{}, err
	}
	return *due, nil
}

// DueTime converts a SQLc nullable deadline or an empty result into timer input.
func DueTime(due pgtype.Timestamptz, err error) (time.Time, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	return due.Time, err
}

// AfterWrite emits a coalesced hint when a potentially mutating request finishes.
func (s *Scheduler) AfterWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			s.Notify()
		}
	})
}
