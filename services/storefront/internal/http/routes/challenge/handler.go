// Package challenge binds same-origin proof issuance and verification to storefront endpoints.
package challenge

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	sharedpow "tabcommerce.io/platform/challenge"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	cartroutes "tabcommerce.io/storefront/internal/http/routes/cart"
	pow "tabcommerce.io/storefront/internal/modules/challenge"
	"tabcommerce.io/storefront/internal/storeapi"
)

const ProofHeader = "X-Merqa-PoW-Proof"

const (
	normalBits  = 14
	paymentBits = 18
)

type Handler struct {
	proofs  *pow.Service
	scheme  string
	resolve func(context.Context, string) (uuid.UUID, error)
}

func New(proofs *pow.Service, secure bool, resolve func(context.Context, string) (uuid.UUID, error)) *Handler {
	scheme := "http"
	if secure {
		scheme = "https"
	}
	return &Handler{proofs: proofs, scheme: scheme, resolve: resolve}
}

//go:embed client.js
var clientScript []byte

//go:embed worker.js
var workerScript []byte

func (h *Handler) Register(router chi.Router) {
	router.Get("/__merqa/challenge/client.js", script(clientScript))
	router.Get("/__merqa/challenge/worker.js", script(workerScript))
	router.Post("/__merqa/challenge/{action}", func(w http.ResponseWriter, r *http.Request) {
		h.Issue(w, r, chi.URLParam(r, "action"))
	})
}

func script(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(body)
	}
}

func (h *Handler) Issue(w http.ResponseWriter, r *http.Request, action string) {
	if !h.sameOrigin(r) {
		reject(w, http.StatusForbidden, "cross_origin_request")
		return
	}
	scope, err := h.scope(r, action)
	if err != nil {
		reject(w, http.StatusServiceUnavailable, "challenge_unavailable")
		return
	}
	issued, err := h.proofs.Issue(scope, difficulty(action))
	if errors.Is(err, pow.ErrInvalid) {
		reject(w, http.StatusNotFound, "challenge_unknown")
		return
	}
	if err != nil {
		reject(w, http.StatusServiceUnavailable, "challenge_unavailable")
		return
	}
	reply(w, http.StatusOK, issued)
}

// HasProof identifies a protected route carrying the newer proof format.
func HasProof(r *http.Request) bool {
	return Protects(r) && r.Header.Get(ProofHeader) != ""
}

// Required reports whether the route cannot dispatch without a proof in proof mode.
func Required(r *http.Request) bool {
	_, required := protectedAction(r)
	return required
}

// FormWrite reports whether the request is a public form write, which a verified proof admits.
func FormWrite(r *http.Request) bool {
	action, _ := protectedAction(r)
	return action == pow.Form
}

func Protects(r *http.Request) bool {
	action, _ := protectedAction(r)
	return action != ""
}

func (h *Handler) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get(ProofHeader)
		r.Header.Del(ProofHeader)
		action, required := protectedAction(r)
		if action == "" || !required && header == "" {
			if action == pow.Payment {
				r = r.WithContext(storeapi.WithChallenge(r.Context(), storeapi.ChallengeNone))
			}
			next.ServeHTTP(w, r)
			return
		}
		if !h.sameOrigin(r) {
			reject(w, http.StatusForbidden, "cross_origin_request")
			return
		}
		proof, err := sharedpow.ParseProof(header)
		if err != nil {
			reject(w, http.StatusForbidden, "challenge_required")
			return
		}
		scope, err := h.scope(r, action)
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "challenge_unavailable")
			return
		}
		if err := h.proofs.Verify(r.Context(), scope, proof, difficulty(action)); err != nil {
			if errors.Is(err, pow.ErrInvalid) {
				reject(w, http.StatusForbidden, "challenge_required")
			} else {
				reject(w, http.StatusServiceUnavailable, "challenge_unavailable")
			}
			return
		}
		if action == pow.Payment || action == pow.Form {
			r = r.WithContext(storeapi.WithChallenge(r.Context(), storeapi.ChallengeVerified))
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) scope(r *http.Request, action string) (pow.Scope, error) {
	store, err := h.resolve(r.Context(), r.Host)
	return pow.Scope{Store: store, Host: strings.ToLower(r.Host), Action: action}, err
}

func (h *Handler) sameOrigin(r *http.Request) bool {
	return r.Header.Get("Sec-Fetch-Site") != "cross-site" && r.Header.Get("Origin") == h.scheme+"://"+r.Host
}

func difficulty(action string) int {
	if action == pow.Payment {
		return paymentBits
	}
	return normalBits
}

func protectedAction(r *http.Request) (action string, required bool) {
	if r.Method != http.MethodPost {
		return "", false
	}
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch path {
	case "/api/storefront/v1/account/code", "/api/storefront/v1/account/downloads/code":
		return pow.AccountCode, true
	case "/api/storefront/v1/account/sign-in":
		return pow.SignIn, true
	case "/api/storefront/v1/account/email/code":
		return pow.EmailCode, true
	case "/api/storefront/v1/account/email":
		return pow.EmailChange, true
	case "/api/storefront/v1/forms/contact", "/api/storefront/v1/forms/withdrawal/confirm", "/api/storefront/v1/forms/comment", "/api/storefront/v1/forms/subscribe":
		return pow.Form, true
	}
	// The cart API's own reading of its routes: "+5" or "05" is no order there, so none here.
	if cartroutes.PaymentStart(path) {
		return pow.Payment, false
	}
	return "", false
}

func reject(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]any{"error": map[string]string{"code": code, "message": "Security verification could not complete. Try the form again."}})
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
