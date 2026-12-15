// Package forms manages merchant-defined forms and their private submissions.
package forms

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrChanged = errors.New("form changed")
var ErrInvalid = errors.New("invalid form definition")

type Service struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) *Service { return &Service{db} }

type FormField struct {
	Help        string   `json:"help,omitempty" maxLength:"300"`
	Placeholder string   `json:"placeholder,omitempty" maxLength:"100"`
	ID          string   `json:"key" pattern:"^[a-z][a-z0-9_]{0,39}$"`
	Label       string   `json:"label" minLength:"1" maxLength:"100"`
	Type        string   `json:"type" enum:"text,textarea,phone,email,select,radio,checkbox,consent"`
	Required    bool     `json:"required"`
	Options     []string `json:"options,omitempty" maxItems:"20"`
}
type FormDefinition struct {
	Handle         string      `json:"handle" pattern:"^[a-z][a-z0-9_-]{0,39}$"`
	Title          string      `json:"title" minLength:"1" maxLength:"120"`
	Fields         []FormField `json:"fields" minItems:"1" maxItems:"20"`
	NotifyEmails   []string    `json:"notify_emails" maxItems:"5"`
	SuccessMessage string      `json:"success_message" maxLength:"500"`
	Status         string      `json:"status" enum:"active,archived"`
}
type MerchantForm struct {
	FormDefinition
	FieldCount       int        `json:"field_count"`
	SubmissionCount  int64      `json:"submission_count"`
	LastSubmissionAt *time.Time `json:"last_submission_at"`
	ID               int64      `json:"id"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}
type FormSubmission struct {
	ID        int64           `json:"id"`
	FormID    int64           `json:"form_id"`
	Values    json.RawMessage `json:"values"`
	Email     *string         `json:"email"`
	Locale    string          `json:"locale"`
	MarketID  *int64          `json:"market_id,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	MailState string          `json:"mail_state"`
}

var handle = regexp.MustCompile("^[a-z][a-z0-9_-]{0,39}$")
var fieldID = regexp.MustCompile("^[a-z][a-z0-9_]{0,39}$")

func bounded(s string, max int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= max
}
func (d FormDefinition) validate() error {
	if !handle.MatchString(d.Handle) || !bounded(d.Title, 120) || len(d.Fields) < 1 || len(d.Fields) > 20 || len(d.NotifyEmails) > 5 || utf8.RuneCountInString(d.SuccessMessage) > 500 || d.Status != "active" && d.Status != "archived" {
		return ErrInvalid
	}
	for _, v := range d.NotifyEmails {
		a, e := mail.ParseAddress(v)
		if e != nil || a.Address != v || len(v) > 254 {
			return ErrInvalid
		}
	}
	ids := map[string]bool{}
	for _, f := range d.Fields {
		if utf8.RuneCountInString(f.Help) > 300 || utf8.RuneCountInString(f.Placeholder) > 100 || !fieldID.MatchString(f.ID) || ids[f.ID] || !bounded(f.Label, 100) {
			return ErrInvalid
		}
		ids[f.ID] = true
		switch f.Type {
		case "text", "textarea", "email", "phone", "consent":
			if len(f.Options) > 0 {
				return ErrInvalid
			}
		case "select", "radio", "checkbox":
			if len(f.Options) < 1 || len(f.Options) > 20 {
				return ErrInvalid
			}
			seen := map[string]bool{}
			for _, v := range f.Options {
				if !bounded(v, 80) || seen[v] {
					return ErrInvalid
				}
				seen[v] = true
			}
		default:
			return ErrInvalid
		}
	}
	return nil
}
func merchant(r sqlc.CommerceForm, err error) (MerchantForm, error) {
	if err != nil {
		return MerchantForm{}, err
	}
	d := MerchantForm{ID: r.ID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, FormDefinition: FormDefinition{Handle: r.Handle, Title: r.Title, NotifyEmails: r.NotifyEmails, Status: r.Status, SuccessMessage: r.SuccessMessage}}
	err = json.Unmarshal(r.Fields, &d.Fields)
	d.FieldCount = len(d.Fields)
	return d, err
}
func (s *Service) Save(ctx context.Context, id int64, d FormDefinition, key string, expected time.Time) (MerchantForm, error) {
	if err := d.validate(); err != nil {
		return MerchantForm{}, err
	}
	fields, err := json.Marshal(d.Fields)
	if err != nil {
		return MerchantForm{}, err
	}
	if d.NotifyEmails == nil {
		d.NotifyEmails = []string{}
	}
	q := sqlc.New(s.db)
	if id == 0 {
		if len(key) < 8 || len(key) > 128 {
			return MerchantForm{}, ErrInvalid
		}
		raw, _ := json.Marshal(d)
		digest := sha256.Sum256(raw)
		v, e := merchant(q.CreateForm(ctx, sqlc.CreateFormParams{CreateKey: key, CreateDigest: digest[:], Handle: d.Handle, Title: d.Title, Fields: fields, NotifyEmails: d.NotifyEmails, SuccessMessage: d.SuccessMessage, Status: d.Status}))
		if errors.Is(e, pgx.ErrNoRows) {
			return MerchantForm{}, ErrChanged
		}
		return v, e
	}
	v, e := merchant(q.UpdateForm(ctx, sqlc.UpdateFormParams{ExpectedUpdatedAt: expected, ID: id, Handle: d.Handle, Title: d.Title, Fields: fields, NotifyEmails: d.NotifyEmails, SuccessMessage: d.SuccessMessage, Status: d.Status}))
	if errors.Is(e, pgx.ErrNoRows) {
		return MerchantForm{}, ErrChanged
	}
	return v, e
}
func (s *Service) Get(ctx context.Context, id int64) (MerchantForm, error) {
	q := sqlc.New(s.db)
	d, e := merchant(q.GetForm(ctx, id))
	if e != nil {
		return d, e
	}
	return activity(ctx, q, d)
}
func (s *Service) Delete(ctx context.Context, id int64, expected time.Time) error {
	n, e := sqlc.New(s.db).DeleteForm(ctx, sqlc.DeleteFormParams{ID: id, ExpectedUpdatedAt: expected})
	if e == nil && n == 0 {
		return ErrChanged
	}
	return e
}
func (s *Service) List(ctx context.Context, page, limit int32, status, search string) (Page[MerchantForm], error) {
	q := sqlc.New(s.db)
	total, err := q.CountForms(ctx, sqlc.CountFormsParams{StatusFilter: status, Search: search})
	if err != nil {
		return Page[MerchantForm]{}, err
	}
	rows, err := q.ListForms(ctx, sqlc.ListFormsParams{Search: search, StatusFilter: status, PageOffset: (page - 1) * limit, PageSize: limit})
	if err != nil {
		return Page[MerchantForm]{}, err
	}
	out := make([]MerchantForm, 0, len(rows))
	for _, r := range rows {
		d, e := merchant(r, nil)
		if e != nil {
			return Page[MerchantForm]{}, e
		}
		d, e = activity(ctx, q, d)
		if e != nil {
			return Page[MerchantForm]{}, e
		}
		out = append(out, d)
	}
	return newPage(out, page, limit, total), nil
}
func (s *Service) Submissions(ctx context.Context, id, before int64, limit int32) ([]FormSubmission, error) {
	q := sqlc.New(s.db)
	if _, err := q.GetForm(ctx, id); err != nil {
		return nil, err
	}
	rows, err := q.ListFormSubmissions(ctx, sqlc.ListFormSubmissionsParams{FormID: id, BeforeID: before, PageSize: limit})
	if err != nil {
		return nil, err
	}
	return project(rows), nil
}
func project(rows []sqlc.CommerceFormSubmission) []FormSubmission {
	out := make([]FormSubmission, 0, len(rows))
	for _, r := range rows {
		v := FormSubmission{ID: r.ID, FormID: r.FormID, Values: r.ValuesJson, Locale: r.Locale, CreatedAt: r.CreatedAt, MailState: r.MailState}
		if r.EmailNormalized.Valid {
			v.Email = &r.EmailNormalized.String
		}
		if r.MarketID.Valid {
			v.MarketID = &r.MarketID.Int64
		}
		out = append(out, v)
	}
	return out
}

