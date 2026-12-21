package imports

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

// PreviewSample is one source record shown before a migration. It carries what identifies the
// record to its owner and nothing private: no customer name or address, no review text.
type PreviewSample struct {
	ID         string            `json:"id"`
	Label      string            `json:"label"`
	Attributes map[string]string `json:"attributes"`
}

const (
	previewSamples   = 5
	previewTextRunes = 200
	// A site's custom order statuses or MIME types are open sets; count the first of them only.
	previewGroups = 40
)

// sourceRecord names every field a sample or a count reads, across resources.
type sourceRecord struct {
	Skip            string
	ID              sourceText `json:"id"`
	Title           sourceText `json:"title"`
	Name            sourceText `json:"name"`
	Slug            sourceText `json:"slug"`
	SKU             sourceText `json:"sku"`
	Type            sourceText `json:"type"`
	PostStatus      sourceText `json:"post_status"`
	Path            sourceText `json:"path"`
	ParentID        sourceText `json:"parent_id"`
	Taxonomy        sourceText `json:"taxonomy"`
	Filename        sourceText `json:"filename"`
	MimeType        sourceText `json:"mime_type"`
	Email           sourceText `json:"email"`
	RegisteredAt    sourceText `json:"registered_at"`
	Number          sourceText `json:"number"`
	Status          sourceText `json:"status"`
	Currency        sourceText `json:"currency"`
	Total           sourceText `json:"total"`
	CreatedAt       sourceText `json:"created_at"`
	ProductID       sourceText `json:"product_id"`
	Rating          sourceText `json:"rating"`
	ModerationState sourceText `json:"moderation_state"`
}

// previewRecord parses one exported item into its sample and the group it counts under.
// group is empty for a resource without a breakdown.
func previewRecord(resource string, item json.RawMessage) (sample PreviewSample, group string, err error) {
	var r sourceRecord
	if err = json.Unmarshal(item, &r); err != nil {
		return sample, "", sourceFailure(SourceInvalid)
	}
	attributes := map[string]string{}
	set := func(key string, value sourceText) {
		if value != "" {
			attributes[key] = clip(string(value))
		}
	}
	if r.Skip != "" {
		attributes["reason"] = r.Skip
		return PreviewSample{ID: string(r.ID), Attributes: attributes}, r.Skip, nil
	}
	label := string(r.Title)
	switch resource {
	case "products":
		group = string(r.Type)
		set("type", r.Type)
		set("status", r.PostStatus)
		set("sku", r.SKU)
		set("path", r.Path)
	case "variations":
		set("parent_id", r.ParentID)
		set("status", r.PostStatus)
		set("sku", r.SKU)
	case "terms":
		label, group = string(r.Name), termGroup(string(r.Taxonomy))
		set("taxonomy", r.Taxonomy)
		set("slug", r.Slug)
		set("path", r.Path)
	case "media":
		if r.Filename != "" {
			label = string(r.Filename)
		}
		group = string(r.MimeType)
		set("mime_type", r.MimeType)
	case "customers":
		label = maskEmail(string(r.Email))
		set("registered_at", r.RegisteredAt)
	case "orders":
		label, group = string(r.Number), strings.TrimPrefix(string(r.Status), "wc-")
		set("status", r.Status)
		set("currency", r.Currency)
		set("total", r.Total)
		set("created_at", r.CreatedAt)
	case "reviews":
		label = ""
		group = map[sourceText]string{"1": "approved", "0": "pending"}[r.ModerationState]
		set("product_id", r.ProductID)
		set("rating", r.Rating)
		set("created_at", r.CreatedAt)
	case "content":
		group = string(r.Type)
		set("type", r.Type)
		set("path", r.Path)
	}
	return PreviewSample{ID: string(r.ID), Label: clip(label), Attributes: attributes}, clip(group), nil
}

func termGroup(taxonomy string) string {
	switch {
	case taxonomy == "product_cat":
		return "category"
	case taxonomy == "product_tag":
		return "tag"
	case taxonomy == "product_brand":
		return "brand"
	case strings.HasPrefix(taxonomy, "pa_"):
		return "option_value"
	}
	return ""
}

// maskEmail keeps the first character and the domain: enough to recognize the record.
func maskEmail(email string) string {
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" {
		return ""
	}
	_, size := utf8.DecodeRuneInString(local)
	return clip(local[:size] + "***@" + domain)
}

