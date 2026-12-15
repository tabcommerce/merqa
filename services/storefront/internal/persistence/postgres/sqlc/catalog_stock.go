package sqlc

import "tabcommerce.io/domain/commerce/catalogstock"

func (q *Queries) CatalogStock() *catalogstock.Queries { return catalogstock.New(q.db) }