type Page[T any] struct {
	Items []T   `json:"items"`
	Page  int32 `json:"page"`
	Pages int64 `json:"pages"`
	Total int64 `json:"total"`
}

func newPage[T any](items []T, page, limit int32, total int64) Page[T] {
	return Page[T]{items, page, (total + int64(limit) - 1) / int64(limit), total}
}
func activity(ctx context.Context, q *sqlc.Queries, d MerchantForm) (MerchantForm, error) {
	a, e := q.FormActivity(ctx, d.ID)
	if e != nil {
		return d, e
	}
	d.SubmissionCount = a.Submissions
	if a.Submissions > 0 {
		d.LastSubmissionAt = &a.LastAt.Time
	}
	return d, nil
}

type FormColumn struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Removed bool   `json:"removed"`
}
type SubmissionPage struct {
	Page[FormSubmission]
	Columns []FormColumn `json:"columns"`
}

func (s *Service) AdminSubmissions(ctx context.Context, id, submission int64, page, limit int32, search string) (SubmissionPage, error) {
	q := sqlc.New(s.db)
	d, e := merchant(q.GetForm(ctx, id))
	if e != nil {
		return SubmissionPage{}, e
	}
	keys, e := q.HistoricalFormKeys(ctx, id)
	if e != nil {
		return SubmissionPage{}, e
	}
	columns := []FormColumn{}
	seen := map[string]bool{}
	for _, f := range d.Fields {
		columns = append(columns, FormColumn{Key: f.ID, Label: f.Label})
		seen[f.ID] = true
	}
	for _, k := range keys {
		if !seen[k] {
			columns = append(columns, FormColumn{k, k, true})
		}
	}
	total, e := q.CountAdminFormSubmissions(ctx, sqlc.CountAdminFormSubmissionsParams{FormID: id, SubmissionID: submission, Search: search})
	if e != nil {
		return SubmissionPage{}, e
	}
	rows, e := q.AdminFormSubmissions(ctx, sqlc.AdminFormSubmissionsParams{FormID: id, SubmissionID: submission, Search: search, PageSize: limit, PageOffset: (page - 1) * limit})
	return SubmissionPage{newPage(project(rows), page, limit, total), columns}, e
}
