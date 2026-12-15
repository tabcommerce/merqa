package email

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestSMTPAcceptanceBoundary(t *testing.T) {
	certificate := httptest.NewTLSServer(http.NotFoundHandler())
	cert := certificate.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certificate.Certificate())
	certificate.Close()
	for _, tc := range []struct {
		name, mode, reply, want string
		temporary               bool
	}{
		{"TLS accepted", "tls", "250 queued", "accepted", false},
		{"STARTTLS accepted", "starttls", "250 queued", "accepted", false},
		{"explicit rejection", "tls", "550 rejected", "failed", false},
		{"temporary refusal", "tls", "451 retry later", "", true},
		{"lost final receipt", "tls", "", "unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			body := make(chan string, 1)
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				serverConfig := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
				if tc.mode == "tls" {
					conn = tls.Server(conn, serverConfig)
				}
				wire := textproto.NewConn(conn)
				_ = wire.PrintfLine("220 fixture ESMTP")
				for {
					line, err := wire.ReadLine()
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						_ = wire.PrintfLine("250-fixture")
						_ = wire.PrintfLine("250 STARTTLS")
					case line == "STARTTLS":
						_ = wire.PrintfLine("220 Ready")
						conn = tls.Server(conn, serverConfig)
						wire = textproto.NewConn(conn)
					case strings.HasPrefix(line, "MAIL FROM"), strings.HasPrefix(line, "RCPT TO"):
						_ = wire.PrintfLine("250 OK")
					case line == "DATA":
						_ = wire.PrintfLine("354 Send data")
						raw, err := io.ReadAll(wire.DotReader())
						if err != nil {
							return
						}
						body <- string(raw)
						if tc.reply == "" {
							return
						}
						_ = wire.PrintfLine("%s", tc.reply)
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
			result, err := client.Send(context.Background(), Config{Provider: "smtp", Host: "example.com", Port: 587, TLS: tc.mode}, Message{Key: "smtp-fixture", From: "Shop <shop@example.test>", To: []string{"customer@example.test"}, Subject: "Hello", HTML: "<p>Liquid output</p>"})
			if result.Status != tc.want || errors.Is(err, ErrTemporary) != tc.temporary || (err != nil && !tc.temporary) {
				t.Fatalf("result=%+v error=%v", result, err)
			}
			<-done
			select {
			case raw := <-body:
				if !strings.Contains(raw, "Content-Type: text/html") || !strings.Contains(raw, "Liquid output") {
					t.Fatal("invalid SMTP MIME content")
				}
			default:
				t.Fatal("SMTP body was not transmitted")
			}
		})
	}
}
