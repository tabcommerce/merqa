package riverqueue

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/sealedbox"
)

// WooImportPage names a single revision. Old deliveries are harmless after the page commits.
type WooImportPage struct {
	Store    uuid.UUID `json:"store"`
	Session  uuid.UUID `json:"session"`
	Job      uuid.UUID `json:"job"`
	Revision int64     `json:"revision"`
}

func (WooImportPage) Kind() string { return "woo_import_page" }

// WooImportRunner binds the native writer to the worker process and its existing database pool.
type WooImportRunner func(*pgxpool.Pool, *sealedbox.PrivateKey, bool) func(context.Context, WooImportPage) error
