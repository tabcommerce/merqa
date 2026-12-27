package forms

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/challenge"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

var ErrStale = errors.New("form revision changed")
var ErrInvalid = errors.New("invalid submission")
var ErrRefused = errors.New("submission refused")
var ErrUnavailable = errors.New("forms unavailable")

type Field struct {
	Help        string   `json:"help,omitempty" maxLength:"300"`
	Placeholder string   `json:"placeholder,omitempty" maxLength:"100"`
	ID          string   `json:"key"`
	Type        string   `json:"type"`
	Label       string   `json:"label"`
	Required    bool     `json:"required"`
	Options     []string `json:"options,omitempty"`
}
type Definition struct {
	Revision       int64   `json:"revision"`
	ID             int64   `json:"id"`
	Title          string  `json:"title"`
	Fields         []Field `json:"fields"`
	SuccessMessage string  `json:"success_message"`
}
type Submission struct {
	Revision int64           `json:"revision" minimum:"1"`
	Key      string          `json:"idempotency_key,omitempty" minLength:"8" maxLength:"128"`
	Values   json.RawMessage `json:"values"`
	Website  string          `json:"website,omitempty"`
	Locale   string          `json:"locale,omitempty" maxLength:"64"`
	Proof    string          `json:"proof,omitempty"`
}

func validate(fields []Field, raw json.RawMessage) (string, error) {
	var values map[string]any
	if len(raw) > 65536 || json.Unmarshal(raw, &values) != nil || values == nil {
		return "", ErrInvalid
	}
	email := ""
	for _, f := range fields {
		v, ok := values[f.ID]
		delete(values, f.ID)
		if !ok {
			if f.Required {
				return "", ErrInvalid
			}
			continue
		}
		switch f.Type {
		case "consent":
			b, ok := v.(bool)
			if !ok || f.Required && !b {
				return "", ErrInvalid
			}
		case "checkbox":
			a, ok := v.([]any)
			if !ok || len(a) > len(f.Options) || f.Required && len(a) == 0 {
				return "", ErrInvalid
			}
			seen := map[string]bool{}
			for _, item := range a {
				s, ok := item.(string)
				if !ok || seen[s] || !slices.Contains(f.Options, s) {
					return "", ErrInvalid
				}
				seen[s] = true
			}
		case "email", "phone", "text", "textarea", "radio", "select":
			s, ok := v.(string)
			if !ok {
				return "", ErrInvalid
			}
			original := s
			s = strings.TrimSpace(s)
			limit := 200
			switch f.Type {
			case "email":
				limit = 254
				if s == "" && !f.Required {
					break
				}
				a, e := mail.ParseAddress(s)
				if e != nil || a.Address != s {
					return "", ErrInvalid
				}
				if email == "" {
					email = strings.ToLower(s)
				}
			case "textarea":
				limit = 5000
			case "radio", "select":
				if (s != "" || f.Required) && !slices.Contains(f.Options, original) {
					return "", ErrInvalid
				}
			case "phone":
				limit = 50
			}
			if (s == "" && f.Required) || utf8.RuneCountInString(original) > limit {
				return "", ErrInvalid
			}
		default:
			return "", ErrInvalid
		}
	}
	if len(values) > 0 {
		return "", ErrInvalid
	}
	return email, nil
}

type bucket struct {
	tokens float64
	at     time.Time
}
type bucketKey struct {
	ip   netip.Addr
	form int64
}

func (s *Service) allow(ip string, id int64, now time.Time) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	key := bucketKey{addr.Unmap(), id}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !now.Before(s.sweep) {
		for k, b := range s.buckets {
			if now.Sub(b.at) >= 10*time.Minute {
				delete(s.buckets, k)
			}
		}
		s.sweep = now.Add(time.Minute)
	}
	b, ok := s.buckets[key]
	if !ok {
		if len(s.buckets) >= 65536 {
			return false
		}
		b = bucket{5, now}
	}
	b.tokens = min(5, b.tokens+now.Sub(b.at).Seconds()/120)
	b.at = now
	allowed := b.tokens >= 1
	if allowed {
		b.tokens--
	}
	s.buckets[key] = b
	return allowed
}
func (s *Service) Definition(ctx context.Context, host string, id int64) (Definition, error) {
	resolver := s.deps.ReadHost
	if resolver == nil {
		resolver = s.store
	}
	if _, err := resolver(ctx, host); err != nil {
		return Definition{}, err
	}
	if s.deps.DB == nil {
		return Definition{}, ErrUnavailable
	}
	r, err := sqlc.New(s.deps.DB).ActiveForm(ctx, id)
	if err != nil {
		return Definition{}, err
	}
	d := Definition{Revision: r.Revision, ID: r.ID, Title: r.Title, SuccessMessage: r.SuccessMessage}
	err = json.Unmarshal(r.Fields, &d.Fields)
	return d, err
}

