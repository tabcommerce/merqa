package email

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// smtpFixture is an in-process SMTPS server that accepts one message and hands its DATA back.
func smtpFixture(t *testing.T) (*Client, <-chan string) {
	t.Helper()
	certificate := httptest.NewTLSServer(http.NotFoundHandler())
	cert := certificate.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certificate.Certificate())
	certificate.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	data := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
		wire := textproto.NewConn(conn)
		_ = wire.PrintfLine("220 fixture ESMTP")
		for {
			line, err := wire.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				_ = wire.PrintfLine("250 fixture")
			case strings.HasPrefix(line, "MAIL FROM"), strings.HasPrefix(line, "RCPT TO"):
				_ = wire.PrintfLine("250 OK")
			case line == "DATA":
				_ = wire.PrintfLine("354 Send data")
				// The raw lines, before dot-unstuffing, so line lengths are measured as sent.
				var raw strings.Builder
				for {
					l, err := wire.ReadLine()
					if err != nil {
						return
					}
					if l == "." {
						break
					}
					raw.WriteString(strings.TrimPrefix(l, ".") + "\r\n")
				}
				data <- raw.String()
				_ = wire.PrintfLine("250 queued")
			case line == "QUIT":
				_ = wire.PrintfLine("221 Bye")
				return
			default:
				_ = wire.PrintfLine("500 Unexpected")
			}
		}
	}()
	return &Client{TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	}}, data
}

const wireHTML = `<!doctype html><html><head><style>p{margin:0}</style></head><body>` +
	`<div style="display:none">Vorschau: Ihre Bestellung</div>` +
	`<h1>Vielen Dank für Ihre Bestellung, Jürgen</h1>` +
	`<p>订单 #1001 已确认。</p>` +
	`<p dir="rtl">شكراً لطلبك رقم 1001</p>` +
	`<p><a href="https://shop.example/orders/1001" style="display:inline-block;padding:10px">Bestellung ansehen</a></p>` +
	`<p>` + "Eine sehr lange Zeile ohne Umbruch, die weit über die Grenze von achtundsiebzig Zeichen hinausgeht und trotzdem heil ankommen muss, Größe XXL." + `</p>` +
	`</body></html>`

func wireMessage() Message {
	return Message{
		Key: "store-1/event-1", From: "Köln Kaffee <shop@kaffee.example>", To: []string{"Jürgen Groß <juergen@example.test>", "王小明 <wang@example.test>"},
		ReplyTo: "Kundenservice Ü <help@kaffee.example>", Subject: "Bestellung #1001 bestätigt – 订单已确认 – تم تأكيد الطلب " + strings.Repeat("ü", 60),
		HTML: wireHTML, ListUnsubscribe: "https://shop.example/reviews/#unsubscribe=tok_123",
	}
}

