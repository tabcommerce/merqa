package team

import (
	"testing"

	"tabcommerce.io/api/internal/http/routes"
)

func TestStoreIndependentOperationsHaveExplicitAccess(t *testing.T) {
	check := func(id string) {
		switch routes.OperationAccess(id) {
		case routes.Public, routes.RequireSession:
		default:
			t.Errorf("%s has no store permission but requires a store", id)
		}
	}
	for id, permission := range operationPermissions {
		if permission == "" {
			check(id)
		}
	}
}
