package woov3

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"
)

func TestProjection(t *testing.T) {
	rows := []Category{{2, 1, "Child", "child", "/product-category/parent/child/", []int64{8, 9}}, {1, 0, "Parent", "parent", "/product-category/parent/", []int64{8}}}
	plan, err := Collections(rows, []string{"child"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || !slices.Equal(plan[0].ProductIDs, []int64{8, 9}) || plan[1].Redirect != (Redirect{rows[0].Path, "/collections/child-2", 301}) {
		t.Fatal(plan)
	}
	rows[1].ParentID = 2
	if _, err := Collections(rows, nil); err == nil {
		t.Fatal("accepted cycle")
	}
}
func TestWooFixtures(t *testing.T) {
	for name, dst := range map[string]any{"order": new(Order), "product": new(Product), "customer": new(Customer), "shipment": new(Shipment)} {
		b, err := os.ReadFile("testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(b, dst); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(dst)
		if err != nil {
			t.Fatal(err)
		}
		var a, z any
		if json.Unmarshal(b, &a) != nil || json.Unmarshal(out, &z) != nil || !reflect.DeepEqual(a, z) {
			t.Errorf("%s: %s", name, out)
		}
	}
}

func TestImportDecimalMinorUnits(t *testing.T) {
	for _, tc := range []struct {
		decimal string
		scale   int
		want    int64
	}{{"19.90", 2, 1990}, {"003", 0, 3}, {"0.005", 3, 5}, {"1.0000", 2, 100}, {"9223372036854775807", 0, 9223372036854775807}} {
		got, err := MinorUnits(tc.decimal, tc.scale)
		if err != nil || got != tc.want {
			t.Errorf("%+v: %d %v", tc, got, err)
		}
	}
	for _, v := range []string{"", "1e2", "3.011", "-1", "9223372036854775808", "+1", "1."} {
		if _, err := MinorUnits(v, 2); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
}
