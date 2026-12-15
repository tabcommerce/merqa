package checkout

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/products"
)

// CreateStockedProduct exercises the same command that receives the admin product form.
func CreateStockedProduct(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, name, price string, qty int) (int64, error) {
	service := products.New(products.Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	status := "publish"
	p, err := service.Create(ctx, audit.Actor{StoreID: store}, products.ProductInput{Name: &name, RegularPrice: &price, StockQuantity: &qty, Status: &status})
	return p.ID, err
}
