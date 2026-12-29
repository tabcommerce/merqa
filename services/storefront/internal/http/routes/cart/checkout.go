package cart

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tabcommerce.io/platform/publichttp"

	"github.com/danielgtaylor/huma/v2"

	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
)

type checkoutOutput struct {
	Cookie string `header:"Set-Cookie"`
	Body   platformhttp.Envelope[storeapi.Checkout]
}
type receiptInput struct {
	Selection
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Key   string `json:"key" minLength:"1" maxLength:"64" pattern:"^[A-Za-z0-9_]+$"`
		Email string `json:"email,omitempty" maxLength:"254"`
	}
}

// The key-only forms (order-numbers.md): the key names the order, no id is sent.
type receiptKeyInput struct {
	Selection
	Body struct {
		Key   string `json:"key" minLength:"1" maxLength:"64" pattern:"^[A-Za-z0-9_]+$"`
		Email string `json:"email,omitempty" maxLength:"254"`
	}
}

// payKeyStatusInput carries the key and email in the body: a query string would put them in edge
// and origin access logs.
type payKeyStatusInput struct {
	Selection
	Body struct {
		Key   string `json:"key" minLength:"1" maxLength:"64"`
		Email string `json:"email,omitempty" maxLength:"254"`
	}
}
type payKeySubmit struct {
	Selection
	Body struct {
		Key           string             `json:"key" minLength:"1" maxLength:"64"`
		Email         string             `json:"email,omitempty" maxLength:"254"`
		PaymentMethod string             `json:"payment_method" minLength:"1" maxLength:"100"`
		PaymentData   []paymentDataEntry `json:"payment_data,omitempty" maxItems:"20"`
	}
}
type resumeInput struct {
	Selection
	Body struct {
		Key   string `json:"key,omitempty" minLength:"1" maxLength:"64"`
		Email string `json:"email,omitempty" maxLength:"254"`
	}
}
type payKeyComplete struct {
	Selection
	Body struct {
		Key   string `json:"key" minLength:"1" maxLength:"64"`
		Email string `json:"email,omitempty" maxLength:"254"`
	}
}
type receiptOutput struct {
	Robots   string `header:"X-Robots-Tag"`
	Purchase string `header:"Server-Timing"`
	Body     platformhttp.Envelope[storeapi.OrderReceived]
}
type formOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[storeapi.CheckoutForm]
}
type resultOutput struct {
	Cookies []string `header:"Set-Cookie"`
	Body    platformhttp.Envelope[storeapi.Result]
}

// completedOutput leaves the cart cookie as it is.
type completedOutput struct {
	Body platformhttp.Envelope[storeapi.Result]
}
type statusOutput struct {
	Body platformhttp.Envelope[cart.Status]
}

type checkoutRead struct {
	Selection
}
type pickupSearchInput struct {
	Selection
	RateID   string `query:"rate_id" minLength:"1" maxLength:"200"`
	Postcode string `query:"postcode" maxLength:"12"`
	City     string `query:"city" maxLength:"80"`
}
type pickupSelectInput struct {
	Selection
	Body struct {
		PackageID  string `json:"package_id" minLength:"1" maxLength:"100"`
		RateID     string `json:"rate_id" minLength:"1" maxLength:"200"`
		PointID    string `json:"point_id" minLength:"1" maxLength:"64" pattern:"^[A-Za-z0-9._:-]+$"`
		PostNumber string `json:"post_number,omitempty" maxLength:"20"`
	}
}
type pickupSearchOutput struct {
	Body platformhttp.Envelope[cart.PickupSearch]
}

type customerInput struct {
	Selection
	Body struct {
		LocationID      *string        `json:"company_location_id,omitempty" pattern:"^([1-9][0-9]{0,18})?$"`
		BillingAddress  map[string]any `json:"billing_address,omitempty" maxProperties:"40"`
		ShippingAddress map[string]any `json:"shipping_address,omitempty" maxProperties:"40"`
	}
}
type shippingInput struct {
	Selection
	Body struct {
		PackageID string `json:"package_id" minLength:"1" maxLength:"100"`
		RateID    string `json:"rate_id" minLength:"1" maxLength:"200"`
	}
}

