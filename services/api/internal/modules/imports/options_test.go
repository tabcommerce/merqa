package imports

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"reflect"
	"strings"
	"testing"
)

func wooRecording(products, variants string) map[string][]json.RawMessage {
	out := map[string][]json.RawMessage{"media": {}, "customers": {}, "orders": {}, "reviews": {}, "content": {}, "redirection": {}, "rankmath_redirects": {}, "translations": {}, "terms": {}}
	for k, s := range map[string]string{"products": products, "variations": variants} {
		var rows []json.RawMessage
		if err := json.Unmarshal([]byte(s), &rows); err != nil {
			panic(err)
		}
		out[k] = rows
	}
	return out
}
func (m *migration) importOptions(t *testing.T, s Session) Session {
	t.Helper()
	s = m.must(m.service.StartWrite(t.Context(), m.actor, s.ID, s.Revision))
	for range 24 {
		if s.Job.State == JobCompleted {
			return s
		}
		if s.Job.State == JobFailed {
			t.Fatal(s.Job.current().Resource, s.Job.ErrorClass)
		}
		s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	}
	t.Fatal("job incomplete")
	return s
}

func TestWooOptions(t *testing.T) {
	m := newMigration(t, 0)
	rows := wooRecording(`[
 {"id":1,"title":"Top","slug":"top","type":"variable","post_status":"publish","path":"/top/","terms":{"pa_colour":[11,12]},"attributes":{"size":{"name":"Size","value":" S | M ","position":1,"is_variation":1},"pa_colour":{"name":"pa_colour","is_taxonomy":"1","is_variation":"1","position":0}}},
 {"id":2,"title":"Bag","slug":"bag","type":"simple","post_status":"draft","terms":{"pa_colour":[11]},"attributes":{"pa_colour":{"name":"pa_colour","is_taxonomy":1,"is_visible":0}}},
 {"id":3,"title":"Coat","slug":"coat","type":"variable","post_status":"draft","terms":{"pa_colour":[11]},"attributes":{"pa_colour":{"name":"pa_colour","is_taxonomy":1,"is_variation":1}}},
 {"id":4,"title":"Cap","slug":"cap","type":"simple","post_status":"draft","terms":{"pa_colour":[11]},"attributes":{"pa_colour":{"name":"pa_colour","is_taxonomy":1,"is_visible":1}}}
 ]`, `[{"id":21,"type":"variation","parent_id":1,"title":"Top","sku":"TOP","manage_stock":"yes","stock":7,"regular_price":"9","post_status":"publish","options":{"pa_colour":"sea-green","size":""}}]`)
	rows["terms"] = []json.RawMessage{json.RawMessage(`{"id":11,"taxonomy":"pa_colour","taxonomy_label":"Colour","taxonomy_labels":[{"locale":"fr_FR","value":"Couleur"}],"name":"Sea Green","slug":"sea-green","term_order":5,"path":"/green/"}`), json.RawMessage(`{"id":12,"taxonomy":"pa_colour","taxonomy_label":"Colour","name":"Red","slug":"red","term_order":1}`)}
	rows["translations"] = []json.RawMessage{json.RawMessage(`{"id":101,"kind":"attribute_term","original":11,"locale":"fr_FR","fields":[{"name":"title","source":"Sea Green","value":"Vert"}]}`)}
	m.useRecording(t, rows)
	s := m.preview(m.connected())
	if s.Job.Resources[1].Breakdown["specification"] != 2 || s.Job.Resources[2].Breakdown["expanded"] != 2 {
		t.Errorf("preview: %+v", s.Job.Resources[:3])
	}
	for range 2 {
		s = m.importOptions(t, s)
		// Test the translation writer independently. Native Woo exposes no WPML groups.
		if err := pgx.BeginFunc(t.Context(), m.db, func(tx pgx.Tx) error {
			return writeTranslation(t.Context(), tx, uuid.Nil, s.SourceURL, rows["translations"][0], nil)
		}); err != nil {
			t.Fatal(err)
		}
		r := s.Job.Report
		if r.Counts["specification_labels_unmapped"] != 0 || r.Counts["variations"] != 2 || r.Counts["specification"] != 2 || r.Counts["option_value"] != 5 || r.URLs-r.Covered != 1 {
			t.Fatal(r)
		}
		for _, check := range []string{
			`SELECT count(*)=2 AND count(*) FILTER(WHERE sku='TOP')=1 AND count(distinct commerce.variant_selected_options(id))=2 AND bool_and(regular_price=9 AND commerce.variant_selected_options(id)->0->>'value'='Sea Green' AND (SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id=v.id)=7) FROM commerce.product_variants v`,
			`SELECT count(*)=1 FROM commerce.product_options WHERE name='Colour' AND commerce.option_value_names(id)='["Red","Sea Green"]'`,
			`SELECT count(*)=2 FROM commerce.native_metafield_documents WHERE values_json->'custom'->'colour'='["Sea Green"]'`,
			`SELECT count(*)=1 FROM commerce.native_field_definitions WHERE key='colour' AND public_read AND is_list AND position=1`,
			`SELECT count(*)=2 FROM commerce.translation_fields WHERE object_type='product_option_value' AND field='name' AND value='Vert'`,
			`SELECT count(*)=1 FROM commerce.translation_fields WHERE object_type='metafield_value' AND field='label' AND value='Vert'`,
			`SELECT count(*)=2 FROM commerce.translation_fields WHERE object_type='product_option' AND value='Couleur'`,
			`SELECT count(*)=1 FROM commerce.translation_fields t JOIN commerce.native_field_definitions d ON d.id=t.object_id WHERE object_type='metafield_definition' AND field='name' AND value='Couleur' AND d.key='colour'`,
		} {
			var ok bool
			if err := m.db.QueryRow(t.Context(), check).Scan(&ok); err != nil || !ok {
				t.Fatal(check, err)
			}
		}
	}
}
func TestWooOptionLimits(t *testing.T) {
	m := newMigration(t, 0)
	var names []string
	for i := range 13 {
		names = append(names, fmt.Sprint(i))
	}
	attrs := func(n int) string {
		var fields []string
		for i := range n {
			fields = append(fields, fmt.Sprintf(`"opt%d":{"name":"Opt%d","value":"%s","is_variation":1}`, i, i, strings.Join(names, "|")))
		}
		return strings.Join(fields, ",")
	}
	rows := wooRecording(fmt.Sprintf(`[{"id":1,"type":"variable","title":"Many","slug":"many","path":"/many/","post_status":"publish","attributes":{%s}},{"id":2,"type":"variable","title":"Any","slug":"any","path":"/any/","post_status":"publish","attributes":{%s}}]`, attrs(4), attrs(3)), `[{"id":11,"parent_id":1,"type":"variation","options":{}},{"id":12,"parent_id":2,"title":"Any","type":"variation","post_status":"publish","options":{"opt0":"","opt1":"","opt2":""}}]`)
	m.useRecording(t, rows)
	preview := m.preview(m.connected())
	if preview.Job.Resources[1].Breakdown["too_many_options"] != 1 || preview.Job.Resources[2].Breakdown["variant_any_unexpanded"] != 1 {
		t.Errorf("limit breakdowns %v %v", preview.Job.Resources[1].Breakdown, preview.Job.Resources[2].Breakdown)
	}
	s := preview
	for range 2 {
		s = m.importOptions(t, s)
		if r := s.Job.Report; r.URLs != 0 || r.Covered != 0 {
			t.Errorf("draft URLs: %d/%d", r.Covered, r.URLs)
		}
		r := s.Job.Report
		if !strings.Contains(r.Skipped["options/1"].Detail, "Opt3") {
			t.Fatal("missing axis names", r)
		}
		if r.Counts["too_many_options"] != 1 || r.Counts["variant_any_unexpanded"] != 1 || r.Counts["variations"] != 1 {
			t.Fatal(r)
		}
		var ok bool
		if err := m.db.QueryRow(t.Context(), `SELECT count(*)=2 AND bool_and(status='draft' AND metadata->>'admin_status' IS NOT DISTINCT FROM 'draft') AND (SELECT count(*)=1 AND bool_and(status='private') FROM commerce.product_variants) FROM commerce.products`).Scan(&ok); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
}

func TestWooChoiceBoundaries(t *testing.T) {
	j := &Job{}
	for _, term := range []string{
		`{"id":11,"taxonomy":"pa_shoe-size","name":"12","taxonomy_orderby":"name_num","slug":"twelve"}`,
		`{"id":12,"taxonomy":"pa_shoe-size","name":"2","taxonomy_orderby":"name_num","slug":"two"}`,
	} {
		if err := j.indexTerm(json.RawMessage(term)); err != nil {
			t.Fatal(err)
		}
	}
	attrs, err := j.classify(json.RawMessage(`{"id":4,"type":"variable","attributes":{"pa_shoe-size":{"name":"pa_shoe-size","is_variation":1},"fabric":{"name":"Fabric","is_variation":1,"position":1,"value":"Cotton | Linen"}},"terms":{"pa_shoe-size":[11,12]}}`))
	if err != nil || attrs.Axes[0].Name != "Shoe Size" || attrs.Axes[0].Values[0].Name != "2" {
		t.Fatal(attrs, err)
	}
	for _, bad := range []string{`{"parent_id":4,"options":{"fabric":""}}`, `{"parent_id":4,"options":{"fabric":"","pa_shoe-size":"bogus"}}`} {
		if _, err := j.expand(json.RawMessage(bad)); err == nil {
			t.Fatal(bad)
		}
	}
	j.OptionPlans["4"].Written = 2044
	anyRow := json.RawMessage(`{"parent_id":4,"options":{"fabric":"","pa_shoe-size":""}}`)
	e, err := j.expand(anyRow)
	if err != nil || e.Count != 4 || e.Reason != "" {
		t.Fatal(e, err)
	}
	e, err = j.expand(anyRow)
	if err != nil || e.Count != 0 || e.Reason != "variant_fully_covered" {
		t.Fatal(e, err)
	}
}

func TestWooSpecificationMergeAndCollision(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	_, err := m.db.Exec(ctx, `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read) VALUES ('product','custom','material','Merchant note','single_line_text_field',false,false)`)
	if err != nil {
		t.Fatal(err)
	}
	rows := wooRecording(`[{"id":7,"title":"Gloves","type":"simple","post_status":"draft","slug":"gloves","attributes":{
 "a":{"name":"Material","value":"Cotton | Linen","position":0,"is_visible":0},
 "b":{"name":"MATERIAL","value":"Wool","position":1,"is_visible":1},
 "c":{"name":"尺寸","value":"小 | 大","position":2,"is_visible":0}
 }}]`, `[]`)
	m.useRecording(t, rows)
	s := m.importOptions(t, m.connected())
	if s.Job.Report.Counts["specification"] != 2 {
		t.Fatal(s.Job.Report)
	}
	var valid bool
	err = m.db.QueryRow(ctx, `select count(*)=2 and bool_and(d.key like 'attr_%' and
 case when d.name='Material' then d.public_read and m.values_json->'custom'->d.key='["Cotton","Linen","Wool"]'
 else not d.public_read and m.values_json->'custom'->d.key='["小","大"]' end)
 from commerce.native_field_definitions d cross join commerce.native_metafield_documents m where d.is_list`).Scan(&valid)
	if err != nil || !valid {
		t.Fatal(valid, err)
	}
}

func TestWooPrivateSpecificationDoesNotPublishLabel(t *testing.T) {
	m := newMigration(t, 0)
	rows := wooRecording(`[{"id":1,"title":"Gloves","type":"simple","post_status":"draft","slug":"gloves","attributes":{"pa_material":{"is_taxonomy":1,"is_visible":0}},"terms":{"pa_material":[11]}}]`, `[]`)
	rows["terms"] = []json.RawMessage{json.RawMessage(`{"id":11,"taxonomy":"pa_material","taxonomy_label":"Material","name":"Linen","slug":"linen"}`)}
	rows["translations"] = []json.RawMessage{json.RawMessage(`{"id":12,"kind":"attribute_term","original":11,"locale":"fr_FR","fields":[{"name":"title","source":"Linen","value":"Lin"}]}`)}
	m.useRecording(t, rows)
	m.importOptions(t, m.connected())
	var ok bool
	if err := m.db.QueryRow(t.Context(), `select exists(select from commerce.native_field_definitions where key='material' and not public_read) and not exists(select from commerce.translation_fields where object_type='metafield_value' and value='Lin')`).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestWooAmbiguousSpecificationLabels(t *testing.T) {
	m := newMigration(t, 0)
	rows := wooRecording(`[{"id":1,"title":"Gloves","type":"simple","post_status":"draft","slug":"gloves","attributes":{
 "pa_material":{"is_taxonomy":1,"is_visible":1},"pa_fabric":{"is_taxonomy":1,"is_visible":1}},
 "terms":{"pa_material":[11],"pa_fabric":[12]}}]`, `[]`)
	rows["terms"] = []json.RawMessage{
		json.RawMessage(`{"id":11,"taxonomy":"pa_material","taxonomy_label":"Material","taxonomy_labels":[{"locale":"fr_FR","value":"Matière"}],"name":"Linen","slug":"linen"}`),
		json.RawMessage(`{"id":12,"taxonomy":"pa_fabric","taxonomy_label":"Material","taxonomy_labels":[{"locale":"fr_FR","value":"Tissu"}],"name":"Cotton","slug":"cotton"}`),
	}
	m.useRecording(t, rows)
	result := m.importOptions(t, m.connected())
	if got := result.Job.Report.Counts["specification_labels_unmapped"]; got != 2 {
		t.Fatalf("unmapped: %d", got)
	}
	var valid bool
	if err := m.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM commerce.native_field_definitions WHERE key='material')=1 AND NOT EXISTS(SELECT FROM commerce.translation_fields WHERE object_type='metafield_definition')`).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
}

func TestPreviewPrioritizesExceptions(t *testing.T) {
	for _, kind := range []string{"products", "variations"} {
		t.Run(kind, func(t *testing.T) {
			j := Job{OptionPlans: map[string]*optionPlan{"2": {Written: 2047, Axes: []axis{{Key: "a", Values: []axisValue{{Name: "S"}, {Name: "M"}}}}}}}
			r := JobResource{Resource: kind, Breakdown: map[string]int64{}}
			for n := 1; n <= 7; n++ {
				item := fmt.Sprintf(`{"id":%d,"type":"simple","title":"Normal"}`, n)
				if n > 5 {
					if kind == "products" {
						item = fmt.Sprintf(`{"id":%d,"type":"variable","title":"Missing","attributes":{"a":{"name":"Size","value":"","is_variation":1}}}`, n)
					} else {
						item = fmt.Sprintf(`{"id":%d,"parent_id":2,"type":"variation","options":{"a":""}}`, n)
					}
				}
				if err := j.add(&r, sourcePage{Items: []json.RawMessage{json.RawMessage(item)}}); err != nil {
					t.Fatal(err)
				}
			}
			if len(r.Samples) != 5 || r.Count != 7 || r.Samples[0].ID != "6" || r.Samples[1].ID != "7" || r.Samples[2].ID != "1" || r.Samples[4].ID != "3" || r.Samples[0].Attributes["reason"] == "" || r.Samples[1].Attributes["reason"] == "" {
				t.Fatal(r.Samples)
			}
		})
	}
}

func TestWooSpecificationOrder(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	if _, err := m.db.Exec(ctx, `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,position) VALUES
 ('product','other','old','Old','single_line_text_field',true,true,12),
 ('product','custom','merchant','Merchant','single_line_text_field',true,false,NULL)`); err != nil {
		t.Fatal(err)
	}
	rows := wooRecording(`[{"id":1,"title":"Gloves","type":"simple","post_status":"draft","slug":"gloves","attributes":{
 "a":{"name":"Origin","value":"UK","position":0,"is_visible":1},
 "b":{"name":"Hidden","value":"Private","position":1,"is_visible":0},
 "c":{"name":"Merchant","value":"Note","position":2,"is_visible":1},
 "d":{"name":"Color","value":"Red","position":3,"is_visible":1},
 "e":{"name":"Always hidden","value":"Private","position":4,"is_visible":0}}},
 {"id":2,"title":"Hat","type":"simple","post_status":"draft","slug":"hat","attributes":{
 "a":{"name":"Origin","value":"UK","position":0,"is_visible":1},
 "b":{"name":"Material","value":"Silk","position":1,"is_visible":1},
 "c":{"name":"Hidden","value":"Now visible","position":2,"is_visible":1}}}]`, `[]`)
	m.useRecording(t, rows)
	s := m.connected()
	for range 2 {
		s = m.importOptions(t, s)
		var got string
		if err := m.db.QueryRow(ctx, `SELECT string_agg(key||':'||coalesce(position::text,'-')||':'||public_read::text,',' ORDER BY position,key) FROM commerce.native_field_definitions`).Scan(&got); err != nil || got != "old:12:true,origin:13:true,hidden:14:true,color:15:true,material:16:true,always_hidden:-:false,merchant:-:false" {
			t.Fatal(got, err)
		}
	}
}

func TestWooVariationOwnership(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%t", reverse), func(t *testing.T) {
			m := newMigration(t, 0)
			rows := wooRecording(`[{"id":1,"title":"Hat","slug":"hat","type":"variable","post_status":"publish","path":"/hat/","attributes":{
 "size":{"name":"Size","value":"S | M","position":0,"is_variation":1},"fabric":{"name":"Fabric","value":"Wool | Silk","position":1,"is_variation":1}}}]`, `[]`)
			add := func(id, order int, size, fabric string) {
				rows["variations"] = append(rows["variations"], json.RawMessage(fmt.Sprintf(`{"id":%d,"menu_order":"%d","parent_id":1,"title":"Row%d","type":"variation","post_status":"publish","regular_price":"10","options":{"size":"%s","fabric":"%s"}}`, id, order, id, size, fabric)))
			}
			owner, covered := 11, 14
			if !reverse {
				add(11, 0, "S", "Wool")
				add(12, 0, "S", "")
				add(13, 0, "", "Silk")
				add(14, 0, "S", "")
			} else {
				add(13, -1, "", "Silk")
				// Fill a whole page, then claim the one remaining S and check a lower ID on the next page.
				for i := range 49 {
					add(20+i, -1, "M", "Silk")
				}
				add(12, 0, "S", "")
				add(11, 1, "S", "Wool")
				owner, covered = 12, 11
			}
			rows["orders"] = []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"id":91,"number":"91","status":"wc-completed","currency":"USD","total":"10","created_at":"2020-12-10 00:00:00","billing":{},"shipping":{},"items":[{"name":"Hat","type":"line_item","product_id":1,"variation_id":%d,"qty":"1","line_total":"10","line_subtotal":"10"}]}`, covered))}
			m.useRecording(t, rows)
			s := m.preview(m.connected())
			n := int64(len(rows["variations"]) - 3)
			preview := s.Job.Resources[2].Breakdown
			if reverse {
				n++
			}
			if preview["variant_fully_covered"] != n {
				t.Errorf("preview: %+v", preview)
			}
			for range 2 {
				s = m.importOptions(t, s)
				r := s.Job.Report
				if r.Counts["variations"] != 3 || r.Counts["variations"] != preview["variations"] || r.Counts["expanded"] != preview["expanded"] || r.Counts["variant_fully_covered"] != n || r.Skipped[fmt.Sprintf("variations/%d", covered)].Reason != "variant_fully_covered" {
					t.Fatal(r)
				}
				var ok bool
				if err := m.db.QueryRow(t.Context(), `SELECT count(*)=3 AND count(DISTINCT commerce.variant_selected_options(id))=3 AND
 (SELECT count(*)=1 AND bool_and(v.title=$1) FROM commerce.order_lines l JOIN commerce.product_variants v ON l.variant_id=v.id)
 AND (SELECT bool_and(status='active') FROM commerce.products) FROM commerce.product_variants`, fmt.Sprintf("Row%d", owner)).Scan(&ok); err != nil || !ok {
					t.Fatal("distinct combinations and historical owner", ok, err)
				}
			}
		})
	}
}

