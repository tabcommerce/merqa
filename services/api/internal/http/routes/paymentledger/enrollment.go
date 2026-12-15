package paymentledger

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/payments"
)

type EnrollmentSource func(context.Context, uuid.UUID) (string, string, error)
type EnrollmentPath struct {
	Provider string `path:"provider" enum:"stripe,mollie,paypal"`
	Mode     string `path:"mode" enum:"test,live"`
}
type EnrollmentRef struct {
	Request uuid.UUID `json:"request_id" format:"uuid"`
	Account string    `json:"account" pattern:"^[A-Za-z0-9_-]{1,200}$"`
}
type EnrollmentStart struct {
	EnrollmentRef
	Consent bool `json:"share_data_consent,omitempty"`
}
type EnrollmentFinish struct {
	EnrollmentStart
	State  string `json:"state" pattern:"^[A-Za-z0-9_-]{43}$"`
	Code   string `json:"code,omitempty" maxLength:"256"`
	Sealed string `json:"sealed_key,omitempty" maxLength:"4096"`
}
type EnrollmentActivation struct {
	EnrollmentReceipt
	PublishableKey string `json:"publishable_key,omitempty" maxLength:"249" doc:"Stripe publishable key for an OSS restricted-key enrollment."`
}

type EnrollmentReceipt struct {
	Request    uuid.UUID `json:"request_id,omitempty" format:"uuid"`
	Generation string    `json:"generation,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	Account    string    `json:"account" pattern:"^[A-Za-z0-9_-]{1,200}$"`
	Source     string    `json:"source" pattern:"^[a-f0-9]{64}$"`
}
type enrollmentInput[T any] struct {
	EnrollmentPath
	Body T
}
type enrollmentOutput struct {
	Cache  string       `header:"Cache-Control"`
	Cookie *http.Cookie `header:"Set-Cookie"`
	Body   platformhttp.Envelope[ledger.EnrollmentResult]
}

func RegisterEnrollment(api huma.API, client *ledger.AdminClient, source EnrollmentSource) {
	op := func(name, action, summary string) huma.Operation {
		return huma.Operation{OperationID: name + "PaymentEnrollment", Method: "POST", Path: "/api/v1/payment-enrollments/{provider}/{mode}/" + action, Summary: summary, Tags: []string{"payments"}, Errors: []int{401, 403, 422, 503}, MaxBodyBytes: 8192}
	}
	run := func(ctx context.Context, action string, path EnrollmentPath, b EnrollmentReceipt, state, proof string, consent bool) (*enrollmentOutput, error) {
		a, err := identity.Access(ctx)
		if err != nil {
			return nil, err
		}
		session, ok := identity.Session(ctx)
		if !ok || a.Role != "owner" {
			return nil, huma.Error403Forbidden("store owner session required")
		}
		sum := sha256.Sum256([]byte(session))
		c := ledger.EnrollmentCommand{Store: a.StoreID, Owner: a.UserID, Session: hex.EncodeToString(sum[:]), Request: b.Request, Generation: b.Generation, Account: b.Account, Mode: path.Mode, Provider: path.Provider, Source: b.Source, State: state, Proof: proof, Consent: consent}
		if action == "activate" {
			c.CheckoutKey = proof
			c.Proof = ""
		}
		if action == "start" || action == "finish" || action == "activate" {
			if source == nil {
				return nil, huma.Error503ServiceUnavailable("payment pairing unavailable")
			}
			c.Source, c.Host, err = source(ctx, a.StoreID)
			if err != nil || action == "activate" && c.Source != b.Source {
				return nil, huma.Error403Forbidden("verified v2 pairing required")
			}
		}
		res, err := client.Enroll(ctx, action, c)
		if errors.Is(err, ledger.ErrAdminDenied) {
			return nil, huma.Error403Forbidden("original enrollment rejected")
		}
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("enrollment unavailable; check the original receipt")
		}
		out := &enrollmentOutput{Cache: "private, no-store", Body: platformhttp.Data(res)}
		if action == "start" && res.AuthorizeURL != "" {
			out.Cookie = ceremonyCookie(c, res.State)
		}
		return out, nil
	}
	huma.Register(api, op("start", "start", "Start owner authorization for an original payment account"), func(ctx context.Context, in *enrollmentInput[EnrollmentStart]) (*enrollmentOutput, error) {
		return run(ctx, "start", in.EnrollmentPath, EnrollmentReceipt{Request: in.Body.Request, Account: in.Body.Account}, "", "", in.Body.Consent)
	})
	huma.Register(api, op("finish", "finish", "Verify the original provider account and save its grant"), func(ctx context.Context, in *enrollmentInput[EnrollmentFinish]) (*enrollmentOutput, error) {
		b := in.Body
		proof, ok := enrollmentProof(in.Provider, b)
		if !ok {
			return nil, huma.Error422UnprocessableEntity("expected an authorization code or sealed enrollment")
		}
		return run(ctx, "finish", in.EnrollmentPath, EnrollmentReceipt{Request: b.Request, Account: b.Account}, b.State, proof, b.Consent)
	})
	huma.Register(api, op("activate", "activate", "Select the original payment account for checkout"), func(ctx context.Context, in *enrollmentInput[EnrollmentActivation]) (*enrollmentOutput, error) {
		return run(ctx, "activate", in.EnrollmentPath, in.Body.EnrollmentReceipt, "", in.Body.PublishableKey, false)
	})
	for _, action := range []string{"status", "revoke", "disable"} {
		huma.Register(api, op(action, action, map[string]string{"activate": "Select the original payment account for checkout", "disable": "Disable checkout for the original payment generation", "status": "Read the original grant's local availability", "revoke": "Revoke only the original local payment grant"}[action]), func(ctx context.Context, in *enrollmentInput[EnrollmentReceipt]) (*enrollmentOutput, error) {
			return run(ctx, action, in.EnrollmentPath, in.Body, "", "", false)
		})
	}
}

// ServeEnrollment is registered on the independent loopback listener only.
func ServeEnrollment(svc *ledger.Enrollment, op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		tag, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Signature ")
		sig, err := base64.RawURLEncoding.Strict().DecodeString(tag)
		if !ok || err != nil || len(sig) != ed25519.SignatureSize {
			w.WriteHeader(403)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 12<<10))
		if err != nil || r.URL.RawQuery != "" {
			w.WriteHeader(400)
			return
		}
		v, err := svc.Signed(r.Context(), op, raw, sig)
		switch {
		case errors.Is(err, ledger.ErrAdminDenied), errors.Is(err, payments.ErrInvalid), errors.Is(err, payments.ErrMismatch), errors.Is(err, payments.ErrUnauthorized):
			w.WriteHeader(403)
		case err != nil:
			w.WriteHeader(503)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
	}
}

func RegisterEnrollmentList(api huma.API, reader ledger.ReceiptReader) {
	type output struct {
		Cache string `header:"Cache-Control"`
		Body  platformhttp.Envelope[[]ledger.PaymentAccount]
	}
	huma.Register(api, huma.Operation{OperationID: "listPaymentEnrollments", Method: "GET", Path: "/api/v1/payment-enrollments", Summary: "List the store owner's payment accounts", Tags: []string{"payments"}}, func(ctx context.Context, _ *struct{}) (*output, error) {
		a, err := identity.Access(ctx)
		if err != nil {
			return nil, err
		}
		if _, ok := identity.Session(ctx); !ok || a.Role != "owner" && a.Role != "support" {
			return nil, huma.Error403Forbidden("store owner session required")
		}
		rows, err := reader.Accounts(ctx, a.StoreID)
		if err != nil {
			return nil, err
		}
		if a.Role == "support" {
			for i, r := range rows {
				rows[i] = ledger.PaymentAccount{Provider: r.Provider, Mode: r.Mode, State: r.State, CheckoutSelection: r.CheckoutSelection}
			}
		}
		return &output{Cache: "private, no-store", Body: platformhttp.Data(rows)}, nil
	})
}