// Pay page requests address an existing order (storefront-api "Order
// payment"): its id, the order key, and the email the shopper typed to
// verify a guest order, if any. Huma reads parameters only from a struct's
// own fields, so each input spells them out.
type payOrderSubmit struct {
	Selection
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Key           string             `json:"key" minLength:"1" maxLength:"64"`
		Email         string             `json:"email,omitempty" maxLength:"254"`
		PaymentMethod string             `json:"payment_method" minLength:"1" maxLength:"100"`
		PaymentData   []paymentDataEntry `json:"payment_data,omitempty" maxItems:"20"`
	}
}
type payOrderComplete struct {
	Selection
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		Key   string `json:"key" minLength:"1" maxLength:"64"`
		Email string `json:"email,omitempty" maxLength:"254"`
	}
}

// paymentDataEntry is one key/value of a payment component's payment_data.
// Named: Huma would otherwise generate clashing names for anonymous item types.
type paymentDataEntry struct {
	Key   string `json:"key" minLength:"1" maxLength:"100"`
	Value string `json:"value" maxLength:"4096"`
}

type submitInput struct {
	Selection
	Body struct {
		LocationID               string             `json:"company_location_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
		LocationRevision         string             `json:"company_revision,omitempty" maxLength:"19"`
		PO                       string             `json:"purchase_order,omitempty" maxLength:"100"`
		AcceptedAcknowledgements []string           `json:"accepted_acknowledgements,omitempty" maxItems:"10" uniqueItems:"true"`
		BillingAddress           map[string]any     `json:"billing_address" maxProperties:"40"`
		ShippingAddress          map[string]any     `json:"shipping_address,omitempty" maxProperties:"40"`
		CustomerNote             string             `json:"customer_note,omitempty" maxLength:"2000"`
		AdditionalFields         map[string]any     `json:"additional_fields,omitempty" maxProperties:"40"`
		PaymentMethod            string             `json:"payment_method" minLength:"1" maxLength:"100"`
		PaymentData              []paymentDataEntry `json:"payment_data,omitempty" maxItems:"20"`
		ExpectedTotal            int64              `json:"expected_total" minimum:"0"`
		Analytics                *analyticsIDs      `json:"analytics,omitempty"`
	}
}

// analyticsIDs is deprecated v1 input retained for compatibility; it is ignored.
// Previously used for server-side purchase
// (packages/contracts/analytics.md); malformed ids are refused here.
type analyticsIDs struct {
	ClientID  string `json:"client_id" pattern:"^[0-9]{1,20}\\.[0-9]{1,20}$"`
	SessionID string `json:"session_id,omitempty" pattern:"^[0-9]{1,20}$"`
	Consent   string `json:"consent" enum:"granted,denied"`
}

// values checks what Huma cannot express for free-form maps: each value is
// a string of at most max characters or a boolean.
func values(field string, m map[string]any, max int) error {
	for key, v := range m {
		switch v := v.(type) {
		case bool:
		case string:
			if utf8.RuneCountInString(v) <= max {
				continue
			}
			return huma.Error422UnprocessableEntity("Request validation failed", &huma.ErrorDetail{Location: "body." + field + "." + key, Message: fmt.Sprintf("expected at most %d characters", max)})
		default:
			return huma.Error422UnprocessableEntity("Request validation failed", &huma.ErrorDetail{Location: "body." + field + "." + key, Message: "expected a string or a boolean"})
		}
	}
	return nil
}

func registerCheckout(api huma.API, svc *cart.Service, logger *slog.Logger, cookie func(string) string, failure func(context.Context, error) error, visit func(context.Context, Selection) cart.Visit) {
	// Every checkout failure answers with a contract code (storefront-api CheckoutError).
	fail := func(ctx context.Context, err error) error {
		var e *storeapi.CheckoutError
		var be *storeapi.Error
		switch {
		case errors.Is(err, publichttp.ErrHostBusy):
			ctx.Value(requestKey{}).(request).header("X-Merqa-Busy", "origin")
			e = &storeapi.CheckoutError{Status: 503, Code: "checkout_capacity_busy", Message: "This request was not sent. Please try again in a moment.", RetryAfter: 1}
		case errors.As(err, &e):
			if errors.Is(err, cart.ErrStockUnassigned) {
				logger.WarnContext(ctx, "checkout stock allocation failed", "error", err)
			}
		case errors.Is(err, cart.ErrSignedOut):
			e = &storeapi.CheckoutError{Status: 409, Code: "cart_expired", Message: "You have been signed out. Reload your cart before trying again.", SessionEnded: true}
		case errors.As(err, &be) && be.Status >= 400 && be.Status < 500:
			// A refusal of the cart itself (an unknown order, a line that is gone) keeps its status and code.
			e = &storeapi.CheckoutError{Status: be.Status, Code: be.Code, Message: be.Message, Fields: be.Errors}
		case errors.Is(err, sites.ErrUnknownHost), errors.Is(err, sites.ErrPreviewExpired), errors.Is(err, cart.ErrMarket):
			return failure(ctx, err)
		default:
			// Never log the error text: it can carry cart or customer data.
			logger.WarnContext(ctx, "checkout unavailable", "error_type", fmt.Sprintf("%T", err))
			e = &storeapi.CheckoutError{Status: 503, Code: "checkout_unavailable", Message: "Checkout is temporarily unavailable. Please try again."}
		}
		if e.Code == "cart_expired" {
			ctx.Value(requestKey{}).(request).clear(e.SessionEnded)
		}
		details := make([]platformhttp.ErrorDetail, 0, len(e.Fields)+1)
		var declined *cart.PurchaseDecline
		if errors.As(err, &declined) {
			details = append(details, platformhttp.ErrorDetail{Field: "payment", Message: e.Message, Details: map[string]any{"contract_id": declined.ContractID.String()}})
		}
		for _, f := range e.Fields {
			details = append(details, platformhttp.ErrorDetail{Field: f.Field, Message: f.Message})
		}
		if e.RetryAfter > 0 {
			field := e.RetryField
			if field == "" {
				field = "payment"
			}
			ctx.Value(requestKey{}).(request).header("Retry-After", strconv.Itoa(e.RetryAfter))
			details = append(details, platformhttp.ErrorDetail{Field: field, Message: e.Message, Details: map[string]any{"retry_after": e.RetryAfter}})
		}
		return platformhttp.NewHumaError(e.Status, e.Code, e.Message, details...)
	}
	data := func(ctx context.Context, out *storeapi.Checkout, token string, err error) (*checkoutOutput, error) {
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &checkoutOutput{cookie(token), platformhttp.Data(*out)}, nil
	}
	op := func(id, method, path string, maxBody int64) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/storefront/v1/" + path, MaxBodyBytes: maxBody}
	}

	registerPurchases(api, svc, fail, visit)

	receipt := func(ctx context.Context, sel Selection, id int64, key, email string) (*receiptOutput, error) {
		out, err := svc.Receipt(ctx, visit(ctx, sel), id, key, email)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &receiptOutput{"noindex", receiptPurchase(out, time.Now()), platformhttp.Data(*out)}, nil
	}
	huma.Register(api, op("getOrderReceiptByKey", "POST", "orders/receipt", 2048), func(ctx context.Context, in *receiptKeyInput) (*receiptOutput, error) {
		return receipt(ctx, in.Selection, 0, in.Body.Key, in.Body.Email)
	})
	// Deprecated: addresses issued before key-only links; the id must belong to the key.
	huma.Register(api, op("getOrderReceipt", "POST", "orders/{id}/receipt", 2048), func(ctx context.Context, in *receiptInput) (*receiptOutput, error) {
		return receipt(ctx, in.Selection, in.ID, in.Body.Key, in.Body.Email)
	})
	huma.Register(api, op("getCheckoutForm", "GET", "checkout/form", 8192), func(ctx context.Context, in *Selection) (*formOutput, error) {
		form, err := svc.CheckoutForm(ctx, visit(ctx, *in))
		if err != nil {
			return nil, fail(ctx, err)
		}
		// Not tied to the cart: the browser may keep it for five minutes.
		return &formOutput{"private, max-age=300", platformhttp.Data(*form)}, nil
	})
	huma.Register(api, op("getCheckout", "GET", "checkout", 8192), func(ctx context.Context, in *checkoutRead) (*checkoutOutput, error) {
		out, token, err := svc.Checkout(ctx, visit(ctx, in.Selection))
		return data(ctx, out, token, err)
	})
	huma.Register(api, op("getCheckoutPickupPoints", "GET", "checkout/pickup-points", 4096), func(ctx context.Context, in *pickupSearchInput) (*pickupSearchOutput, error) {
		if !in.Selection.pickup() {
			return nil, fail(ctx, &storeapi.CheckoutError{Status: 404, Code: "pickup_rate_unavailable", Message: "This delivery option is not available for your cart."})
		}
		out, err := svc.SearchPickupPoints(ctx, visit(ctx, in.Selection), in.RateID, strings.TrimSpace(in.Postcode), strings.TrimSpace(in.City))
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &pickupSearchOutput{platformhttp.Data(*out)}, nil
	})
	huma.Register(api, op("selectCheckoutPickupPoint", "PUT", "checkout/pickup-point", 4096), func(ctx context.Context, in *pickupSelectInput) (*checkoutOutput, error) {
		if !in.Selection.pickup() {
			return nil, fail(ctx, &storeapi.CheckoutError{Status: 404, Code: "pickup_rate_unavailable", Message: "This delivery option is not available for your cart."})
		}
		out, token, err := svc.SelectPickupPoint(ctx, visit(ctx, in.Selection), in.Body.PackageID, in.Body.RateID, in.Body.PointID, in.Body.PostNumber)
		return data(ctx, out, token, err)
	})
	huma.Register(api, op("updateCheckoutCustomer", "PUT", "checkout/customer", 16384), func(ctx context.Context, in *customerInput) (*checkoutOutput, error) {
		for _, check := range []error{values("billing_address", in.Body.BillingAddress, 500), values("shipping_address", in.Body.ShippingAddress, 500)} {
			if check != nil {
				return nil, check
			}
		}
		out, token, err := svc.UpdateCustomer(ctx, visit(ctx, in.Selection), storeapi.CustomerInput{LocationID: in.Body.LocationID, BillingAddress: in.Body.BillingAddress, ShippingAddress: in.Body.ShippingAddress})
		return data(ctx, out, token, err)
	})
	huma.Register(api, op("selectCheckoutShipping", "PUT", "checkout/shipping", 8192), func(ctx context.Context, in *shippingInput) (*checkoutOutput, error) {
		out, token, err := svc.SelectShippingFor(ctx, visit(ctx, in.Selection), in.Body.PackageID, in.Body.RateID, in.Selection.pickup())
		return data(ctx, out, token, err)
	})
	huma.Register(api, op("submitCheckout", "POST", "checkout", 128<<10), func(ctx context.Context, in *submitInput) (*resultOutput, error) {
		b := in.Body
		for _, check := range []error{values("billing_address", b.BillingAddress, 500), values("shipping_address", b.ShippingAddress, 500), values("additional_fields", b.AdditionalFields, 2000)} {
			if check != nil {
				return nil, check
			}
		}
		submit := storeapi.SubmitInput{PO: b.PO, LocationID: b.LocationID, LocationRevision: b.LocationRevision, AcceptedAcknowledgements: b.AcceptedAcknowledgements, BillingAddress: b.BillingAddress, ShippingAddress: b.ShippingAddress, CustomerNote: b.CustomerNote,
			AdditionalFields: b.AdditionalFields, PaymentMethod: b.PaymentMethod, ExpectedTotal: b.ExpectedTotal}
		for _, kv := range b.PaymentData {
			submit.PaymentData = append(submit.PaymentData, storeapi.KeyValue{Key: kv.Key, Value: kv.Value})
		}
		out, token, err := svc.Submit(ctx, visit(ctx, in.Selection), submit)
		if err != nil {
			return nil, fail(ctx, err)
		}
		cookies := []string{cookie(token)}
		if out.WithdrawalCookie != "" {
			cookies = append(cookies, out.WithdrawalCookie)
		}
		return &resultOutput{cookies, platformhttp.Data(*out)}, nil
	})
	huma.Register(api, op("resumeCheckoutPayment", "POST", "checkout/payment/resume", 1024), func(ctx context.Context, in *resumeInput) (*completedOutput, error) {
		out, err := svc.ResumePayment(ctx, visit(ctx, in.Selection), in.Body.Key, in.Body.Email)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &completedOutput{platformhttp.Data(*out)}, nil
	})
	// Completion reads the original order. Only financial resume may write.
	huma.Register(api, op("completeCheckoutPayment", "POST", "checkout/payment", 1024), func(ctx context.Context, in *Selection) (*resultOutput, error) {
		out, token, err := svc.CompletePayment(ctx, visit(ctx, *in))
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &resultOutput{[]string{cookie(token)}, platformhttp.Data(*out)}, nil
	})
	// Paying for an existing order on its pay page: by key (orders/pay), or by id and key from older pages.
	pay := func(ctx context.Context, sel Selection, id int64, key, email, method string, entries []paymentDataEntry) (*resultOutput, error) {
		var data []storeapi.KeyValue
		for _, kv := range entries {
			data = append(data, storeapi.KeyValue{Key: kv.Key, Value: kv.Value})
		}
		out, token, err := svc.PayOrder(ctx, visit(ctx, sel), id, key, email, method, data)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &resultOutput{[]string{cookie(token)}, platformhttp.Data(*out)}, nil
	}
	complete := func(ctx context.Context, sel Selection, id int64, key string) (*completedOutput, error) {
		out, err := svc.CompleteOrderPayment(ctx, visit(ctx, sel), id, key)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &completedOutput{platformhttp.Data(*out)}, nil
	}
	payStatus := func(ctx context.Context, sel Selection, id int64, key, email string) (*statusOutput, error) {
		out, err := svc.PayStatus(ctx, visit(ctx, sel), id, key, email)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &statusOutput{platformhttp.Data(*out)}, nil
	}
	huma.Register(api, op("payOrderByKey", "POST", "orders/pay", 32<<10), func(ctx context.Context, in *payKeySubmit) (*resultOutput, error) {
		return pay(ctx, in.Selection, 0, in.Body.Key, in.Body.Email, in.Body.PaymentMethod, in.Body.PaymentData)
	})
	huma.Register(api, op("completeOrderPaymentByKey", "POST", "orders/pay/complete", 1024), func(ctx context.Context, in *payKeyComplete) (*completedOutput, error) {
		return complete(ctx, in.Selection, 0, in.Body.Key)
	})
	huma.Register(api, op("getOrderPayStatusByKey", "POST", "orders/pay/status", 2048), func(ctx context.Context, in *payKeyStatusInput) (*statusOutput, error) {
		return payStatus(ctx, in.Selection, 0, in.Body.Key, in.Body.Email)
	})
	huma.Register(api, op("payOrder", "POST", "orders/{id}/pay", 32<<10), func(ctx context.Context, in *payOrderSubmit) (*resultOutput, error) {
		return pay(ctx, in.Selection, in.ID, in.Body.Key, in.Body.Email, in.Body.PaymentMethod, in.Body.PaymentData)
	})
	huma.Register(api, op("completeOrderPayment", "POST", "orders/{id}/pay/complete", 1024), func(ctx context.Context, in *payOrderComplete) (*completedOutput, error) {
		return complete(ctx, in.Selection, in.ID, in.Body.Key)
	})
	huma.Register(api, op("getCheckoutStatus", "GET", "checkout/status", 8192), func(ctx context.Context, in *Selection) (*statusOutput, error) {
		out, err := svc.Status(ctx, visit(ctx, *in))
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &statusOutput{platformhttp.Data(*out)}, nil
	})
}
