// Package notifications owns platform email configuration and delivery receipts.
package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
	"time"
)

var ErrManaged = errors.New("delivery settings are managed by the deployment")
var ErrConflict = errors.New("notification settings changed; reload before saving")
var ErrInvalid = errors.New("invalid notification configuration")

// ErrSMTPPassword: the SMTP server or user changed without a new password.
var ErrSMTPPassword = fmt.Errorf("%w: enter the password for the new SMTP server or user", ErrInvalid)

// ErrNoOrder: the order chosen for a test or preview is not in the store.
var ErrNoOrder = errors.New("there is no such order")

// ErrProviderRequired: the store has no SMTP or Resend provider to send through.
var ErrProviderRequired = errors.New("configure an SMTP or Resend provider first")

type Deps struct {
	DB  *pgxpool.Pool
	Key *sealedbox.PrivateKey
	// Sender sends through SMTP or Resend.
	Sender interface {
		Send(context.Context, email.Config, email.Message) (email.Result, error)
	}
}

type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{d} }

type NotificationSettingsInput struct {
	Sender   *email.SenderProfile `json:"sender,omitempty"`
	Config   email.Config         `json:"config"`
	Revision int64                `json:"revision" minimum:"0"`
}
type NotificationSettings struct {
	Sender         *email.SenderProfile `json:"sender,omitempty"`
	DefaultName    string               `json:"default_name,omitempty"`
	DefaultReplyTo string               `json:"default_reply_to,omitempty"`
	Config         email.Config         `json:"config"`
	Revision       int64                `json:"revision"`
	HasPassword    bool                 `json:"has_password"`
	HasAPIKey      bool                 `json:"has_api_key"`
	// Verified: a test was accepted through this provider at this revision, so the platform
	// sends the store's platform-owned email (notifications.md "Provider").
	Verified bool `json:"verified"`
}

// settings is the stored provider; a store without one, or with a provider that no longer exists, has none.
type settings struct {
	sender                    *email.SenderProfile
	defaultName, defaultReply string
	cfg                       email.Config
	revision                  int64
	verified                  bool
}

func (s *Service) config(ctx context.Context, store uuid.UUID) (settings, error) {
	return readSettings(ctx, sqlc.New(s.deps.DB), s.deps.Key, store)
}

func readSettings(ctx context.Context, q *sqlc.Queries, key *sealedbox.PrivateKey, store uuid.UUID) (settings, error) {
	if email.Managed() {
		cfg, err := (&email.Client{}).ManagedConfig(ctx)
		st := settings{cfg: cfg}
		if err != nil || !cfg.Configured() {
			return st, err
		}
		row, err := q.ManagedSender(ctx)
		if err != nil {
			return st, err
		}
		profile, name, reply, err := cfg.ApplySender(row.Profile, row.Name, row.Contact)
		if err != nil {
			return st, err
		}
		return settings{cfg: cfg, revision: row.Revision, verified: true, sender: &profile, defaultName: name, defaultReply: reply}, nil
	}
	row, err := q.GetNotificationSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return settings{}, nil
	}
	if err != nil {
		return settings{}, err
	}
	if key == nil {
		return settings{}, errors.New("email configuration key unavailable")
	}
	raw, err := key.Open(row.SealedConfig)
	if err != nil {
		return settings{}, errors.New("cannot open email configuration")
	}
	var cfg email.Config
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return settings{}, err
	}
	if !cfg.Configured() {
		cfg = email.Config{}
	}
	return settings{cfg: cfg, revision: row.Revision, verified: cfg.Configured() && row.VerifiedRevision == row.Revision}, nil
}
func redact(st settings) NotificationSettings {
	cfg := st.cfg
	out := NotificationSettings{Sender: st.sender, DefaultName: st.defaultName, DefaultReplyTo: st.defaultReply, Config: cfg, Revision: st.revision, HasPassword: cfg.Password != "", HasAPIKey: cfg.APIKey != "", Verified: st.verified}
	out.Config.Password = ""
	out.Config.APIKey = ""
	return out
}
func (s *Service) Settings(ctx context.Context, store uuid.UUID) (NotificationSettings, error) {
	st, err := s.config(ctx, store)
	if email.Managed() && err != nil {
		return redact(st), nil
	}
	return redact(st), err
}
func (s *Service) SaveSettings(ctx context.Context, store uuid.UUID, in NotificationSettingsInput) (NotificationSettings, error) {
	if email.Managed() {
		return s.saveSender(ctx, store, in)
	}
	if in.Sender != nil {
		return NotificationSettings{}, ErrInvalid
	}
	st, err := s.config(ctx, store)
	if err != nil {
		return NotificationSettings{}, err
	}
	old := st.cfg
	if st.revision != in.Revision {
		return NotificationSettings{}, ErrConflict
	}
	cfg := in.Config
	if cfg.Provider == old.Provider {
		if cfg.Password == "" {
			// A saved SMTP password is kept only for the server and user it was entered for.
			if cfg.Provider == "smtp" && old.Password != "" && (!strings.EqualFold(cfg.Host, old.Host) || cfg.Port != old.Port || cfg.Username != old.Username) {
				return NotificationSettings{}, ErrSMTPPassword
			}
			cfg.Password = old.Password
		}
		if cfg.APIKey == "" {
			cfg.APIKey = old.APIKey
		}
	}
	switch cfg.Provider {
	case "":
		// No provider: the platform sends nothing.
		cfg = email.Config{}
	case "resend":
		cfg = email.Config{Provider: "resend", From: cfg.From, APIKey: cfg.APIKey}
	case "smtp":
		cfg.APIKey = ""
	}
	if cfg.Provider != "" && (!cfg.Configured() || cfg.From == "") {
		return NotificationSettings{}, ErrInvalid
	}
	raw, _ := json.Marshal(cfg)
	sealed, err := s.deps.Key.Public().Seal(raw)
	if err != nil {
		return NotificationSettings{}, err
	}
	row, err := sqlc.New(s.deps.DB).SaveNotificationSettings(ctx, sqlc.SaveNotificationSettingsParams{SealedConfig: sealed, ExpectedRevision: in.Revision})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrConflict
	}
	// A new revision is unverified until a test is accepted through it.
	return redact(settings{cfg: cfg, revision: row.Revision}), err
}