func (s *Service) Submit(ctx context.Context, host, ip string, id int64, in Submission) error {
	store, err := s.store(ctx, host)
	if err != nil {
		return err
	}
	if in.Website != "" || !s.allow(ip, id, time.Now()) {
		return ErrRefused
	}
	if s.deps.DB == nil {
		return ErrUnavailable
	}
	if storeapi.ChallengeFrom(ctx) != storeapi.ChallengeVerified {
		proof, err := challenge.ParseProof(in.Proof)
		if err != nil {
			return ErrRefused
		}
		if s.deps.Proofs == nil {
			return ErrUnavailable
		}
		if err = s.deps.Proofs.Verify(ctx, challenge.Scope{Store: store, Host: strings.ToLower(host), Action: "form"}, proof, 14); err != nil {
			return ErrRefused
		}
	}
	return pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if in.Key != "" {
			receipt, err := q.SubmissionReceipt(ctx, sqlc.SubmissionReceiptParams{FormID: id, Revision: in.Revision, ValuesJson: in.Values, Locale: in.Locale, ClientKey: in.Key})
			if err != nil || receipt < 0 {
				return err
			}
		}
		r, err := q.ActiveForm(ctx, id)
		if err != nil {
			return err
		}
		if r.Revision != in.Revision {
			return ErrStale
		}
		var fields []Field
		if err = json.Unmarshal(r.Fields, &fields); err != nil {
			return err
		}
		email, err := validate(fields, in.Values)
		if err != nil {
			return err
		}
		submission, err := q.SaveSubmission(ctx, sqlc.SaveSubmissionParams{ClientKey: in.Key, FormID: id, Revision: in.Revision, ValuesJson: in.Values, Email: email, Locale: in.Locale})
		if err != nil {
			return err
		}
		if submission == 0 {
			return ErrStale
		}
		if submission < 0 {
			return nil
		}
		return platformevents.Publish(ctx, tx, "form.submitted", id, submission)
	})
}

// ContactInput is the Starter contact section's same-origin JSON protocol.
type ContactInput struct {
	FormID   int64  `json:"form_id" minimum:"1"`
	Revision int64  `json:"revision" minimum:"1"`
	Name     string `json:"name" maxLength:"100"`
	Email    string `json:"email" maxLength:"254"`
	Text     string `json:"text" maxLength:"5000"`
	Fields   []struct {
		ID    string `json:"key" maxLength:"40"`
		Value string `json:"value" maxLength:"2000"`
	} `json:"fields" maxItems:"20"`
	Key string `json:"idempotency_key" minLength:"8" maxLength:"128"`
}

func (s *Service) Contact(ctx context.Context, host, ip string, in ContactInput) error {
	if _, err := s.store(ctx, host); err != nil {
		return err
	}
	if storeapi.ChallengeFrom(ctx) != storeapi.ChallengeVerified {
		return ErrRefused
	}
	if s.deps.DB == nil {
		return ErrUnavailable
	}
	id, err := sqlc.New(s.deps.DB).ActiveContactID(ctx)
	if err != nil {
		return err
	}
	if id != in.FormID {
		return ErrStale
	}
	values := map[string]string{"name": in.Name, "email": in.Email, "text": in.Text}
	for _, extra := range in.Fields {
		if _, exists := values[extra.ID]; exists || extra.ID == "" {
			return ErrInvalid
		}
		values[extra.ID] = extra.Value
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return err
	}
	return s.Submit(ctx, host, ip, id, Submission{Revision: in.Revision, Key: in.Key, Values: raw})
}

func (s *Service) ContactDefinition(ctx context.Context, host string) (Definition, error) {
	if s.deps.DB == nil {
		return Definition{}, ErrUnavailable
	}
	id, err := sqlc.New(s.deps.DB).ActiveContactID(ctx)
	if err != nil {
		return Definition{}, err
	}
	return s.Definition(ctx, host, id)
}