func TestWooLimitAfterDeduplication(t *testing.T) {
	j := Job{OptionPlans: map[string]*optionPlan{"1": {Written: 2046, Axes: []axis{{Key: "size", Values: []axisValue{{Name: "S", Slug: "s"}, {Name: "M", Slug: "m"}}}, {Key: "fabric", Values: []axisValue{{Name: "Wool", Slug: "wool"}, {Name: "Silk", Slug: "silk"}}}}}}}
	for _, tc := range []struct {
		size, fabric, reason string
		count                int
	}{
		{"s", "wool", "", 1},
		{"s", "", "", 1},
		{"s", "", "variant_fully_covered", 0},
		{"m", "wool", "too_many_variants", 0},
	} {
		e, err := j.expand(json.RawMessage(fmt.Sprintf(`{"parent_id":1,"options":{"size":%q,"fabric":%q}}`, tc.size, tc.fabric)))
		if err != nil || e.Count != tc.count || e.Reason != tc.reason {
			t.Fatal(tc, e, err)
		}
	}
}

func TestWooMerchantPublicationSurvivesReplay(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	attributes := func(axes, values int) string {
		var names, fields []string
		for i := range values {
			names = append(names, fmt.Sprint(i))
		}
		for i := range axes {
			fields = append(fields, fmt.Sprintf(`"opt%d":{"name":"Opt%d","value":"%s","is_variation":1}`, i, i, strings.Join(names, "|")))
		}
		return strings.Join(fields, ",")
	}
	var products []string
	for i, attrs := range []string{attributes(4, 2), attributes(1, 101), attributes(1, 0), attributes(2, 60)} {
		products = append(products, fmt.Sprintf(`{"id":%d,"type":"variable","title":"Top%d","slug":"top%d","path":"/top%d/","post_status":"publish","attributes":{%s}}`, i+1, i, i, i, attrs))
	}
	rows := wooRecording("["+strings.Join(products, ",")+"]", `[{"id":208,"parent_id":4,"type":"variation","title":"Any","post_status":"publish","options":{"opt0":"","opt1":""}}]`)
	m.useRecording(t, rows)
	s := m.importOptions(t, m.preview(m.connected()))
	first := s.Job.Report
	for _, reason := range []string{"too_many_options", "too_many_option_values", "missing_option_values", "variant_any_unexpanded"} {
		if first.Counts[reason] != 1 || first.URLs != 0 || first.Covered != 0 {
			t.Fatal(first)
		}
	}
	snapshot := func(status string) string {
		t.Helper()
		var versions string
		var ok bool
		if err := m.db.QueryRow(ctx, `SELECT string_agg(version::text,',' ORDER BY id),
			count(*)=4 AND bool_and(status=$1 AND CASE WHEN status='active'
				THEN online_store AND NOT (metadata ? 'admin_status')
				ELSE metadata->>'admin_status' IS NOT DISTINCT FROM 'draft' END)
			FROM commerce.products`, status).Scan(&versions, &ok); err != nil || !ok {
			t.Fatalf("want four %s products, got versions %q: %v", status, versions, err)
		}
		return versions
	}
	for _, status := range []string{"draft", "active"} {
		if status == "active" {
			if _, err := m.db.Exec(ctx, `UPDATE commerce.products SET status='active', online_store=true,
				metadata=metadata-'admin_status', version=version+1`); err != nil {
				t.Fatal(err)
			}
		}
		before := snapshot(status)
		s = m.importOptions(t, m.preview(s))
		if !reflect.DeepEqual(s.Job.Report, first) {
			t.Fatalf("replay report: %+v, want %+v", s.Job.Report, first)
		}
		if after := snapshot(status); before != after {
			t.Errorf("%s replay bumped versions %s -> %s", status, before, after)
		}
		// A changed source digest runs the product writer with an existing receipt.
		for i, product := range products {
			rows["products"][i] = json.RawMessage(strings.Replace(product, "Top", status+"-Top", 1))
		}
		s = m.importOptions(t, m.preview(s))
		if !reflect.DeepEqual(s.Job.Report, first) || snapshot(status) == before {
			t.Fatalf("changed source did not refresh fields with the same report: %+v", s.Job.Report)
		}
	}
}