type NotificationTemplateInput struct {
	Template domain.EmailTemplate `json:"template"`
	Revision int64                `json:"revision" minimum:"0"`
}

// NotificationTemplate is a template as Admin reads it. Customized: its subject or body is the merchant's, that is
// differs from the built-in (switching it off alone does not count), whether or not a row was saved.
type NotificationTemplate struct {
	ByLanguage bool                 `json:"by_language"`
	Template   domain.EmailTemplate `json:"template"`
	Revision   int64                `json:"revision" minimum:"0"`
	Customized bool                 `json:"customized"`
}

func readTemplate(t domain.EmailTemplate, revision int64) NotificationTemplate {
	return NotificationTemplate{Template: t, Revision: revision, ByLanguage: domain.LocalizedOrderTemplate(t.Key), Customized: domain.Customized(t)}
}

func (s *Service) Templates(ctx context.Context, store uuid.UUID) ([]NotificationTemplate, error) {
	rows, err := sqlc.New(s.deps.DB).ListLegacyEditorTemplates(ctx, "")
	if err != nil {
		return nil, err
	}
	saved := make(map[string]NotificationTemplate, len(rows))
	for _, r := range rows {
		live := r.NotificationTemplate
		item := readTemplate(domain.EmailTemplate{Key: live.Key, Enabled: live.Enabled, Subject: live.Subject, HTML: live.Html}, live.Revision)
		if item.ByLanguage && r.TextLanguage != "" {
			item.Template.Subject, item.Template.HTML = r.DefaultSubject, r.DefaultHtml
			item.Customized = true
		}
		saved[live.Key] = item
	}
	out := []NotificationTemplate{}
	for _, t := range domain.Defaults() {
		if domain.IsPlatform(t.Key) {
			continue
		}
		item := readTemplate(t, 0)
		if r, ok := saved[t.Key]; ok {
			item = r
		}
		out = append(out, item)
	}
	return out, nil
}
func (s *Service) SaveTemplate(ctx context.Context, store uuid.UUID, in NotificationTemplateInput) (NotificationTemplate, error) {
	t := in.Template
	if _, ok := domain.Default(t.Key); !ok || domain.IsPlatform(t.Key) {
		return readTemplate(t, in.Revision), ErrInvalid
	}
	if domain.Validate(t) != nil {
		return readTemplate(t, in.Revision), ErrInvalid
	}
	if domain.LocalizedOrderTemplate(t.Key) {
		return s.saveLegacyOrderTemplate(ctx, store, in)
	}
	revision, err := saveLiveTemplate(ctx, sqlc.New(s.deps.DB), store, t, in.Revision)
	return readTemplate(t, revision), err
}

