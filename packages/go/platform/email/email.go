// Package email implements provider transports. It does not own templates or queues.
package email

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"tabcommerce.io/platform/publichttp"
	"time"
)

// ErrUncertain means the provider may already have accepted the message.
var ErrUncertain = errors.New("email delivery was not acknowledged")

var ErrConfiguration = errors.New("email configuration is invalid")
var ErrSuppressed = errors.New("recipient suppressed by mail service")
var ErrTemporary = errors.New("email provider is temporarily unavailable before acceptance")

type Config struct {
	managed                           bool
	customDomain, senderName, replyTo string
	Provider                          string `json:"provider"`
	From                              string `json:"from"`
	Host                              string `json:"host,omitempty"`
	Port                              int    `json:"port,omitempty"`
	TLS                               string `json:"tls,omitempty"`
	Username                          string `json:"username,omitempty"`
	Password                          string `json:"password,omitempty"`
	APIKey                            string `json:"api_key,omitempty"`
}

// Configured reports a usable merchant provider: SMTP or Resend that validates
// (notifications.md "Provider"; the former Woo transport is removed).
func (c Config) Configured() bool { return c.Provider != "" && c.Validate() == nil }

func (c Config) Validate() error {
	if c.From != "" {
		if _, err := mail.ParseAddress(c.From); err != nil || strings.ContainsAny(c.From, "\r\n") {
			return ErrConfiguration
		}
	}
	switch c.Provider {
	case "managed":
		if c.managed && c.From != "" && Managed() {
			return nil
		}
	case "resend":
		if c.APIKey != "" && !strings.ContainsAny(c.APIKey, "\r\n") {
			return nil
		}
	case "smtp":
		if c.Host != "" && !strings.ContainsAny(c.Host, " /\\\r\n\x00") && c.Port > 0 && c.Port <= 65535 && (c.TLS == "tls" || c.TLS == "starttls") {
			return nil
		}
	}
	return ErrConfiguration
}

type Message struct {
	Transactional bool   `json:"transactional,omitempty"`
	SenderName    string `json:"sender_name,omitempty"`
	Key           string `json:"key"`
	From          string `json:"from"`
	Subject       string `json:"subject"`
	HTML          string `json:"html"`
	ReplyTo       string `json:"reply_to,omitempty"`
	// Text is the plain-text part; Send derives it from HTML when it is empty
	// (notifications.md "Plain-text part").
	Text string   `json:"text"`
	To   []string `json:"to"`
	// Bcc recipients get the message without appearing in it.
	Bcc []string `json:"bcc,omitempty"`
	// ListUnsubscribe is an http(s) unsubscribe address, sent as List-Unsubscribe.
	ListUnsubscribe string `json:"list_unsubscribe,omitempty"`
	// ListUnsubscribePost marks ListUnsubscribe as an RFC 8058 one-click URL: the message also
	// carries List-Unsubscribe-Post (notifications.md "One-click unsubscribe"). It needs https.
	ListUnsubscribePost bool `json:"list_unsubscribe_post,omitempty"`
}

// oneClickPost is the only List-Unsubscribe-Post value RFC 8058 defines.
const oneClickPost = "List-Unsubscribe=One-Click"

// unsubscribeHeaders are the List-Unsubscribe headers of m, in the order they are written.
func (m Message) unsubscribeHeaders() [][2]string {
	if m.ListUnsubscribe == "" {
		return nil
	}
	out := [][2]string{{"List-Unsubscribe", "<" + m.ListUnsubscribe + ">"}}
	if m.ListUnsubscribePost {
		out = append(out, [2]string{"List-Unsubscribe-Post", oneClickPost})
	}
	return out
}

// maxBody bounds each of the HTML and text parts.
const maxBody = 1 << 20

func (m Message) validate() error {
	if m.Key == "" || len(m.Key) > 256 || strings.ContainsAny(m.Key+m.Subject+m.From+m.ReplyTo, "\r\n") || len(m.Subject) == 0 || len(m.Subject) > 998 || len(m.HTML) > maxBody || len(m.Text) > maxBody || len(m.To) == 0 || len(m.To)+len(m.Bcc) > 20 {
		return ErrConfiguration
	}
	if m.ListUnsubscribe != "" && !ValidUnsubscribe(m.ListUnsubscribe) {
		return ErrConfiguration
	}
	if m.ListUnsubscribePost && !strings.HasPrefix(m.ListUnsubscribe, "https://") {
		return ErrConfiguration
	}
	for _, address := range append(append(append([]string{}, m.To...), m.Bcc...), m.From) {
		if strings.ContainsAny(address, "\r\n") {
			return ErrConfiguration
		}
		if _, err := mail.ParseAddress(address); err != nil {
			return ErrConfiguration
		}
	}
	if m.ReplyTo != "" {
		if _, err := mail.ParseAddress(m.ReplyTo); err != nil {
			return ErrConfiguration
		}
	}
	return nil
}