func TestSMTPMultipartWire(t *testing.T) {
	client, data := smtpFixture(t)
	msg := wireMessage()
	out, err := client.Send(context.Background(), Config{Provider: "smtp", Host: "example.com", Port: 465, TLS: "tls"}, msg)
	if err != nil || out.Status != "accepted" {
		t.Fatalf("%+v %v", out, err)
	}
	raw := <-data
	for i, line := range strings.Split(strings.TrimSuffix(raw, "\r\n"), "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line %d is %d octets", i, len(line))
		}
		if strings.Contains(line, "\n") || strings.Contains(line, "\r") {
			t.Fatalf("bare line break in line %d", i)
		}
	}
	parsed, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	h := parsed.Header
	dec := new(mime.WordDecoder)
	subject, err := dec.DecodeHeader(h.Get("Subject"))
	if err != nil || subject != msg.Subject {
		t.Fatalf("subject = %q (%v)", subject, err)
	}
	for _, line := range strings.Split(raw[:strings.Index(raw, "\r\n\r\n")], "\r\n") {
		if len(line) > 78 {
			t.Fatalf("header line not folded (%d): %q", len(line), line)
		}
		for _, r := range line {
			if r > 127 {
				t.Fatalf("raw 8-bit header: %q", line)
			}
		}
	}
	from, err := h.AddressList("From")
	if err != nil || len(from) != 1 || from[0].Name != "Köln Kaffee" || from[0].Address != "shop@kaffee.example" {
		t.Fatalf("From = %v %v", from, err)
	}
	to, err := h.AddressList("To")
	if err != nil || len(to) != 2 || to[0].Name != "Jürgen Groß" || to[1].Name != "王小明" || to[1].Address != "wang@example.test" {
		t.Fatalf("To = %v %v", to, err)
	}
	reply, err := h.AddressList("Reply-To")
	if err != nil || len(reply) != 1 || reply[0].Name != "Kundenservice Ü" {
		t.Fatalf("Reply-To = %v %v", reply, err)
	}
	if date, err := h.Date(); err != nil || time.Since(date) > time.Minute {
		t.Fatalf("Date = %q %v", h.Get("Date"), err)
	}
	id := h.Get("Message-Id")
	if !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@kaffee.example>") || strings.Contains(id, "event-1") {
		t.Fatalf("Message-ID = %q", id)
	}
	if h.Get("List-Unsubscribe") != "<https://shop.example/reviews/#unsubscribe=tok_123>" || h.Get("List-Unsubscribe-Post") != "" {
		t.Fatalf("List-Unsubscribe = %q", h.Get("List-Unsubscribe"))
	}
	if h.Get("Mime-Version") != "1.0" {
		t.Fatal("missing MIME-Version")
	}
	mediaType, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("Content-Type = %q", h.Get("Content-Type"))
	}
	reader := multipart.NewReader(parsed.Body, params["boundary"])
	var parts []string
	var bodies []string
	for {
		part, err := reader.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if part.Header.Get("Content-Transfer-Encoding") != "quoted-printable" {
			t.Fatalf("part encoding = %q", part.Header.Get("Content-Transfer-Encoding"))
		}
		body, err := io.ReadAll(quotedprintable.NewReader(part))
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, part.Header.Get("Content-Type"))
		bodies = append(bodies, string(body))
	}
	if len(parts) != 2 || parts[0] != "text/plain; charset=UTF-8" || parts[1] != "text/html; charset=UTF-8" {
		t.Fatalf("parts = %v", parts)
	}
	if bodies[1] != msg.HTML {
		t.Fatal("HTML part altered")
	}
	text := strings.ReplaceAll(bodies[0], "\r\n", "\n")
	if text != PlainText(msg.HTML) {
		t.Fatalf("text part = %q", text)
	}
	for _, want := range []string{"Vielen Dank für Ihre Bestellung, Jürgen", "订单 #1001 已确认。", "شكراً لطلبك رقم 1001", "Bestellung ansehen: https://shop.example/orders/1001", "Größe XXL."} {
		if !strings.Contains(text, want) {
			t.Errorf("text part lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Vorschau") {
		t.Error("hidden preheader repeated in the text part")
	}
}

// The same delivery key gives the same Message-ID, so a receiver can collapse a retried copy.
func TestSMTPMessageIDFollowsKey(t *testing.T) {
	ids := map[string]string{}
	for _, key := range []string{"a", "a", "b"} {
		client, data := smtpFixture(t)
		msg := wireMessage()
		msg.Key = key
		if _, err := client.Send(context.Background(), Config{Provider: "smtp", Host: "example.com", Port: 465, TLS: "tls"}, msg); err != nil {
			t.Fatal(err)
		}
		parsed, err := mail.ReadMessage(strings.NewReader(<-data))
		if err != nil {
			t.Fatal(err)
		}
		id := parsed.Header.Get("Message-Id")
		if previous, ok := ids[key]; ok && previous != id {
			t.Fatal("retry changed the Message-ID")
		}
		ids[key] = id
	}
	if ids["a"] == ids["b"] {
		t.Fatal("different deliveries share a Message-ID")
	}
}

func TestResendTextPart(t *testing.T) {
	var body map[string]any
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		if !bytes.Contains(raw, []byte("Jürgen")) && !bytes.Contains(raw, []byte(`J\u00fcrgen`)) {
			t.Error("non-ASCII mangled")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"m"}`)), Header: http.Header{}}, nil
	})}}
	msg := wireMessage()
	if out, err := c.Send(context.Background(), Config{Provider: "resend", APIKey: "re_x"}, msg); err != nil || out.Status != "accepted" {
		t.Fatalf("%+v %v", out, err)
	}
	if body["html"] != msg.HTML || body["text"] != PlainText(msg.HTML) || body["subject"] != msg.Subject {
		t.Fatalf("body = %v", body)
	}
	headers, _ := body["headers"].(map[string]any)
	if len(headers) != 1 || headers["List-Unsubscribe"] != "<https://shop.example/reviews/#unsubscribe=tok_123>" {
		t.Fatalf("headers = %v", body["headers"])
	}
	msg.ListUnsubscribe = ""
	body = nil
	if _, err := c.Send(context.Background(), Config{Provider: "resend", APIKey: "re_x"}, msg); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["headers"]; ok {
		t.Fatal("headers sent without an unsubscribe address")
	}
}

// Every sender gets a text part: the transport derives it when the sender leaves Text empty.
func TestSendDerivesTextPart(t *testing.T) {
	var bodies []map[string]any
	calls := 0
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"m"}`)), Header: http.Header{}}, nil
	})}}
	cfg := Config{Provider: "resend", APIKey: "re_x"}
	base := Message{Key: "k", From: "Shop <shop@example.test>", To: []string{"customer@example.test"}, Subject: "Hi", HTML: "<p>Your code</p><div>482913</div>"}
	if _, err := c.Send(context.Background(), cfg, base); err != nil {
		t.Fatal(err)
	}
	if bodies[0]["text"] != "Your code\n\n482913\n" {
		t.Fatalf("derived text = %q", bodies[0]["text"])
	}
	explicit := base
	explicit.Text = "Own text\n"
	if _, err := c.Send(context.Background(), cfg, explicit); err != nil {
		t.Fatal(err)
	}
	if bodies[1]["text"] != "Own text\n" {
		t.Fatalf("explicit text = %q", bodies[1]["text"])
	}
	for name, bad := range map[string]Message{
		"oversize text":         func() Message { m := base; m.Text = strings.Repeat("a", 1<<20+1); return m }(),
		"unsubscribe injection": func() Message { m := base; m.ListUnsubscribe = "https://x.example/u\r\nBcc: a@b.example"; return m }(),
		"unsubscribe scheme":    func() Message { m := base; m.ListUnsubscribe = "javascript:alert(1)"; return m }(),
		"unsubscribe brackets":  func() Message { m := base; m.ListUnsubscribe = "https://x.example/u>, <https://evil.example"; return m }(),
	} {
		if _, err := c.Send(context.Background(), cfg, bad); !errors.Is(err, ErrConfiguration) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if calls != 2 {
		t.Fatalf("invalid messages reached the provider: %d calls", calls)
	}
	if !ValidUnsubscribe("https://shop.example/reviews/#unsubscribe=abc") || ValidUnsubscribe("ftp://x.example/") || ValidUnsubscribe("") {
		t.Fatal("ValidUnsubscribe")
	}
}