func saveLiveTemplate(ctx context.Context, q *sqlc.Queries, store uuid.UUID, t domain.EmailTemplate, expected int64) (int64, error) {
	row, err := q.SaveNotificationTemplate(ctx, sqlc.SaveNotificationTemplateParams{Key: t.Key, Enabled: t.Enabled, Subject: t.Subject, Html: t.HTML, ExpectedRevision: expected})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrConflict
	}
	return row.Revision, err
}

// PreviewInput is a template to render with sample data; Shop, when given, is the store's own brand.
// OrderID renders it with that order's own context instead, as a test email does.
type PreviewInput struct {
	domain.EmailTemplate
	Shop    *domain.PreviewShop `json:"shop,omitempty"`
	OrderID string              `json:"order_id,omitempty" maxLength:"20" pattern:"^[0-9]*$" doc:"Order id; renders with that order's context"`
}

// RenderedEmail is a preview: the rendered subject and HTML and the plain-text part a send of them
// carries (notifications.md "Plain-text part").
type RenderedEmail struct {
	Subject string `json:"subject"`
	HTML    string `json:"html"`
	Text    string `json:"text" doc:"The plain-text part sent beside the HTML, derived from it"`
}

func (s *Service) Preview(ctx context.Context, store uuid.UUID, in PreviewInput) (RenderedEmail, error) {
	// The store's own context: for an order email the order (else the sample's), and always the default
	// market, so sample money reads in the store's currency and language rather than US dollars.
	ofOrder := in.OrderID != "" || domain.OrderTemplate(in.Key)
	live, market, err := s.testContext(ctx, store, in.Key, in.OrderID)
	if err != nil {
		return RenderedEmail{}, err
	}
	vars := domain.SampleIn(market)
	if ofOrder {
		vars = domain.TestVariables(live, market)
		domain.PreviewTransfer(in.Key, vars)
	} else if in.Shop != nil {
		vars = domain.SampleFor(*in.Shop, market)
	}
	rendered, err := domain.Render(ctx, in.EmailTemplate, vars)
	if err != nil {
		return RenderedEmail{}, errors.Join(ErrInvalid, err)
	}
	return RenderedEmail{Subject: rendered.Subject, HTML: rendered.HTML, Text: email.PlainText(rendered.HTML)}, nil
}

// TestInput is a template as edited, the one address to send it to and, for order emails, the order.
type TestInput struct {
	StaffID uuid.UUID `json:"-"`
	domain.EmailTemplate
	To      string `json:"to" minLength:"3" maxLength:"254"`
	OrderID string `json:"order_id,omitempty" maxLength:"20" pattern:"^[0-9]*$" doc:"Order id; renders with that order's context"`
}

// TestResult is the provider's answer: accepted, failed or unknown (acceptance is not inbox delivery).
type TestResult struct {
	Status   string `json:"status" enum:"accepted,failed,unknown"`
	Provider string `json:"provider"`
}

var orderID = regexp.MustCompile(`^[0-9]{1,20}$`)

// orderLetter is the text an order placed in this language gets, as its delivery chooses it.
func (s *Service) orderLetter(ctx context.Context, store uuid.UUID, key, locale string) (domain.EmailTemplate, domain.Source, error) {
	st, err := readLanguageState(ctx, sqlc.New(s.deps.DB), store, key)
	if err != nil {
		return domain.EmailTemplate{}, domain.Source{}, err
	}
	template, source := domain.ChooseOrderEmail(key, locale, st.defaultLang, st.texts, st.live, domain.ShippedOrderEmails)
	return template, source, nil
}

