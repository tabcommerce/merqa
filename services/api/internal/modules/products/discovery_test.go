package products

import (
	"reflect"
	"testing"
)

func TestDiscoveryAndRecommendationsPersistAndRejectStaleEdits(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	if _, err := s.Recommendations(ctx, a.StoreID, 999); err == nil {
		t.Fatal("missing product recommendations returned")
	}
	p := makeItem(t, s, a, "One")
	other := makeItem(t, s, a, "Two")
	config, err := s.Discovery(ctx, a.StoreID)
	if err != nil || len(config.Filters) == 0 {
		t.Fatal(config, err)
	}
	in := DiscoveryInput{ExpectedVersion: config.Version, Filters: []DiscoveryFilter{{Key: "price", Label: "Price"}}, Boosts: []QueryBoost{{Query: " Shoes ", ProductIDs: []int64{p.ID}}}}
	saved, err := s.SaveDiscovery(ctx, a, in)
	if err != nil || saved.Boosts[0].Query != "shoes" {
		t.Fatal(saved, err)
	}
	view, err := s.Discovery(ctx, a.StoreID)
	if err != nil || !reflect.DeepEqual(view, saved) {
		t.Fatal(view, err)
	}
	in.Filters = nil
	if _, err = s.SaveDiscovery(ctx, a, in); err == nil {
		t.Fatal("stale discovery save")
	}
	rec, err := s.Recommendations(ctx, a.StoreID, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.SaveRecommendations(ctx, a, p.ID, RecommendationInput{ExpectedVersion: rec.Version, RelatedMode: "manual", RelatedIDs: []int64{other.ID}})
	if err != nil || out.Version == rec.Version {
		t.Fatal(out, err)
	}
	list, err := s.RecommendationsList(ctx, a.StoreID, 1, 1, "One")
	if err != nil || list.Total != 1 || list.Items[0].RelatedCount != 1 {
		t.Fatal(list, err)
	}
}

func TestDiscoveryOptions(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	for _, label := range []string{"Shoe Size", "shoe size"} {
		p := makeItem(t, s, a, label)
		options := []ProductOptionInput{{Name: label, Values: []ProductOptionValueInput{{Name: "S"}}}}
		if _, err := s.Update(ctx, a, p.ID, ProductInput{Options: &options}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.deps.DB.Exec(ctx, `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable,position) VALUES
 ('product','custom','fabric','Fabric','single_line_text_field',true,true,false,5),
 ('variant','custom','weight','Weight','number_decimal',false,true,true,1),
 ('product','custom','internal','Internal','boolean',false,false,false,NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := s.Discovery(ctx, a.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.AvailableFilters) != 8 || cfg.Filters[0].Key != "availability" || cfg.Filters[1].Key != "price" {
		t.Fatal(cfg)
	}
	want := []AvailableFilter{
		{"option:shoe size", "option", "Shoe Size", "text", true, "ready"},
		{"metafield:variant:custom.weight", "metafield", "Weight", "number", true, "ready"},
		{"metafield:product:custom.fabric", "metafield", "Fabric", "text", false, "disabled"},
		{"metafield:product:custom.internal", "metafield", "Internal", "text", false, "private"},
	}
	if !reflect.DeepEqual(cfg.AvailableFilters[4:], want) {
		t.Fatal(cfg.AvailableFilters)
	}
	for _, key := range []string{"standard:price", want[2].Key, want[3].Key} {
		if _, err = s.SaveDiscovery(ctx, a, DiscoveryInput{ExpectedVersion: cfg.Version, Filters: []DiscoveryFilter{{Key: key}}}); err == nil {
			t.Fatal(key)
		}
	}
	if _, err = s.SaveDiscovery(ctx, a, DiscoveryInput{ExpectedVersion: cfg.Version, Filters: []DiscoveryFilter{{Key: want[1].Key}, {Key: want[0].Key}}}); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryRetainsUnavailableFilters(t *testing.T) {
	for status, change := range map[string]string{
		"private":  "UPDATE commerce.native_field_definitions SET public_read=false, filterable=false WHERE key='fabric'",
		"disabled": "UPDATE commerce.native_field_definitions SET filterable=false WHERE key='fabric'",
		"deleted":  "DELETE FROM commerce.native_field_definitions WHERE key='fabric'",
	} {
		t.Run(status, func(t *testing.T) {
			s, a := catalogFixture(t)
			ctx := t.Context()
			p := makeItem(t, s, a, "Coat")
			if _, err := s.deps.DB.Exec(ctx, `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable)
 VALUES('product','custom','fabric','Fabric','single_line_text_field',false,true,true)`); err != nil {
				t.Fatal(err)
			}
			initial, err := s.Discovery(ctx, a.StoreID)
			if err != nil {
				t.Fatal(err)
			}
			filter := DiscoveryFilter{Key: "metafield:product:custom.fabric", Label: "Fabric"}
			filters := []DiscoveryFilter{filter}
			if _, err = s.SaveDiscovery(ctx, a, DiscoveryInput{ExpectedVersion: initial.Version, Filters: filters}); err != nil {
				t.Fatal(err)
			}
			if _, err = s.deps.DB.Exec(ctx, change); err != nil {
				t.Fatal(err)
			}
			current, err := s.Discovery(ctx, a.StoreID)
			if err != nil || !reflect.DeepEqual(current.Filters, filters) {
				t.Fatal(current, err)
			}
			got := "deleted"
			for _, item := range current.AvailableFilters {
				if item.Key == filter.Key {
					got = item.Status
					if item.Ready {
						t.Fatal(item)
					}
				}
			}
			if got != status {
				t.Fatalf("got %s, want %s", got, status)
			}
			boosts := []QueryBoost{{Query: "coat", ProductIDs: []int64{p.ID}}}
			saved, err := s.SaveDiscovery(ctx, a, DiscoveryInput{ExpectedVersion: current.Version, Filters: filters, Boosts: boosts})
			if err != nil || !reflect.DeepEqual(saved.Filters, filters) || !reflect.DeepEqual(saved.Boosts, boosts) {
				t.Fatal(saved, err)
			}
			removed, err := s.SaveDiscovery(ctx, a, DiscoveryInput{ExpectedVersion: saved.Version, Boosts: boosts})
			if err != nil || len(removed.Filters) != 0 {
				t.Fatal(removed, err)
			}
			if _, err = s.SaveDiscovery(ctx, a, DiscoveryInput{ExpectedVersion: removed.Version, Filters: filters, Boosts: boosts}); err == nil {
				t.Fatal("unavailable filter added again")
			}
		})
	}
}
