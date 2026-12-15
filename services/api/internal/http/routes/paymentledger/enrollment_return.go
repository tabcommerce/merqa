package paymentledger

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
)

// This cookie locates an attempt, never authorizes it. Even a forged locator
// must pass current store ownership and the payment process's session/state fence.
type enrollmentLocator struct {
	Store, Request                 uuid.UUID
	Provider, Mode, Account, State string
	Consent                        bool
}

// EnrollmentCookieName carries one payment authorization ceremony across the provider's return.
const EnrollmentCookieName = "__Host-merqa_enrollment"

func ceremonyCookie(c ledger.EnrollmentCommand, state string) *http.Cookie {
	l := enrollmentLocator{c.Store, c.Request, c.Provider, c.Mode, c.Account, state, c.Consent}
	v, _ := json.Marshal(l)
	return &http.Cookie{Name: EnrollmentCookieName, Value: base64.RawURLEncoding.EncodeToString(v), Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: 600}
}

func RegisterEnrollmentReturn(api huma.API, client *ledger.AdminClient, source EnrollmentSource, resolve identity.Resolver) {
	type input struct {
		Cookie      string `cookie:"__Host-merqa_enrollment"`
		State       string `query:"state"`
		Code        string `query:"code"`
		Refused     string `query:"error"`
		Permissions string `query:"permissionsGranted"`
		Consent     string `query:"consentStatus"`
	}
	type output struct {
		Location string       `header:"Location"`
		Referrer string       `header:"Referrer-Policy"`
		Cache    string       `header:"Cache-Control"`
		Cookie   *http.Cookie `header:"Set-Cookie"`
	}
	huma.Register(api, huma.Operation{OperationID: "returnPaymentEnrollment", Method: "GET", Path: "/api/v1/payment-enrollments/return", Summary: "Complete owner payment authorization after provider return", Tags: []string{"payments"}, DefaultStatus: 303, Errors: []int{401, 403, 503}}, func(ctx context.Context, in *input) (*output, error) {
		denied := huma.Error403Forbidden("original owner enrollment required")
		session, ok := identity.Session(ctx)
		if !ok {
			return nil, huma.Error401Unauthorized("sign in with the original owner session")
		}
		var l enrollmentLocator
		raw, err := base64.RawURLEncoding.Strict().DecodeString(in.Cookie)
		if err != nil || len(raw) > 1024 || json.Unmarshal(raw, &l) != nil || l.Request == uuid.Nil || l.Store == uuid.Nil || len(in.State) != 43 || l.State != in.State || len(in.Code) > 256 || (in.Refused != "" && in.Code != "") || resolve == nil || source == nil {
			return nil, denied
		}
		a, err := resolve(ctx, session, l.Store)
		user, _ := identity.User(ctx)
		if err != nil || a.UserID != user || a.Role != "owner" || a.StoreID != l.Store {
			return nil, denied
		}
		src, host, err := source(ctx, l.Store)
		if err != nil {
			return nil, denied
		}
		sum := sha256.Sum256([]byte(session))
		cmd := ledger.EnrollmentCommand{Store: l.Store, Owner: user, Session: hex.EncodeToString(sum[:]), Request: l.Request, Account: l.Account, Mode: l.Mode, Provider: l.Provider, State: l.State, Proof: in.Code, Consent: l.Consent, Source: src, Host: host}
		op := "finish"
		if in.Refused != "" || (l.Provider == "paypal" && ((in.Permissions != "" && in.Permissions != "true") || (in.Consent != "" && in.Consent != "true"))) {
			op = "cancel"
			cmd.Proof = ""
		} else if _, ok := enrollmentProof(l.Provider, EnrollmentFinish{Code: in.Code}); !ok {
			return nil, denied
		}
		_, err = client.Enroll(ctx, op, cmd)
		if errors.Is(err, ledger.ErrAdminDenied) {
			return nil, denied
		}
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("check the original enrollment receipt")
		}
		cookie := ceremonyCookie(cmd, "")
		cookie.MaxAge = -1
		cookie.Value = ""
		return &output{Location: "/settings/payments", Cache: "private, no-store", Referrer: "no-referrer", Cookie: cookie}, nil
	})
}
