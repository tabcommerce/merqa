package audit

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

// Pick up literal actions at their production write sites, including transactional
// writers that use SQLc directly.
func literalAuditActions(t *testing.T) map[string]bool {
	t.Helper()
	actions := map[string]bool{}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			sel, ok := lit.Type.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || !(pkg.Name == "audit" && sel.Sel.Name == "Write" || sel.Sel.Name == "InsertAuditEventParams") {
				return true
			}
			for _, el := range lit.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || key.Name != "Action" {
					continue
				}
				if value, ok := kv.Value.(*ast.BasicLit); ok {
					action, err := strconv.Unquote(value.Value)
					if err != nil {
						t.Fatal(err)
					}
					actions[action] = true
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

func TestAuditActionsPersist(t *testing.T) {
	actions := literalAuditActions(t)
	// Other writers receive the operation from their caller or route.
	for resource, verbs := range map[string]string{
		"articles":          "create update delete",
		"blogs":             "create update delete",
		"pages":             "create update delete",
		"brands":            "create update delete",
		"collections":       "create update delete",
		"tags":              "create update delete",
		"menus":             "create update",
		"media":             "save test",
		"product":           "create update",
		"commerce":          "general checkout taxes inventory privacy policies payments storefront brand",
		"custom_data":       "definitions_create definitions_update definitions_delete fields_create fields_update fields_reindex fields_delete entries_create entries_update entries_delete metafields_patch contexts_patch",
		"checkout_recovery": "issue_link revoke_link dismiss",
		"shipping":          "save_option delete_option reorder_options set_policy",
		"integration":       "create update rotate revoke delete",
		"webhook":           "command test retry deliver",
		"storefront_urls":   "save redirect update delete import",
		"review":            "approve hold spam trash reply edit_reply delete_reply remove_media",
		"import_session":    "opened source_connected preview_started write_started write_cancelled ended",
		"site_verification": "add remove",
		"team":              "invited accepted revoked updated suspended reactivated removed role_created role_updated role_deleted",
		"store":             "disconnected",
	} {
		for _, verb := range strings.Fields(verbs) {
			actions[resource+"."+verb] = true
		}
	}
	for resource, operations := range map[string]string{
		"order":     "cancel review mark-paid deposit-receive deposit-return recheck edit return-authorize return-receive return-exchange return-close invoice",
		"inventory": "location.save stock.allocate stock.count document.create document.transition",
	} {
		for _, operation := range strings.Fields(operations) {
			actions[OperationAction(resource, operation)] = true
		}
	}
	db := pgtest.Pool(t)
	for action := range actions {
		t.Run(action, func(t *testing.T) {
			var failures bytes.Buffer
			log := New(Deps{DB: db, Logger: slog.New(slog.NewTextHandler(&failures, nil))})
			log.Record(t.Context(), Actor{}, Write{Action: action, ResourceType: "test", ResourceID: "1"}, nil)
			if failures.Len() != 0 {
				t.Fatal(failures.String())
			}
			var count int
			if err := db.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action=$1 AND resource_type='test' AND resource_id='1'`, action).Scan(&count); err != nil || count != 1 {
				t.Fatalf("persisted rows = %d, error = %v", count, err)
			}
		})
	}
}