func clip(s string) string {
	s = strings.ToValidUTF8(s, "")
	if utf8.RuneCountInString(s) <= previewTextRunes {
		return s
	}
	return string([]rune(s)[:previewTextRunes])
}

// PreviewIssue is something the owner should know before migrating: how many source records it
// concerns and a few of them.
type PreviewIssue struct {
	Code    string          `json:"code"`
	Count   int64           `json:"count"`
	Samples []PreviewSample `json:"samples"`
}

// Issue codes.
const (
	// A category under a parent. Each source category becomes one collection, and the parent's
	// collection holds the products of its descendants.
	IssueNestedCategories = "nested_categories"
	// A slug used by more than one category, tag or brand. Counted once per slug.
	IssueDuplicateTermSlugs = "duplicate_term_slugs"
	// A product whose categories are not on one line of the tree, so it has no single trail.
	IssueSeveralCategoryBranches = "products_in_several_category_branches"
	// More categories, tags and brands than the preview indexes; the two checks above cover the first of them.
	IssueTermCheckTruncated = "term_check_truncated"
)

// ponytail: the checks hold the store's categories, tags and brands in the job row while terms
// and products are read. A larger source reports term_check_truncated; move the index to
// migrator_receipts when a real store needs more.
const previewIndexedTerms = 10000

// previewScan is the term index the product pages are checked against. It is dropped as soon as
// the pages that need it are read.
type previewScan struct {
	// Slugs counts the uses of a slug among categories, tags and brands.
	Slugs map[string]int `json:"slugs,omitempty"`
	// Categories maps a category's term taxonomy ID to its term ID; Parents maps a term ID to its parent's.
	Categories map[int64]int64 `json:"categories,omitempty"`
	Parents    map[int64]int64 `json:"parents,omitempty"`
}

func (j *Job) issue(code string, sample PreviewSample) {
	for i := range j.Issues {
		if j.Issues[i].Code == code {
			j.Issues[i].Count++
			if len(j.Issues[i].Samples) < previewSamples {
				j.Issues[i].Samples = append(j.Issues[i].Samples, sample)
			}
			return
		}
	}
	j.Issues = append(j.Issues, PreviewIssue{Code: code, Count: 1, Samples: []PreviewSample{sample}})
}

// oneBranch reports whether the categories lie on a single line from a root: the deepest one
// has every other among its ancestors.
func (s *previewScan) oneBranch(categories []int64) bool {
	if len(categories) < 2 {
		return true
	}
	lines := make([]map[int64]bool, len(categories))
	deepest := 0
	for i, id := range categories {
		lines[i] = map[int64]bool{}
		// A corrupt tree can loop; no real one is this deep.
		for depth := 0; id != 0 && depth < 64 && !lines[i][id]; depth++ {
			lines[i][id] = true
			id = s.Parents[id]
		}
		if len(lines[i]) > len(lines[deepest]) {
			deepest = i
		}
	}
	for _, id := range categories {
		if !lines[deepest][id] {
			return false
		}
	}
	return true
}

// check runs the cross-record checks for one item of the terms or products resource.
func (j *Job) check(resource string, item json.RawMessage, sample PreviewSample) error {
	scan := j.Scan
	if scan == nil {
		return nil
	}
	// An empty index is not stored; it comes back without its maps.
	if scan.Slugs == nil {
		scan.Slugs = map[string]int{}
	}
	if scan.Categories == nil {
		scan.Categories, scan.Parents = map[int64]int64{}, map[int64]int64{}
	}
	var r struct {
		ID       sourceText      `json:"id"`
		TermID   sourceText      `json:"term_id"`
		Parent   sourceText      `json:"parent"`
		Slug     sourceText      `json:"slug"`
		Taxonomy sourceText      `json:"taxonomy"`
		Terms    json.RawMessage `json:"terms"`
	}
	if json.Unmarshal(item, &r) != nil {
		return sourceFailure(SourceInvalid)
	}
	number := func(t sourceText) int64 {
		n, _ := strconv.ParseInt(string(t), 10, 64)
		return n
	}
	switch resource {
	case "terms":
		group := termGroup(string(r.Taxonomy))
		if group == "" || group == "option_value" {
			return nil
		}
		if group == "category" && number(r.Parent) != 0 {
			j.issue(IssueNestedCategories, sample)
		}
		if len(scan.Slugs) >= previewIndexedTerms {
			j.issue(IssueTermCheckTruncated, sample)
			return nil
		}
		slug := string(r.Slug)
		if scan.Slugs[slug]++; scan.Slugs[slug] == 2 {
			j.issue(IssueDuplicateTermSlugs, sample)
		}
		if group == "category" {
			scan.Categories[number(r.ID)] = number(r.TermID)
			scan.Parents[number(r.TermID)] = number(r.Parent)
		}
	case "products":
		// PHP writes a product without terms as an empty list, not an object.
		var terms map[string][]int64
		if len(r.Terms) == 0 || r.Terms[0] != '{' {
			return nil
		}
		if json.Unmarshal(r.Terms, &terms) != nil {
			return sourceFailure(SourceInvalid)
		}
		var categories []int64
		for _, id := range terms["product_cat"] {
			term, known := scan.Categories[id]
			if !known {
				return nil // beyond the index, or created after the terms were read
			}
			categories = append(categories, term)
		}
		if !scan.oneBranch(categories) {
			j.issue(IssueSeveralCategoryBranches, sample)
		}
	}
	return nil
}

