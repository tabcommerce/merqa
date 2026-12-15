package team

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCustomRoleSelection(t *testing.T) {
	base := []string{"products.read", "content.read", "files.read", "themes.read", "definitions.read", "resources.read", "shop.read", "team.access"}
	for _, tc := range []struct {
		name     string
		selected []string
		want     []string // beyond the base set
	}{
		{"nothing selected is the base set", nil, nil},
		{"view markets", []string{"markets.read"}, []string{"markets.read"}},
		{"orders only", []string{"orders.read"}, []string{"orders.read"}},
		{"refund with its chain", []string{"orders.refund", "orders.read", "orders.write"}, []string{"orders.read", "orders.write", "orders.refund"}},
		{"view discounts without changing them", []string{"discounts.read"}, []string{"discounts.read"}},
		{"discounts include reading them", []string{"discounts.write"}, []string{"discounts.read", "discounts.write"}},
		{"markets include reading them", []string{"markets.write"}, []string{"markets.read", "markets.write"}},
		{"translating includes reading markets, not changing them", []string{"translations.write"}, []string{"markets.read", "translations.write"}},
		{"repeated keys count once", []string{"analytics.read", "analytics.read"}, []string{"analytics.read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CustomPermissions(tc.selected)
			if err != nil {
				t.Fatal(err)
			}
			want := append(slices.Clone(base), tc.want...)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("permissions\n got %v\nwant %v", got, want)
			}
		})
	}
	for _, selected := range [][]string{
		{"settings.manage"}, {"team.manage"}, {"billing.manage"}, {"integrations.manage"}, {"*"},
		{"invented.permission"}, {""},
		{"products.read"}, // base permissions are not selectable
		{"orders.write"},  // requires orders.read
		{"orders.refund", "orders.read"},
		{"products.delete"},
		{"customers.write"},
	} {
		if _, err := CustomPermissions(selected); !errors.Is(err, ErrInvalidPermissions) {
			t.Errorf("selection %v: %v, want ErrInvalidPermissions", selected, err)
		}
		if _, err := Selection(selected); !errors.Is(err, ErrInvalidPermissions) {
			t.Errorf("normalizing %v: %v, want ErrInvalidPermissions", selected, err)
		}
	}
	normal, err := Selection([]string{"orders.write", "analytics.read", "orders.read", "orders.read"})
	if err != nil || !slices.Equal(normal, []string{"analytics.read", "orders.read", "orders.write"}) {
		t.Fatalf("stored selection is sorted and unique: %v %v", normal, err)
	}
	if empty, err := Selection(nil); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty selection is an empty list, not null: %#v %v", empty, err)
	}

	write, _ := selectable("discounts.write")
	if !slices.Contains(write.Requires, "discounts.read") {
		t.Fatal("role editor cannot show the view permission that Manage discounts implies")
	}
	selection, err := Selection([]string{"discounts.write"})
	if err != nil || !slices.Equal(selection, []string{"discounts.read", "discounts.write"}) {
		t.Fatalf("discount writer selection %v: %v", selection, err)
	}

	// The catalogue only offers permissions that some operation requires, never an
	// owner-only one, and requirements name other selectable permissions.
	enforced := map[string]bool{}
	for _, permission := range operationPermissions {
		enforced[permission] = true
	}
	for _, family := range []string{"content", "products", "files", "customers", "orders"} {
		enforced[family+".read"], enforced[family+".write"] = true, true
	}
	keys := map[string]bool{}
	for _, p := range Catalogue() {
		keys[p.Key] = true
	}
	for _, p := range Catalogue() {
		if !enforced[p.Key] {
			t.Errorf("%s is selectable but no operation requires it", p.Key)
		}
		if slices.Contains([]string{"settings.manage", "team.manage", "billing.manage", "integrations.manage"}, p.Key) || slices.Contains(base, p.Key) {
			t.Errorf("%s must not be selectable", p.Key)
		}
		for _, r := range p.Requires {
			if !keys[r] {
				t.Errorf("%s requires %s, which is not selectable", p.Key, r)
			}
		}
	}
}

func TestBuiltinRolesAreSelections(t *testing.T) {
	roles := BuiltinRoles()
	if len(roles) != len(roleCapabilities) {
		t.Fatalf("built-in roles: %d listed, %d defined", len(roles), len(roleCapabilities))
	}
	for i, want := range []string{"staff", "marketer", "designer", "developer"} {
		if roles[i].Key != want {
			t.Fatalf("built-in role order: %v", roles)
		}
	}
	for _, role := range roles {
		fromRole, err := Permissions(role.Key, nil)
		if err != nil {
			t.Fatal(err)
		}
		fromSelection, err := CustomPermissions(role.Permissions)
		if err != nil {
			t.Fatalf("%s is not expressible as a selection: %v", role.Key, err)
		}
		if !slices.Equal(fromRole, fromSelection) {
			t.Errorf("%s\n role      %v\n selection %v", role.Key, fromRole, fromSelection)
		}
		if role.Name == "" {
			t.Errorf("%s has no display name", role.Key)
		}
	}
	if EmployeeRole("custom") || EmployeeRole("owner") {
		t.Fatal("custom and owner are not built-in employee roles")
	}
	if _, err := Permissions("custom", nil); err == nil {
		t.Fatal("a custom role has no permissions without its selection")
	}
}

func TestRoleManagementIsOwnerOnly(t *testing.T) {
	for _, operation := range []string{"listTeamRoles", "createTeamRole", "updateTeamRole", "deleteTeamRole"} {
		permission, known := Required(operation, "", "")
		if !known || permission != "team.manage" {
			t.Errorf("%s: %q %v", operation, permission, known)
		}
	}
	all := make([]string, 0, len(Catalogue()))
	for _, p := range Catalogue() {
		all = append(all, p.Key)
	}
	everything, err := CustomPermissions(all)
	if err != nil {
		t.Fatal(err)
	}
	for _, denied := range []string{"team.manage", "settings.manage", "billing.manage", "integrations.manage", "*"} {
		if slices.Contains(everything, denied) {
			t.Errorf("a role with every selectable permission holds %s", denied)
		}
	}
}

func TestReadOnlyTemplatePermissions(t *testing.T) {
	var selection []string
	for _, p := range Catalogue() {
		if strings.HasSuffix(p.Key, ".read") {
			selection = append(selection, p.Key)
		}
	}
	grants, err := CustomPermissions(selection)
	if err != nil || !slices.Contains(grants, "markets.read") {
		t.Fatal(grants, err)
	}
	for _, p := range grants {
		if strings.HasSuffix(p, ".write") {
			t.Fatal(p)
		}
	}
}
