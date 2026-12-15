// Package analytics reads the store's commerce report and first-party aggregate reports from PostgreSQL.
package analytics

import (
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
)

type Deps struct {
	DB    *pgxpool.Pool
	Audit *audit.Log
	// Now is the instant a report describes; time.Now when nil.
	Now func() time.Time
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

func (s *Service) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}