// add counts one page into the job's current resource and runs the checks that span records.
func (j *Job) add(r *JobResource, page sourcePage) error {
	for _, item := range page.Items {
		if j.Sitemap != nil || r.Resource == "content" || r.Resource == "products" {
			var fields map[string]json.RawMessage
			if json.Unmarshal(item, &fields) != nil {
				return sourceFailure(SourceInvalid)
			}
			var path string
			if json.Unmarshal(fields["path"], &path) == nil {
				delete(j.Sitemap, path)
			}
			for _, key := range []string{"seo_unavailable", "noindex", "custom_canonical", "language_links", "seo_review", "missing_permalink"} {
				if string(fields[key]) == "true" {
					r.Breakdown[key]++
				}
			}
		}
		sample, group, err := previewRecord(r.Resource, item)
		if err != nil {
			return err
		}
		if err = j.check(r.Resource, item, sample); err != nil {
			return err
		}
		switch r.Resource {
		case "terms":
			if group == "option_value" {
				if err := j.indexTerm(item); err != nil {
					return err
				}
			}
		case "products":
			attrs, err := j.classify(item)
			if err != nil {
				return err
			}
			attrs.counts(r.Breakdown)
			if attrs.Reason != "" {
				sample.Attributes["options"] = clip(attrs.names())
				r.Breakdown[attrs.Reason]++
				sample.Attributes["reason"] = attrs.Reason
			}
		case "variations":
			e, err := j.expand(item)
			if err != nil {
				return err
			}
			// Source count remains the number read. The breakdown also
			// reports concrete rows after overlap removal and expansion.
			r.Breakdown["variations"] += int64(e.Count)
			if e.Count > 1 {
				r.Breakdown["expanded"] += int64(e.Count)
			}
			if e.Reason != "" {
				r.Breakdown[e.Reason]++
				sample.Attributes["reason"] = e.Reason
			}
		}
		r.Count++
		r.addSample(sample)
		if group == "" {
			continue
		}
		if _, known := r.Breakdown[group]; !known && len(r.Breakdown) >= previewGroups {
			group = "other"
		}
		r.Breakdown[group]++
	}
	r.After = page.After
	r.Cursor, r.MenuOrder = page.Cursor, page.MenuOrder
	r.State = ResourceRunning
	if page.Done {
		r.State = ResourceCompleted
		if r.Resource == "content" && len(j.Sitemap) > 0 {
			r.Breakdown["sitemap_unmatched"] = int64(len(j.Sitemap))
			j.Sitemap = nil
		}
		if r.Resource == "products" {
			j.AttributeTerms = nil
		}
		if r.Resource == "variations" {
			j.OptionPlans = nil
		}
		// Drop what no later page reads.
		switch {
		case j.Scan == nil:
		case r.Resource == "terms":
			j.Scan.Slugs = nil
		case r.Resource == "products":
			j.Scan = nil
		}
	}
	return nil
}

// Keep the first exceptions in source order across pages, followed by
// the earliest ordinary samples that still fit.
func (r *JobResource) addSample(sample PreviewSample) {
	i := len(r.Samples)
	if sample.Attributes["reason"] != "" {
		i = 0
		for i < len(r.Samples) && r.Samples[i].Attributes["reason"] != "" {
			i++
		}
	}
	if i >= previewSamples {
		return
	}
	if len(r.Samples) < previewSamples {
		r.Samples = append(r.Samples, PreviewSample{})
	}
	copy(r.Samples[i+1:], r.Samples[i:])
	r.Samples[i] = sample
}
