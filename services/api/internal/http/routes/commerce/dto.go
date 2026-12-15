package commerce

type CommerceChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}
type CommerceField struct {
	ID               string           `json:"id"`
	Label            string           `json:"label"`
	Help             string           `json:"help"`
	Type             string           `json:"type"`
	Value            string           `json:"value"`
	DefaultValue     *string          `json:"default_value,omitempty" nullable:"false" doc:"Privacy notice fields only. WooCommerce reset text in the store language with policy placeholders intact."`
	PublicationState string           `json:"publication_state,omitempty" enum:"public,protected,unpublished,none"`
	PreviewURL       string           `json:"preview_url,omitempty" doc:"Image fields: the attachment's medium-size URL"`
	Readonly         bool             `json:"readonly"`
	Choices          []CommerceChoice `json:"choices"`
}
type CommerceSnapshot struct {
	Group   string          `json:"group"`
	Version string          `json:"version"`
	Fields  []CommerceField `json:"fields"`
}
type CommerceMutation struct {
	ConfirmCurrencyChange bool              `json:"confirm_currency_change,omitempty"`
	Version               string            `json:"expected_version" minLength:"1" maxLength:"100"`
	Key                   string            `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	Values                map[string]string `json:"values" maxProperties:"150" doc:"Privacy notice values allow strong, em, br, a href (HTTP, HTTPS, mailto, tel or relative path), newlines, [privacy_policy] and [terms]. Editor p and div boundaries become blank lines and br becomes a newline in Woo."`
}

// CheckoutFieldLayout is the store's arrangement of additional checkout fields.
type CheckoutFieldLayout struct {
	Order  []string `json:"order" maxItems:"40" doc:"Field ids shown first within their location, in this order"`
	Hidden []string `json:"hidden" maxItems:"40" doc:"Optional, non-conditional field ids the checkout hides"`
}
