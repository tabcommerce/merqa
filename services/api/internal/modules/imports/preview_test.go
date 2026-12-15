package imports

import (
	"bytes"
	"maps"
	"reflect"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/imports/sourcetest"
)

func TestSamplePreviewCountsAndFlagsKnownHazards(t *testing.T) {
	m := newMigration(t, 0)
	first := m.preview(m.connected())
	if first.Job.State != JobCompleted || first.Job.FinishedAt == nil || first.Job.Scan != nil {
		t.Fatalf("job: %+v", first.Job)
	}
	breakdowns := map[string]map[string]int64{
		"terms":      {"category": 7, "tag": 1, "brand": 1, "option_value": 2},
		"products":   {"simple": 3, "variable": 1, "option_value": 2},
		"variations": {"variations": 2},
		"media":      {"image/jpeg": 2, "application/pdf": 1},
		"customers":  {},
		"orders":     {"completed": 2, "refunded": 1},
		"reviews":    {"approved": 1, "pending": 1},
		"content":    {"page": 1, "post": 1},
	}
	for i, r := range first.Job.Resources {
		if r.Resource != SourceResources[i] || r.State != ResourceCompleted || r.Count != sourcetest.Totals[r.Resource] {
			t.Errorf("%s: %d records, %s", r.Resource, r.Count, r.State)
		}
		if !maps.Equal(r.Breakdown, breakdowns[r.Resource]) {
			t.Errorf("%s breakdown: %v", r.Resource, r.Breakdown)
		}
		if int64(len(r.Samples)) != min(r.Count, previewSamples) {
			t.Errorf("%s: %d samples", r.Resource, len(r.Samples))
		}
	}
	sample := func(resource string) PreviewSample {
		for _, r := range first.Job.Resources {
			if r.Resource == resource {
				return r.Samples[0]
			}
		}
		return PreviewSample{}
	}
	for resource, want := range map[string]PreviewSample{
		"products":  {ID: "201", Label: "Oxford shirt", Attributes: map[string]string{"type": "simple", "status": "publish", "sku": "OX-1", "path": "/product/oxford-shirt/"}},
		"customers": {ID: "401", Label: "g***@example.test", Attributes: map[string]string{"registered_at": "2025-03-01 10:00:00"}},
		"orders":    {ID: "501", Label: "WC-501", Attributes: map[string]string{"status": "wc-completed", "currency": "EUR", "total": "49.00", "created_at": "2026-02-07 09:30:00"}},
		"reviews":   {ID: "601", Label: "", Attributes: map[string]string{"product_id": "201", "rating": "5", "created_at": "2026-02-12 08:00:00"}},
	} {
		if got := sample(resource); !reflect.DeepEqual(got, want) {
			t.Errorf("%s sample: %+v", resource, got)
		}
	}
	// The hazards of the sample: categories under a parent, one slug shared by a category and a
	// tag, and one product in two branches of the category tree.
	issues := map[string]PreviewIssue{}
	for _, issue := range first.Job.Issues {
		issues[issue.Code] = issue
	}
	if len(issues) != 3 || issues[IssueNestedCategories].Count != 4 || issues[IssueDuplicateTermSlugs].Count != 1 || issues[IssueSeveralCategoryBranches].Count != 1 {
		t.Fatalf("issues: %+v", first.Job.Issues)
	}
	if got := issues[IssueSeveralCategoryBranches].Samples[0]; got.ID != "203" || got.Label != "Unisex shirt" {
		t.Errorf("branch sample: %+v", got)
	}
	if got := issues[IssueDuplicateTermSlugs].Samples[0]; got.ID != "120" || got.Attributes["slug"] != "sale" {
		t.Errorf("slug sample: %+v", got)
	}
	// Nothing private is kept with the preview.
	_, _, _, stored, _ := m.row()
	for _, private := range []string{"greta.private", "Private Lane", "PRIVATE", "5550100"} {
		if bytes.Contains(stored, []byte(private)) {
			t.Errorf("the stored preview holds %q", private)
		}
	}
	// The same source previews the same.
	second := m.preview(first)
	if second.Job.ID == first.Job.ID || !reflect.DeepEqual(second.Job.Resources, first.Job.Resources) || !reflect.DeepEqual(second.Job.Issues, first.Job.Issues) {
		t.Fatal("a second preview of the unchanged sample differs")
	}
}

func TestPreviewWritesNoMasterDataAndOnlyReadsTheSource(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	// Every table that holds this store's rows, counted before and after.
	census := func() map[string]int64 {
		t.Helper()
		rows, err := m.db.Query(ctx, `SELECT format('%I.%I',table_schema,table_name) FROM information_schema.tables WHERE table_type='BASE TABLE' AND table_schema IN ('public','commerce') AND table_name NOT LIKE 'river%'`)
		if err != nil {
			t.Fatal(err)
		}
		var tables []string
		for rows.Next() {
			var name string
			if err = rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			tables = append(tables, name)
		}
		var query strings.Builder
		for i, name := range tables {
			if i > 0 {
				query.WriteString(" UNION ALL ")
			}
			query.WriteString("SELECT '" + name + "',count(*) FROM " + name)
		}
		counted, err := m.db.Query(ctx, query.String())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int64{}
		for counted.Next() {
			var name string
			var n int64
			if err = counted.Scan(&name, &n); err != nil {
				t.Fatal(err)
			}
			out[name] = n
		}
		if len(out) < 50 {
			t.Fatalf("census found only %d store tables", len(out))
		}
		return out
	}
	before := census()
	m.preview(m.connected())
	after := census()
	for name, n := range after {
		// The session's own row and its audit trail are the only writes.
		if name != "public.migrator_runs" && name != "public.audit_events" && n != before[name] {
			t.Errorf("the preview wrote %s: %d rows, was %d", name, n, before[name])
		}
	}
	if after["public.migrator_runs"] != 1 {
		t.Fatalf("session rows: %d", after["public.migrator_runs"])
	}
	requests := m.site.Requests()
	if len(requests) < len(SourceResources)+1 {
		t.Fatalf("requests: %v", requests)
	}
	for _, request := range requests {
		resource, ok := strings.CutPrefix(request, "POST /wp-json/merqa-migrator/v1/export/")
		if _, known := sourcetest.Totals[resource]; !ok || !known {
			t.Errorf("the source received %q, which is not a read of an export page", request)
		}
	}
}
