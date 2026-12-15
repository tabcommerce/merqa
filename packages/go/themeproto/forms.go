package themeproto

// FormPreviewFixture is an evaluator-owned state, not a provider response. It is
// never populated from URL parameters or theme globals. Output must identify it
// as a fixture and cannot be indexed as Shopify delivery evidence.
type FormPreviewFixture struct {
	Type               string
	ID                 string
	Fields             map[string]string
	Errors             []FormPreviewError
	PostedSuccessfully bool
}

type FormPreviewError struct{ Field, Message, TranslatedField string }

// LiveForm is a customer account form the storefront handles for real
// (packages/contracts/customer-account-pages.md): the server, not the theme,
// names where it posts and what state it shows after a post.
type LiveForm struct {
	// Action is the site path the form posts to.
	Action string
	// ID replaces the form type as the element id when the theme gives none.
	ID string
	// Hidden fields the form carries (a reset link's key and login).
	Hidden map[string]string
	// ReturnTo is printed as return_to when the theme gives none.
	ReturnTo string
	// Fields refill what the shopper typed (never passwords).
	Fields             map[string]string
	Errors             []FormPreviewError
	PostedSuccessfully bool
}
