package products

import (
	"unicode/utf8"

	"tabcommerce.io/api/internal/adminerr"
)

// ProductPublication keeps lifecycle separate from channel inclusion.
type ProductPublication struct {
	Status      string `json:"status" enum:"active,draft,archived"`
	OnlineStore bool   `json:"online_store"`
}

func validateOrganization(in ProductInput) error {
	bad := func(msg string) error {
		return &adminerr.Error{Status: 422, Code: "product_organization_invalid", Message: msg}
	}
	for _, v := range []*string{in.ProductType, in.Vendor} {
		if v != nil && utf8.RuneCountInString(*v) > 200 {
			return bad("Use at most 200 characters.")
		}
	}
	if in.Publication != nil {
		if in.Status != nil || in.CatalogVisibility != nil {
			return bad("Use publication without legacy status or visibility fields.")
		}
		if !oneOf(in.Publication.Status, "active", "draft", "archived") {
			return bad("Choose active, draft or archived.")
		}
	}
	return nil
}