// notifications.md "One-click unsubscribe": RFC 8058 headers on the SMTP wire.
func TestSMTPOneClickWire(t *testing.T) {
	const oneClick = "https://shop.example/__merqa/unsubscribe/reviews/AbCdEfGhIjKlMnOpQrStUv_-0123456789"
	cfg := Config{Provider: "smtp", Host: "example.com", Port: 465, TLS: "tls"}
	client, data := smtpFixture(t)
	msg := wireMessage()
	msg.ListUnsubscribe, msg.ListUnsubscribePost = oneClick, true
	if out, err := client.Send(context.Background(), cfg, msg); err != nil || out.Status != "accepted" {
		t.Fatalf("%+v %v", out, err)
	}
	raw := <-data
	parsed, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.Header.Get("List-Unsubscribe"); got != "<"+oneClick+">" {
		t.Fatalf("List-Unsubscribe = %q", got)
	}
	if got := parsed.Header["List-Unsubscribe-Post"]; len(got) != 1 || got[0] != "List-Unsubscribe=One-Click" {
		t.Fatalf("List-Unsubscribe-Post = %q", got)
	}
	head := raw[:strings.Index(raw, "\r\n\r\n")]
	// Unfolded, List-Unsubscribe-Post follows List-Unsubscribe directly.
	unfolded := strings.ReplaceAll(head, "\r\n ", " ")
	if !strings.Contains(unfolded, "\r\nList-Unsubscribe: <"+oneClick+">\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n") {
		t.Fatalf("headers:\n%s", head)
	}

	// A page link: List-Unsubscribe alone.
	client, data = smtpFixture(t)
	page := wireMessage()
	if _, err := client.Send(context.Background(), cfg, page); err != nil {
		t.Fatal(err)
	}
	if raw := <-data; strings.Contains(raw, "List-Unsubscribe-Post") || !strings.Contains(raw, "List-Unsubscribe: <https://shop.example/reviews/#unsubscribe=tok_123>") {
		t.Fatalf("page link message:\n%s", raw[:strings.Index(raw, "\r\n\r\n")])
	}

	// One-click needs an https URL; the provider is never reached.
	for name, bad := range map[string]Message{
		"http": func() Message {
			m := wireMessage()
			m.ListUnsubscribe = "http://shop.example/__merqa/unsubscribe/reviews/x"
			m.ListUnsubscribePost = true
			return m
		}(),
		"missing": func() Message { m := wireMessage(); m.ListUnsubscribe = ""; m.ListUnsubscribePost = true; return m }(),
	} {
		dialed := false
		c := &Client{Dial: func(context.Context, string, string) (net.Conn, error) { dialed = true; return nil, errors.New("no") }}
		if _, err := c.Send(context.Background(), cfg, bad); !errors.Is(err, ErrConfiguration) || dialed {
			t.Fatalf("%s: err=%v dialed=%v", name, err, dialed)
		}
	}
}

func TestResendOneClickHeaders(t *testing.T) {
	var body map[string]any
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"m"}`)), Header: http.Header{}}, nil
	})}}
	cfg := Config{Provider: "resend", APIKey: "re_x"}
	msg := wireMessage()
	msg.ListUnsubscribe, msg.ListUnsubscribePost = "https://shop.example/__merqa/unsubscribe/reviews/AbCdEfGhIjKlMnOpQrStUv_-0123456789", true
	if _, err := c.Send(context.Background(), cfg, msg); err != nil {
		t.Fatal(err)
	}
	headers, _ := body["headers"].(map[string]any)
	if len(headers) != 2 || headers["List-Unsubscribe"] != "<"+msg.ListUnsubscribe+">" || headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
		t.Fatalf("headers = %v", body["headers"])
	}
	page := wireMessage()
	if _, err := c.Send(context.Background(), cfg, page); err != nil {
		t.Fatal(err)
	}
	if headers, _ := body["headers"].(map[string]any); len(headers) != 1 || headers["List-Unsubscribe-Post"] != nil {
		t.Fatalf("page link headers = %v", body["headers"])
	}
}
