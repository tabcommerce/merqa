package data

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	themerefs "tabcommerce.io/themeproto/refs"
)

var marketName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
var localeName = regexp.MustCompile(`^[A-Za-z_]{2,20}$`)

// ValidateContext accepts only market identifiers, never an origin or credential.
func ValidateContext(c Context) error {
	if c.Market == "" && c.Locale == "" {
		return nil
	}
	if !marketName.MatchString(c.Market) || !localeName.MatchString(c.Locale) {
		return fmt.Errorf("invalid market context")
	}
	return nil
}
func ValidateQuery(q ProductQuery) error {
	if utf8.RuneCountInString(q.Search) > 100 || q.Collection < 0 || q.Page < 0 || q.Page > 1000 || q.PerPage < 0 || q.PerPage > 48 || len(q.Filters) > 10 {
		return fmt.Errorf("invalid public product query")
	}
	for _, f := range q.Filters {
		if len(f.Key) == 0 || utf8.RuneCountInString(f.Key) > 160 || len(f.Values) > 50 || len(f.Min) > 40 || len(f.Max) > 40 {
			return fmt.Errorf("invalid product filter")
		}
		for _, v := range f.Values {
			if utf8.RuneCountInString(v) > 255 {
				return fmt.Errorf("filter value too long")
			}
		}
	}
	return nil
}
func ValidatePageRequest(r PageDataRequest) error {
	switch r.Route.Kind {
	case "index", "product", "collection", "shop", "page", "metaobject":
	default:
		return fmt.Errorf("route is not public")
	}
	p := r.Route.Path
	if utf8.RuneCountInString(p) > 400 || strings.ContainsAny(p, "\\\x00\r\n:?#") || strings.HasPrefix(p, "/") {
		return fmt.Errorf("invalid content path")
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." {
			return fmt.Errorf("invalid content path")
		}
	}
	if r.Route.Page < 0 || r.Route.Page > 1000 || len(r.Refs) > 200 || r.CollectionProducts < 0 || r.CollectionProducts > 24 || r.PerPage < 0 || r.PerPage > 48 {
		return fmt.Errorf("public page budget exceeded")
	}
	for _, ref := range r.Refs {
		switch ref.Kind {
		case "product", "collection", "page", "menu", "image", "blog":
		default:
			return fmt.Errorf("resource is not public")
		}
		id, err := strconv.ParseUint(ref.ID, 10, 63)
		if err != nil || id == 0 {
			return fmt.Errorf("invalid public resource identity")
		}
	}
	if r.Query != nil {
		if err := ValidateQuery(*r.Query); err != nil {
			return err
		}
	}
	if r.DataPlan != nil {
		if r.DataPlan.Version != 1 || len(r.DataPlan.Selections) > 200 {
			return fmt.Errorf("unsupported public data plan")
		}
		for _, selection := range r.DataPlan.Selections {
			if err := themerefs.ValidateDataSelection(selection); err != nil {
				return err
			}
		}
	}
	return nil
}

type ReviewRequest struct {
	ProductID int64 `json:"product_id" minimum:"1"`
	Page      int   `json:"page,omitempty" minimum:"0" maximum:"1000"`
	Rating    int   `json:"rating,omitempty" minimum:"0" maximum:"5"`
	MediaOnly bool  `json:"media_only,omitempty"`
}

const DevelopmentSchemaVersion = 1

type DevelopmentVersion struct {
	ProtocolVersion int `json:"protocol_version" enum:"1"`
	SchemaVersion   int `json:"schema_version" enum:"1"`
}
type DevelopmentPageRequest struct {
	DevelopmentVersion
	Context Context         `json:"context"`
	Request PageDataRequest `json:"request"`
}
type DevelopmentProductRequest struct {
	DevelopmentVersion
	Context Context      `json:"context"`
	Request ProductQuery `json:"request"`
}
type DevelopmentReviewRequest struct {
	DevelopmentVersion
	Request ReviewRequest `json:"request"`
}
type DevelopmentResult[T any] struct {
	SchemaVersion int `json:"schema_version"`
	Value         T   `json:"value"`
}
