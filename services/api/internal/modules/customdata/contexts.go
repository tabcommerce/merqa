package customdata

import "encoding/json"

type CDContextPage struct {
	Handle string     `json:"handle,omitempty" pattern:"^(|[a-z0-9][a-z0-9_-]{0,99})$"`
	SEO    *CDPageSEO `json:"seo,omitempty"`
}
type CDContextPatchRequest struct {
	Page *CDContextPage `json:"page,omitempty"`
	CDMetafieldsPatchRequest
	Market                 string `json:"market" maxLength:"64"`
	Locale                 string `json:"locale" maxLength:"32"`
	ExpectedSourceRevision string `json:"expected_source_revision" pattern:"^[a-f0-9]{64}$"`
}
type CDContextResult struct {
	PageAllowed    bool                       `json:"page_allowed"`
	Page           CDContextPage              `json:"page"`
	OwnerType      string                     `json:"owner_type"`
	OwnerID        string                     `json:"owner_id"`
	Market         string                     `json:"market"`
	Locale         string                     `json:"locale"`
	Revision       string                     `json:"revision"`
	SchemaRevision string                     `json:"schema_revision"`
	SourceRevision string                     `json:"source_revision"`
	Fields         []CDFieldDefinition        `json:"fields"`
	Source         map[string]json.RawMessage `json:"source"`
	Values         map[string]json.RawMessage `json:"values"`
	Effective      map[string]json.RawMessage `json:"effective"`
	SourceDigests  map[string]string          `json:"source_digests"`
	Outdated       map[string]bool            `json:"outdated"`
}
