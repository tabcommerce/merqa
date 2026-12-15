package notifications

import (
	"net/url"
	"regexp"
	"strings"

	"tabcommerce.io/platform/email"
)

// UnsubscribePath is the storefront's RFC 8058 one-click route: UnsubscribePath + "reviews/" + token
// (notifications.md "One-click unsubscribe", storefront-api.openapi.yaml). Only review emails have one.
const UnsubscribePath = "/__merqa/unsubscribe/"

// UnsubscribeReviews is the only one-click kind: review invitations and reminders.
const UnsubscribeReviews = "reviews"

// pageHeaderTemplates: the templates whose page link is their List-Unsubscribe when they get no one-click URL. Only
// subscription confirmations: a review email without a one-click URL carries no unsubscribe header, so the purchase
// token in its page link never reaches a header (the body keeps the link).
var pageHeaderTemplates = map[string]bool{"subscription_confirmation": true}

// reviewTemplates: the templates whose page link can become a one-click URL.
var reviewTemplates = map[string]bool{"review_invitation": true, "review_reminder": true}

// ReviewTemplate reports whether template is a review email (invitation or reminder).
func ReviewTemplate(template string) bool { return reviewTemplates[template] }

// A sealed review token (reviewtoken): base64url, bounded so the header stays short.
var reviewToken = regexp.MustCompile(`^[A-Za-z0-9_-]{16,512}$`)

// ValidReviewToken reports whether token has the form of a review token. The form says nothing about whether
// the token was issued: only the store's review key can tell.
func ValidReviewToken(token string) bool { return reviewToken.MatchString(token) }

// OneClickPath reports whether path is exactly the one-click route: UnsubscribePath, "reviews", and one
// well-formed token segment, nothing else. The storefront password gate lets only this through.
func OneClickPath(path string) bool {
	token, ok := strings.CutPrefix(path, UnsubscribePath+UnsubscribeReviews+"/")
	return ok && ValidReviewToken(token)
}

// OneClickURL is the List-Unsubscribe URL on host for a review email's unsubscribe-only token.
func OneClickURL(host, token string) string {
	return "https://" + host + UnsubscribePath + UnsubscribeReviews + "/" + token
}

// UnsubscribeHeader is the plain List-Unsubscribe address an email of template carries when it gets no one-click
// URL: the page link itself for subscription confirmations, nothing for review emails and every other template.
func UnsubscribeHeader(template, page string) string {
	if !pageHeaderTemplates[template] || !email.ValidUnsubscribe(page) {
		return ""
	}
	return page
}

// ReviewPage is a review email's page link of the expected https shape: its host (lower case) and the token
// its fragment carries (the purchase token).
type ReviewPage struct{ Host, Token string }

// ParseReviewPage reads the page link a review email carries, when it has the shape a one-click URL can be
// built from.
func ParseReviewPage(template, page string) (ReviewPage, bool) {
	if !reviewTemplates[template] || !email.ValidUnsubscribe(page) {
		return ReviewPage{}, false
	}
	u, err := url.Parse(page)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.ForceQuery || u.Path != "/reviews/" {
		return ReviewPage{}, false
	}
	token, ok := strings.CutPrefix(u.Fragment, "unsubscribe=")
	if !ok || !ValidReviewToken(token) {
		return ReviewPage{}, false
	}
	return ReviewPage{Host: strings.ToLower(u.Hostname()), Token: token}, true
}

// UnsubscribeRequest is a recorded one-click request's Bridge credential, sealed by the Storefront for Jobs
// (oneclick_unsubscribes.sealed): the purchase the unsubscribe-only token names.
type UnsubscribeRequest struct {
	Order   int64  `json:"order"`
	Binding string `json:"binding"`
}
