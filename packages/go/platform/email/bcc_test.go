package email

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// Send invoice's Bcc (order-operations.md "Collecting payment"): blind copies reach the provider
// as recipients, never as a visible header, and are validated like To.
func TestSendBcc(t *testing.T) {
	msg := Message{Key: "bcc", From: "Shop <shop@example.test>", To: []string{"customer@example.test"}, Bcc: []string{"owner@example.test"}, Subject: "Invoice", HTML: "<p>Pay</p>"}

	t.Run("resend sends a bcc field", func(t *testing.T) {
		var body map[string]any
		c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			_ = json.NewDecoder(r.Body).Decode(&body)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"m"}`)), Header: http.Header{}}, nil
		})}}
		if out, err := c.Send(context.Background(), Config{Provider: "resend", APIKey: "re_x"}, msg); err != nil || out.Status != "accepted" {
			t.Fatalf("%+v %v", out, err)
		}
		bcc, _ := body["bcc"].([]any)
		if len(bcc) != 1 || bcc[0] != "owner@example.test" {
			t.Fatalf("bcc = %v", body["bcc"])
		}
	})

	t.Run("invalid bcc is refused before the provider", func(t *testing.T) {
		calls := 0
		c := Client{HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"m"}`)), Header: http.Header{}}, nil
		})}}
		for _, bad := range [][]string{{"not an address"}, {"a@example.test\r\nX: y"}, make([]string, 20)} {
			m := msg
			m.Bcc = bad
			for i := range m.Bcc {
				if m.Bcc[i] == "" {
					m.Bcc[i] = "copy@example.test"
				}
			}
			if _, err := c.Send(context.Background(), Config{Provider: "resend", APIKey: "re_x"}, m); err == nil {
				t.Fatalf("bcc %q accepted", bad)
			}
		}
		if calls != 0 {
			t.Fatal("invalid bcc reached the provider")
		}
	})

	t.Run("smtp adds bcc to RCPT without a header", func(t *testing.T) {
		certificate := httptest.NewTLSServer(http.NotFoundHandler())
		cert := certificate.TLS.Certificates[0]
		roots := x509.NewCertPool()
		roots.AddCert(certificate.Certificate())
		certificate.Close()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		rcpt := make(chan []string, 1)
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
			var to []string
			for {
				line, err := wire.ReadLine()
				if err != nil {
					return
				}
				switch {
				case strings.HasPrefix(line, "EHLO"):
					_ = wire.PrintfLine("250 fixture")
				case strings.HasPrefix(line, "MAIL FROM"):
					_ = wire.PrintfLine("250 OK")
				case strings.HasPrefix(line, "RCPT TO"):
					to = append(to, line)
					_ = wire.PrintfLine("250 OK")
				case line == "DATA":
					_ = wire.PrintfLine("354 Send data")
					raw, _ := io.ReadAll(wire.DotReader())
					rcpt <- to
					data <- string(raw)
					_ = wire.PrintfLine("250 queued")
				case line == "QUIT":
					_ = wire.PrintfLine("221 Bye")
					return
				default:
					_ = wire.PrintfLine("500 Unexpected")
				}
			}
		}()
		client := &Client{TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
		}}
		out, err := client.Send(context.Background(), Config{Provider: "smtp", Host: "example.com", Port: 465, TLS: "tls"}, msg)
		if err != nil || out.Status != "accepted" {
			t.Fatalf("%+v %v", out, err)
		}
		got := <-rcpt
		if len(got) != 2 || !strings.Contains(got[1], "owner@example.test") {
			t.Fatalf("RCPT = %v", got)
		}
		if raw := <-data; strings.Contains(strings.ToLower(raw), "bcc") || strings.Contains(raw, "owner@example.test") {
			t.Fatal("bcc visible in the message")
		}
	})
}