// testContext reads what a preview or a test email is rendered with from the store's own rows: the shop
// and, for the order named, the variables a delivery of that order gets. An order email without an order
// uses the store's latest one; a store without orders gives the shop alone, and sample data fills the rest.
// The order's amounts are printed as its delivery prints them; market is the store's default market,
// which sample money is shown in.
func (s *Service) testContext(ctx context.Context, store uuid.UUID, template, order string) (map[string]any, domain.Market, error) {
	if order != "" && !orderID.MatchString(order) {
		return nil, domain.Market{}, ErrInvalid
	}
	var id int64
	if order != "" {
		var err error
		if id, err = strconv.ParseInt(order, 10, 64); err != nil || id == 0 {
			return nil, domain.Market{}, ErrNoOrder
		}
	}
	row, err := sqlc.New(s.deps.DB).NotificationMailContext(ctx, sqlc.NotificationMailContextParams{OrderID: id, UseLatest: order == "" && domain.OrderTemplate(template)})
	if err != nil {
		return nil, domain.Market{}, err
	}
	if order != "" && !row.HasOrder {
		return nil, domain.Market{}, ErrNoOrder
	}
	market := domain.Market{Currency: row.MarketCurrency, Decimals: int(row.MarketDecimals), Locale: row.MarketLocale}
	var vars map[string]any
	if err := json.Unmarshal(row.Vars, &vars); err != nil {
		return nil, market, err
	}
	locale := market.Locale
	if row.HasOrder && !domain.StaffOrderEmail(template) {
		// The delivery's rule: the goods read in the order's language when its letter does.
		_, source, err := s.orderLetter(ctx, store, template, row.OrderLocale)
		if err != nil {
			return nil, market, err
		}
		if source.Language == domain.BaseLanguage(row.OrderLocale) {
			locale = row.OrderLocale
		}
	}
	if err := domain.NameOrderItems(ctx, s.deps.DB, row.OrderMarket, locale, vars); err != nil {
		return nil, market, err
	}
	domain.FormatLive(vars, market)
	return vars, market, nil
}

// SendTest renders the draft with the store's live context (the chosen order's, for order emails)
// over sample data and sends it at once, through the store's provider, to the one typed address.
// Nothing is stored: a test send is not a delivery and is never retried. adminOrigin, when known,
// points staff links at the Merqa admin.
func (s *Service) SendTest(ctx context.Context, store uuid.UUID, adminOrigin string, in TestInput) (TestResult, error) {
	if email.Managed() {
		if in.StaffID == uuid.Nil {
			return TestResult{}, ErrManaged
		}
		user, err := sqlc.New(s.deps.DB).GetUser(ctx, in.StaffID)
		if err != nil || !strings.EqualFold(user.Email, in.To) {
			return TestResult{}, ErrManaged
		}
	}
	to, err := mail.ParseAddress(in.To)
	if err != nil || strings.ContainsAny(in.To, "\r\n,;") || to.Name != "" {
		return TestResult{}, ErrInvalid
	}
	if err := domain.Validate(in.EmailTemplate); err != nil {
		return TestResult{}, ErrInvalid
	}
	st, err := s.config(ctx, store)
	if err != nil {
		return TestResult{}, err
	}
	cfg := st.cfg
	if !cfg.Configured() {
		return TestResult{}, ErrProviderRequired
	}
	live, market, err := s.testContext(ctx, store, in.Key, in.OrderID)
	if err != nil {
		return TestResult{}, err
	}
	vars := domain.TestVariables(live, market)
	domain.PreviewTransfer(in.Key, vars)
	domain.AdminLinks(vars, adminOrigin, store)
	rendered, err := domain.Render(ctx, in.EmailTemplate, vars)
	if err != nil {
		return TestResult{}, ErrInvalid
	}
	subject := domain.TestSubject(rendered.Subject)
	provider := cfg.Provider
	if s.deps.Sender == nil {
		return TestResult{}, errors.New("test email is unavailable")
	}
	// Listed with the sends before the provider is called, then finished with its answer.
	event := uuid.New()
	q := sqlc.New(s.deps.DB)
	if err := q.StartTestDelivery(ctx, sqlc.StartTestDeliveryParams{EventID: event, Template: in.Key, Provider: provider, Recipient: to.Address, OrderNumber: orderNumber(live)}); err != nil {
		return TestResult{}, err
	}
	finish := func(status, id string) error {
		return q.FinishTestDelivery(ctx, sqlc.FinishTestDeliveryParams{EventID: event, State: status, ProviderID: id})
	}
	result, err := s.deps.Sender.Send(ctx, cfg, email.Message{Key: "test/" + event.String(), From: cfg.From, To: []string{to.Address}, Subject: subject, HTML: rendered.HTML})
	switch {
	case errors.Is(err, email.ErrConfiguration):
		_ = finish("failed", "")
		return TestResult{}, ErrInvalid
	case err != nil:
		result.Status = "failed"
	case result.Status != "accepted" && result.Status != "failed":
		result.Status = "unknown"
	}
	if err := finish(result.Status, result.ID); err != nil {
		return TestResult{}, err
	}
	if result.Status == "accepted" && !email.Managed() {
		// Only the revision that was tested becomes verified; a concurrent save stays unverified.
		if err := q.VerifyNotificationProvider(ctx, st.revision); err != nil {
			return TestResult{}, err
		}
	}
	return TestResult{Status: result.Status, Provider: provider}, nil
}

