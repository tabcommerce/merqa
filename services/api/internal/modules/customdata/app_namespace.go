package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

type AppFieldInput struct {
	ExpectedRevision int64  `json:"expected_revision" minimum:"0"`
	Name             string `json:"name"`
	ValueType        string `json:"value_type"`
	IsList           bool   `json:"is_list"`
	MerchantEditable bool   `json:"merchant_editable"`
}
type AppField struct {
	OwnerType        string `json:"owner_type"`
	Key              string `json:"key"`
	Revision         int64  `json:"revision"`
	Name             string `json:"name"`
	ValueType        string `json:"value_type"`
	IsList           bool   `json:"is_list"`
	MerchantEditable bool   `json:"merchant_editable"`
}
type AppValues struct {
	Revision int64                      `json:"revision"`
	Values   map[string]json.RawMessage `json:"values"`
}

func appScope(kind string) (string, bool) {
	switch kind {
	case "shop":
		return "", true
	case "product", "variant":
		return "products.read", true
	case "order":
		return "orders.read", true
	case "customer":
		return "customers.read", true
	}
	return "", false
}

type namespaceGrant struct {
	name              string
	admitted, current []string
}

func (g namespaceGrant) canRead(kind string) bool {
	scope, known := appScope(kind)
	return known && (scope == "" || slices.Contains(g.admitted, scope) && slices.Contains(g.current, scope))
}

// Fence uninstall and scope changes for the duration of a document operation.
// Lock order is installation, then the native custom data graph.
func (s *Service) withNamespace(ctx context.Context, a integrations.Admission, kind string, values bool, fn func(pgx.Tx, *sqlc.Queries, namespaceGrant) error) error {
	if a.InstallationID == nil {
		return integrations.ErrScope
	}
	return pgx.BeginFunc(ctx, s.deps.Metaobjects.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		app, err := q.LockAppNamespace(ctx, sqlc.LockAppNamespaceParams{ID: *a.InstallationID, TokenID: a.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return integrations.ErrScope
		}
		if err != nil {
			return err
		}
		grant := namespaceGrant{app.MetafieldNamespace.String, a.Scopes, app.Scopes}
		_, known := appScope(kind)
		if kind != "" && (!known || values && !grant.canRead(kind)) {
			return integrations.ErrScope
		}
		if err = q.LockCustomDataGraph(ctx); err != nil {
			return err
		}
		return fn(tx, q, grant)
	})
}

func (s *Service) AppFields(ctx context.Context, a integrations.Admission) ([]AppField, error) {
	result := []AppField{}
	err := s.withNamespace(ctx, a, "", false, func(_ pgx.Tx, q *sqlc.Queries, _ namespaceGrant) error {
		rows, err := q.AppFields(ctx, pgtype.UUID{Bytes: *a.InstallationID, Valid: true})
		for _, f := range rows {
			result = append(result, AppField{f.OwnerType, f.Key, f.Revision, f.Name, f.ValueType, f.IsList, f.MerchantEditable})
		}
		return err
	})
	return result, err
}

func (s *Service) SetAppField(ctx context.Context, a integrations.Admission, kind, key string, f AppFieldInput, remove bool) (AppField, error) {
	field := AppField{kind, key, 0, f.Name, f.ValueType, f.IsList, f.MerchantEditable}
	err := s.withNamespace(ctx, a, kind, false, func(tx pgx.Tx, q *sqlc.Queries, grant namespaceGrant) error {
		ns := grant.name
		id := *a.InstallationID
		if remove {
			_, err := q.DeleteAppField(ctx, sqlc.DeleteAppFieldParams{Installation: id, OwnerType: kind, Key: key, Revision: f.ExpectedRevision})
			if err != nil {
				return err
			}
			credit, err := q.ClearAppValues(ctx, sqlc.ClearAppValuesParams{Ns: ns, OwnerType: kind, Field: key})
			if err != nil {
				return err
			}
			return s.deps.Metaobjects.Usage(ctx, tx, 0, -credit)
		}
		typ, ref := strings.CutSuffix(f.ValueType, "_reference")
		if !validName(f.Name) || !identifier.MatchString(key) || key == "system" || !(appCatalogValue(kind, f.ValueType, f.IsList) || f.ValueType == "single_line_text_field" && !f.IsList || kind != "customer" && ref && referableKind(typ)) {
			return ErrInvalidEntry
		}
		var err error
		if f.ExpectedRevision == 0 {
			rows, e := q.AppFields(ctx, pgtype.UUID{Bytes: id, Valid: true})
			if e != nil {
				return e
			}
			if len(rows) >= 50 {
				return ErrQuota
			}
			field.Revision, err = q.CreateAppField(ctx, sqlc.CreateAppFieldParams{Installation: id, Namespace: ns, OwnerType: kind, Key: key, Name: f.Name, ValueType: f.ValueType, IsList: f.IsList, MerchantEditable: f.MerchantEditable})
		} else {
			field.Revision, err = q.UpdateAppField(ctx, sqlc.UpdateAppFieldParams{Installation: id, OwnerType: kind, Key: key, Revision: f.ExpectedRevision, Name: f.Name, ValueType: f.ValueType, IsList: f.IsList, MerchantEditable: f.MerchantEditable})
		}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrEditConflict
	}
	return field, err
}

func (s *Service) AppDocument(ctx context.Context, a integrations.Admission, kind string, id int64, patch *CDMetafieldsPatchRequest) (AppValues, error) {
	var result AppValues
	err := s.withNamespace(ctx, a, kind, true, func(tx pgx.Tx, q *sqlc.Queries, grant namespaceGrant) error {
		ns := grant.name
		w := s.deps.Metaobjects
		var doc CDMetafieldsGetResult
		var err error
		if patch == nil {
			doc, err = w.nativeDocument(ctx, q, sqlc.NativeCustomDocumentParams{OwnerType: kind, OwnerID: number(id), SourceID: nativesource.ID(a.StoreID)}, true)
		} else {
			if len(patch.Operations) == 0 || len(patch.Operations) > 100 {
				return ErrInvalidEntry
			}
			for i, op := range patch.Operations {
				if op.Namespace != nil {
					return ErrInvalidEntry
				}
				patch.Operations[i].Namespace = &ns
			}
			_, err = w.patchDocument(ctx, tx, q, a.StoreID, kind, number(id), *patch, grant, &doc)
		}
		if err != nil {
			return err
		}
		result = AppValues{decimal(doc.Revision), doc.Values[ns]}
		if result.Values == nil {
			result.Values = map[string]json.RawMessage{}
		}
		return nil
	})
	return result, err
}

// App-owned definitions retain the narrower app contract.
func appCatalogValue(kind, typ string, list bool) bool {
	return catalogField(kind) && (typ == "single_line_text_field" || !list && (typ == "number_integer" || typ == "number_decimal" || typ == "boolean" || kind == "product" && typ == "date"))
}