// ValidUnsubscribe reports an address List-Unsubscribe can carry: an absolute http(s) URL of at
// most 2048 bytes with nothing that could end the header's angle brackets or the line.
func ValidUnsubscribe(address string) bool {
	if address == "" || len(address) > 2048 || strings.ContainsAny(address, " \t\r\n<>,\"\\\x00") {
		return false
	}
	for _, r := range address {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

type Result struct {
	Status string `json:"status"`
	ID     string `json:"id,omitempty"`
}
type Client struct {
	HTTP *http.Client
	// Dial and TLSConfig allow a trusted process/test to supply networking; they
	// are never merchant settings. TLS verification cannot be disabled by Config.
	Dial      func(context.Context, string, string) (net.Conn, error)
	TLSConfig *tls.Config
}

func (c *Client) Send(ctx context.Context, cfg Config, m Message) (Result, error) {
	if err := cfg.Validate(); err != nil {
		return Result{}, err
	}
	if m.Text == "" {
		m.Text = PlainText(m.HTML)
		if len(m.Text) > maxBody {
			m.Text = truncateText(m.Text, maxBody)
		}
	}
	if err := m.validate(); err != nil {
		return Result{}, err
	}
	switch cfg.Provider {
	case "managed":
		if m.From != cfg.From {
			return Result{}, ErrConfiguration
		}
		m.SenderName = cfg.senderName
		if m.ReplyTo == "" {
			m.ReplyTo = cfg.replyTo
		}
		return c.sendManaged(ctx, m)
	case "resend":
		return c.resend(ctx, cfg, m)
	case "smtp":
		return c.smtp(ctx, cfg, m)
	default:
		return Result{}, ErrConfiguration
	}
}
func (c *Client) resend(ctx context.Context, cfg Config, m Message) (Result, error) {
	body := map[string]any{"from": m.From, "to": m.To, "subject": m.Subject, "html": m.HTML, "text": m.Text}
	if len(m.Bcc) > 0 {
		body["bcc"] = m.Bcc
	}
	if headers := m.unsubscribeHeaders(); len(headers) > 0 {
		out := map[string]string{}
		for _, h := range headers {
			out[h[0]] = h[1]
		}
		body["headers"] = out
	}
	if m.ReplyTo != "" {
		body["reply_to"] = m.ReplyTo
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.resend.com/emails", bytes.NewReader(raw))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", m.Key)
	hc := http.Client{Timeout: 15 * time.Second}
	if c.HTTP != nil {
		hc = *c.HTTP
		hc.Timeout = 15 * time.Second
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := hc.Do(req)
	if err != nil {
		return Result{Status: "unknown"}, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 {
		return Result{}, ErrTemporary
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return Result{Status: "failed"}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{Status: "unknown"}, nil
	}
	raw, err = io.ReadAll(io.LimitReader(resp.Body, 65537))
	var answer struct {
		ID string `json:"id"`
	}
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &answer) != nil || answer.ID == "" {
		return Result{Status: "unknown"}, nil
	}
	return Result{Status: "accepted", ID: answer.ID}, nil
}
func (c *Client) smtp(ctx context.Context, cfg Config, m Message) (Result, error) {
	dial := c.Dial
	if dial == nil {
		dial = publichttp.DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return Result{}, ErrTemporary
	}
	defer conn.Close()
	deadline := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.Host}
	if c.TLSConfig != nil {
		tlsConfig = c.TLSConfig.Clone()
		tlsConfig.ServerName = cfg.Host
	}
	if cfg.TLS == "tls" {
		secure := tls.Client(conn, tlsConfig)
		if err = secure.HandshakeContext(ctx); err != nil {
			return Result{}, ErrTemporary
		}
		conn = secure
	}
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return Result{}, ErrTemporary
	}
	defer client.Close()
	if cfg.TLS == "starttls" {
		if err = client.StartTLS(tlsConfig); err != nil {
			return Result{}, ErrTemporary
		}
	}
	if cfg.Username != "" {
		if err = client.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return smtpFailure(err)
		}
	}
	from, _ := mail.ParseAddress(m.From)
	if err = client.Mail(from.Address); err != nil {
		return smtpFailure(err)
	}
	for _, recipient := range append(append([]string{}, m.To...), m.Bcc...) {
		to, _ := mail.ParseAddress(recipient)
		if err = client.Rcpt(to.Address); err != nil {
			return smtpFailure(err)
		}
	}
	data, err := client.Data()
	if err != nil {
		return smtpFailure(err)
	}
	raw := mimeMessage(m, from, time.Now())
	if _, err = data.Write(raw); err != nil {
		return Result{Status: "unknown"}, nil
	}
	if err = data.Close(); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) {
			return smtpFailure(err)
		}
		return Result{Status: "unknown"}, nil
	}
	// A failed QUIT after the final 250 cannot undo acceptance.
	_ = client.Quit()
	return Result{Status: "accepted"}, nil
}
func smtpFailure(err error) (Result, error) {
	var reply *textproto.Error
	if errors.As(err, &reply) && reply.Code >= 500 {
		return Result{Status: "failed"}, nil
	}
	return Result{}, ErrTemporary
}
