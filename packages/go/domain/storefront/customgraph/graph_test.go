package customgraph

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	themerefs "tabcommerce.io/themeproto/refs"
)

// fake is a store of products 1..n; product i's field custom.next points at product i+1, and
// custom.many at every product. Every read is counted.
type fake struct {
	n     int
	reads map[string]int
}

func (f *fake) NativeFields(products, variants []int64) ([]NativeField, error) {
	f.reads["fields"]++
	var out []NativeField
	for _, id := range products {
		next, _ := json.Marshal(map[string]string{"kind": "product", "id": strconv.FormatInt(id+1, 10)})
		out = append(out, NativeField{OwnerKind: "product", OwnerID: id, Namespace: "custom", Key: "next", Type: "product_reference", Value: next})
		var many []map[string]string
		for i := 1; i <= f.n; i++ {
			many = append(many, map[string]string{"kind": "product", "id": strconv.Itoa(i)})
		}
		raw, _ := json.Marshal(many)
		out = append(out, NativeField{OwnerKind: "product", OwnerID: id, Namespace: "custom", Key: "many", Type: "product_reference", List: true, Value: raw})
	}
	return out, nil
}

func (f *fake) Products(ids []int64) ([]data.Product, error) {
	f.reads["products"]++
	var out []data.Product
	for _, id := range ids {
		if id >= 1 && id <= int64(f.n) {
			out = append(out, product(id))
		}
	}
	return out, nil
}

func (f *fake) VariantProducts([]int64) (map[int64]int64, error) { return nil, nil }
func (f *fake) Content([]int64, []int64) ([]data.Page, []data.Article, error) {
	return nil, nil, nil
}
func (f *fake) Collections([]int64) ([]data.Collection, error) { return nil, nil }
func (f *fake) Metaobjects([]int64) ([]Metaobject, error)      { return nil, nil }

func product(id int64) data.Product {
	s := strconv.FormatInt(id, 10)
	return data.Product{ID: s, Title: "P" + s, URL: "/products/p" + s + "/", Variants: []data.Variant{{ID: s}}}
}

func TestBuild(t *testing.T) {
	src := &fake{n: 3, reads: map[string]int{}}
	page := &data.PageData{Product: &data.Product{ID: "1", Title: "P1", Variants: []data.Variant{{ID: "1"}}}}

	// Open fields: every product shown, references resolved one hop in one read per kind.
	g, err := Build(src, page, nil)
	if err != nil || g == nil {
		t.Fatal(g, err)
	}
	if src.reads["fields"] != 1 || src.reads["products"] != 1 {
		t.Fatalf("reads: %v", src.reads)
	}
	if next := g.Nodes["product:1"].Fields["custom.next"].Value; fmt.Sprint(next) != "map[id:2 kind:product]" {
		t.Fatalf("next: %#v", next)
	}
	if _, loaded := g.Nodes["product:2"].Fields["custom.next"]; loaded {
		t.Fatal("an open field's target carries no fields (one hop)")
	}
	if many, _ := g.Nodes["product:1"].Fields["custom.many"].Value.([]interface{}); len(many) != 3 {
		t.Fatalf("an open list keeps every visible target: %#v", many)
	}

	// A declared path follows next twice; the listed root starts from every product shown; the
	// shop has no public fields.
	src.reads = map[string]int{}
	next := themerefs.DataStep{Namespace: "custom", Key: "next"}
	plan := &themerefs.DataPlan{Version: 1, Selections: []themerefs.DataSelection{
		{Root: themerefs.Ref{Kind: "product", ID: "current"}, Path: []themerefs.DataStep{next, next, next}},
		{Root: themerefs.Ref{Kind: "product", ID: themerefs.ListedID}, Path: []themerefs.DataStep{{Namespace: "custom", Key: "many", First: 2}}},
		{Root: themerefs.Ref{Kind: "shop", ID: "0"}, Path: []themerefs.DataStep{{Namespace: "custom", Key: "x"}}},
	}}
	g, err = Build(src, page, plan)
	if err != nil {
		t.Fatal(err)
	}
	if *g.Roots["product:current"] != "product:1" || g.Roots["product:listed"] != nil || *g.Roots["shop:0"] != "shop:0" {
		t.Fatalf("roots: %v", g.Roots)
	}
	if _, ok := g.Nodes["product:3"].Fields["custom.next"]; !ok {
		t.Fatal("the third hop's node has its fields")
	}
	if v := g.Nodes["product:3"].Fields["custom.next"].Value; v != nil {
		t.Fatalf("a hidden target settles to nil: %#v", v)
	}
	many := g.Nodes["product:1"].Fields["custom.many"]
	if list, _ := many.Value.([]interface{}); len(list) != 2 || many.PageInfo["has_next_page"] != true {
		t.Fatalf("a declared window: %#v", many)
	}
	if src.reads["fields"] > 3 {
		t.Fatalf("fields are read once per depth: %v", src.reads)
	}

	// Without fields to show and nothing declared there is no graph.
	if g, err := Build(&fake{n: 0, reads: map[string]int{}}, &data.PageData{}, nil); g != nil || err != nil {
		t.Fatal(g, err)
	}

	// The open fields of a page resolve at most MaxOpenTargets distinct targets of a kind.
	big := &fake{n: MaxOpenTargets + 5, reads: map[string]int{}}
	g, err = Build(big, page, nil)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := g.Nodes["product:1"].Fields["custom.many"].Value.([]interface{}); len(list) != MaxOpenTargets {
		t.Fatalf("open targets: %d", len(list))
	}

	// A declared plan that visits too many resources fails the page.
	huge := &fake{n: maxVisited + 10, reads: map[string]int{}}
	listed := &data.PageData{}
	for i := int64(1); i <= int64(maxVisited)+5; i++ {
		listed.Resources.Products = append(listed.Resources.Products, product(i))
	}
	_, err = Build(huge, listed, &themerefs.DataPlan{Version: 1, Selections: []themerefs.DataSelection{{Root: themerefs.Ref{Kind: "product", ID: themerefs.ListedID}, Path: []themerefs.DataStep{next}}}})
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("budget: %v", err)
	}
}
