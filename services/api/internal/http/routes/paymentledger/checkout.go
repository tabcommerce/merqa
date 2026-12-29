package paymentledger

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	domain "tabcommerce.io/domain/payments"
)

var checkoutCardMethod = regexp.MustCompile(`^pm_[A-Za-z0-9_-]{1,197}$`)

func validCheckoutTender(provider, method string) bool {
	switch provider {
	case "stripe":
		return checkoutCardMethod.MatchString(method)
	case "paypal", "mollie":
		return method == ""
	}
	return false
}

type CheckoutHandler struct {
	Driver             ledger.CheckoutDriver
	Storefront         ed25519.PublicKey
	ProviderWithMethod func(string) ledger.CheckoutAuthority
}

func (h CheckoutHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if h.Driver.DB == nil || h.Driver.Native == nil || h.ProviderWithMethod == nil || len(h.Storefront) != ed25519.PublicKeySize {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Signature ")
	sig, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if !ok || err != nil || len(sig) != ed25519.SignatureSize {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<10))
	if err != nil || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !ed25519.Verify(h.Storefront, b, sig) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var in domain.CheckoutSubmission
	if d.Decode(&in) != nil || d.Decode(&struct{}{}) != io.EOF || !in.ValidAudience() || len(in.PaymentMethod) > 255 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var frozen domain.FrozenCheckout
	if json.Unmarshal(in.Intent.Quote, &frozen) != nil || (!in.Continue && (!validCheckoutTender(in.Intent.Provider, in.PaymentMethod) || frozen.TenderDigest != domain.CheckoutTenderDigest(in.PaymentMethod))) || (in.Continue && in.PaymentMethod != "") {
		w.WriteHeader(http.StatusConflict)
		return
	}
	clock, err := ledger.CheckoutTime(r.Context(), h.Driver.DB)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if in.Issued > clock.Unix()+5 || in.Issued <= clock.Unix()-60 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	driver := h.Driver
	driver.Retry = in.Retry
	driver.Admission = in.Admission
	driver.AdmissionExpires = time.Unix(in.Issued+60, 0)
	driver.Provider = h.ProviderWithMethod(in.PaymentMethod)
	if driver.Provider == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	// Validate the full payable before journaling the first native command.
	if in.Continue {
		err = ledger.ResumeCheckout(r.Context(), driver.DB, in.Intent)
	} else {
		err = driver.AdmitCheckout(r.Context(), in.Intent)
	}
	if err != nil {
		if checkoutAdmissionDenied(w, err) {
			return
		}
		if errors.Is(err, ledger.ErrCheckoutConflict) {
			w.WriteHeader(http.StatusConflict)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return
	}
	key := ledger.CheckoutKey{Store: in.Intent.Store, Checkout: in.Intent.Checkout, Revision: in.Intent.Revision, Attempt: in.Intent.Attempt}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	var axes domain.Axes
	var action *domain.BuyerAction
	for range 5 {
		axes, action, err = driver.BuyerStep(ctx, key, in.Continue)
		if checkoutAdmissionDenied(w, err) {
			return
		}
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if action != nil || axes.Funds == domain.Processing || axes.Stock == domain.Shortfall || axes.Woo == domain.Mismatch || axes.Woo == domain.DepositReceived || axes.Eligibility == domain.Eligible {
			break
		}
	}
	result, err := ledger.ReadCheckoutResult(ctx, driver.DB, key)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if result.Axes.Funds == domain.RequiresAction && result.Axes == axes {
		result.Action = action
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func checkoutAdmissionDenied(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, domain.ErrCheckoutPolicyChanged):
		w.WriteHeader(http.StatusUnprocessableEntity)
	case errors.Is(err, domain.ErrPaymentRate):
		var cooldown *domain.PaymentCooldown
		if errors.As(err, &cooldown) {
			w.Header().Set("Retry-After", strconv.Itoa(cooldown.Seconds))
		}
		w.WriteHeader(http.StatusTooManyRequests)
	case errors.Is(err, domain.ErrPaymentChallenge):
		w.Header().Set("X-Merqa-Payment-Admission", "challenge")
		w.WriteHeader(http.StatusForbidden)
	default:
		return false
	}
	return true
}
