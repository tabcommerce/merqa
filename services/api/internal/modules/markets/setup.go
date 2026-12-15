package markets

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ApplySetup updates the primary market through the ordinary Markets rules.
// Its caller owns the same transaction as the store settings write.
func ApplySetup(ctx context.Context, q *sqlc.Queries, id uuid.UUID, languages []string, country, previousCountry string) error {
	sh, err := readShop(ctx, q)
	if err != nil {
		return err
	}
	doc, err := q.GetStoreMarkets(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		if len(languages) > 0 {
			sh.Locale = languages[0]
		}
		rows, err := seedRows(sh, id, languages, nil)
		if err != nil {
			return err
		}
		n, err := q.SeedStoreMarkets(ctx, sqlc.SeedStoreMarketsParams{Markets: rows, Fx: emptyObject})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		_, err = q.BumpStoreRuntime(ctx)
		return err
	}
	if err != nil {
		return err
	}
	// Runtime precedes the markets row in the shipping and Markets lock order.
	if _, err = q.BumpStoreRuntime(ctx); err != nil {
		return err
	}
	rows, err := sh.stored(doc.Markets)
	if err != nil {
		return err
	}
	rows = resolve(rows)
	for i, m := range rows {
		if m.Primary {
			if len(languages) > 0 {
				rows[i].Languages = languages
			}
			if len(rows[i].Languages) > 0 && sh.Country != "" && (m.Name == "Primary" || (len(m.Languages) > 0 && m.Name == localizedCountry(previousCountry, m.Languages[0])) || m.Name == countryName(previousCountry)) {
				rows[i].Name = localizedCountry(sh.Country, rows[i].Languages[0])
			}
			if country != "" {
				countries := slices.DeleteFunc(m.Countries, func(c string) bool { return c == previousCountry || c == country })
				rows[i].Countries = append([]string{country}, countries...)
			}
		} else if country != "" && m.ID == "international" && !m.Active && m.shippingOnly() {
			rows[i].Countries = slices.DeleteFunc(m.Countries, func(c string) bool { return c == country })
		}
	}
	proposed, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	checked, _, err := sh.checked(proposed, doc.Markets, object(doc.Fx))
	if err != nil {
		return err
	}
	raw, err := json.Marshal(checked)
	if err != nil {
		return err
	}
	_, err = q.SaveStoreMarkets(ctx, sqlc.SaveStoreMarketsParams{Markets: raw, Fx: doc.Fx, ExpectedVersion: doc.Version})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	return err
}