// orderNumber is the number of the order a test email used, if any.
func orderNumber(vars map[string]any) string {
	if order, ok := vars["order"].(map[string]any); ok {
		if n, ok := order["number"].(string); ok {
			return n
		}
	}
	return ""
}

type NotificationDelivery struct {
	EventID       uuid.UUID `json:"event_id"`
	Template      string    `json:"template"`
	State         string    `json:"state"`
	FailureReason string    `json:"failure_reason,omitempty"`
	Provider      string    `json:"provider"`
	ProviderID    string    `json:"provider_id"`
	CreatedAt     time.Time `json:"created_at"`
	// Test marks a test email (notifications.md "Test emails"): sent to Recipient, with OrderNumber's data.
	Test        bool   `json:"test"`
	Recipient   string `json:"recipient,omitempty"`
	OrderNumber string `json:"order_number,omitempty"`
	OrderID     int64  `json:"order_id,omitempty" doc:"Order ID for the selected store’s Admin"`
	// Feedback is what the provider reported after accepting the message (notifications.md "Bounces and complaints").
	Feedback string `json:"feedback,omitempty" enum:"bounced,complained"`
}

// Deliveries lists the sends that need the merchant. A delivery of one of the store's orders shows the
// number that order has now.
func (s *Service) Deliveries(ctx context.Context, store uuid.UUID, retryableOrdersOnly bool) ([]NotificationDelivery, error) {
	rows, err := sqlc.New(s.deps.DB).ListNotificationDeliveries(ctx, sqlc.ListNotificationDeliveriesParams{RetryableOrdersOnly: retryableOrdersOnly, OrderTemplates: domain.OrderTemplateKeys()})
	out := []NotificationDelivery{}
	for _, r := range rows {
		d := NotificationDelivery{EventID: r.EventID, Template: r.Template, State: r.State, FailureReason: r.FailureReason, Provider: r.Provider,
			OrderID: r.OrderID, ProviderID: r.ProviderID, CreatedAt: r.CreatedAt, Test: r.Test, Recipient: r.Recipient, OrderNumber: r.OrderNumber, Feedback: r.Feedback}
		if r.CurrentOrderNumber != "" {
			d.OrderNumber = r.CurrentOrderNumber
		}
		out = append(out, d)
	}
	return out, err
}

// Resolve records acceptance/dismissal or retries a confirmed failure, with a new River job.
// Ambiguous external delivery is never automatically treated as a failed send.
func (s *Service) Resolve(ctx context.Context, store, event uuid.UUID, state string) error {
	if state != "accepted" && state != "skipped" && state != "pending" {
		return ErrInvalid
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = sqlc.New(tx).ResolveNotificationDelivery(ctx, sqlc.ResolveNotificationDeliveryParams{EventID: event, State: state}); errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	} else if err != nil {
		return err
	}
	if state == "pending" {
		queue, err := riverqueue.New(s.deps.DB, &river.Config{})
		if err != nil {
			return err
		}
		if _, err = queue.InsertTx(ctx, tx, domain.JobArgs{StoreID: store, EventID: event}, &river.InsertOpts{Queue: "notifications", MaxAttempts: 25}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Service) saveSender(ctx context.Context, store uuid.UUID, in NotificationSettingsInput) (NotificationSettings, error) {
	if in.Sender == nil || in.Config.Provider != "managed" || in.Config.APIKey != "" || in.Config.Password != "" || in.Config.Host != "" || in.Config.Port != 0 || in.Config.TLS != "" || in.Config.Username != "" {
		return NotificationSettings{}, ErrManaged
	}
	st, err := s.config(ctx, store)
	if err != nil {
		return NotificationSettings{}, err
	}
	if !st.verified || st.sender == nil || in.Revision != st.revision || in.Config.From != st.cfg.From || in.Sender.Domain != st.sender.Domain {
		return NotificationSettings{}, ErrConflict
	}
	if !in.Sender.Valid() {
		return NotificationSettings{}, ErrInvalid
	}
	raw, err := json.Marshal(struct {
		email.SenderProfile
		Revision int64 `json:"revision"`
	}{*in.Sender, st.revision + 1})
	if err != nil {
		return NotificationSettings{}, err
	}
	n, err := sqlc.New(s.deps.DB).SaveManagedSender(ctx, sqlc.SaveManagedSenderParams{Profile: raw, Revision: st.revision})
	if err != nil {
		return NotificationSettings{}, err
	}
	if n != 1 {
		return NotificationSettings{}, ErrConflict
	}
	return s.Settings(ctx, store)
}
