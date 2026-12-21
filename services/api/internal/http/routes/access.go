package routes

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
)

// Access is what an Admin API operation needs before its handler runs.
type Access int

const (
	// RequireStore is the default: a session and a store the user belongs to
	// (identity.Store). New operations get it without opting in.
	RequireStore Access = iota
	// RequireSession needs a signed-in user but no store.
	RequireSession
	// Public lets anonymous requests through; the handler authenticates them
	// another way (bearer device token, provider signature, OAuth state) or
	// they are meant for visitors.
	Public
)

// operationAccess is the one list of Admin operations that do not require a
// store, so the exemptions stay reviewable in one place.
var operationAccess = func() map[string]Access {
	groups := map[Access]string{
		RequireSession: "getAccount updateAccount listStores createStore getStoreSetup acceptTeamInvitation " +
			// The v2 provider return independently rechecks current ownership of its ceremony's store.
			"returnPaymentEnrollment " +
			// Device approval in the browser reads and revokes the user's own devices.
			"inspectDeveloperAuthorization listDeveloperDevices revokeDeveloperDevice",
		Public: "completeWooAuthorization getHealth getInstance signUp signIn signOut requestAccountRecovery resetAccountPassword requestAccountVerification verifyAccountEmail " +
			// Theme CLI: device authorization and developer bearer tokens.
			"startDeveloperAuthorization exchangeDeveloperAuthorization refreshDeveloperAuthorization getDeveloperIdentity logoutDeveloperDevice " +
			"reviewDeveloperPublication publishDeveloperTheme getDeveloperPublication createDeveloperRevisionPreview getDeveloperRuntime " +
			"prepareDeveloperUpload putDeveloperUploadBlob commitDeveloperUpload getDeveloperUpload abortDeveloperUpload " +
			"getDeveloperPageData getDeveloperMarkets queryDeveloperProducts listDeveloperPublicReviews searchDeveloperResources lookupDeveloperResources uploadDeveloperMedia " +
			"listDeveloperCustomDataDefinitions getDeveloperCustomDataDefinition listDeveloperCustomDataFields listDeveloperCustomDataEntries getDeveloperCustomDataEntry " +
			"listDeveloperThemes listDeveloperThemeHistory getDeveloperRevision getDeveloperRevisionFile restoreDeveloperRevision listDeveloperFonts lookupDeveloperFonts developerFontFaces",
	}
	out := map[string]Access{}
	for access, ids := range groups {
		for _, id := range strings.Fields(ids) {
			out[id] = access
		}
	}
	return out
}()

// OperationAccess is what the operation needs; RequireStore unless listed.
func OperationAccess(operationID string) Access { return operationAccess[operationID] }

// PublicOperations lists the operations anonymous requests reach, sorted.
func PublicOperations() []string {
	var out []string
	for id, access := range operationAccess {
		if access == Public {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// requireIdentity refuses a request before its handler runs unless it carries
// what the operation needs: 401 without a session, 400 without the store
// header, 403 for a store the user does not belong to. Handlers keep their own
// identity checks; this is the default for routes that forget one.
func requireIdentity(ctx huma.Context, next func(huma.Context)) {
	var err error
	switch OperationAccess(ctx.Operation().OperationID) {
	case Public:
		next(ctx)
		return
	case RequireSession:
		if _, ok := identity.Support(ctx.Context()); !ok {
			_, err = identity.User(ctx.Context())
		}
	default:
		_, err = identity.Store(ctx.Context())
	}
	if err == nil {
		next(ctx)
		return
	}
	status := http.StatusUnauthorized
	if e, ok := err.(huma.StatusError); ok {
		status = e.GetStatus()
	}
	ctx.SetHeader("Cache-Control", "private, no-store")
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(status)
	_ = json.NewEncoder(ctx.BodyWriter()).Encode(err)
}
