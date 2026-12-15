// Package resend delivers platform account codes using shared Liquid and provider transports.
package resend

import (
	"context"
	"errors"
	"net/http"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
)

var ErrDelivery = errors.New("account email delivery was not confirmed")

type Client struct {
	config email.Config
	sender *email.Client
}

func New(key, from string, h *http.Client) *Client {
	return &Client{email.Config{Provider: "resend", From: from, APIKey: key}, &email.Client{HTTP: h}}
}

// SendNotice sends a short platform notice to a store owner (subject and HTML built by the caller, escaped).
func (c *Client) SendNotice(ctx context.Context, to, key, subject, html string) error {
	result, err := c.sender.Send(ctx, c.config, email.Message{Key: key, From: c.config.From, To: []string{to}, Subject: subject, HTML: html})
	if err != nil || result.Status != "accepted" {
		return ErrDelivery
	}
	return nil
}

func (c *Client) SendAccountCode(ctx context.Context, to, purpose, code, key string) error {
	if purpose != "verify" && purpose != "reset" {
		return ErrDelivery
	}
	// Platform mail comes from Merqa itself, so the shared layout carries Merqa as its brand.
	rendered, err := domain.RenderPlatform(ctx, "account_"+purpose, map[string]any{"code": code})
	if err != nil {
		return ErrDelivery
	}
	result, err := c.sender.Send(ctx, c.config, email.Message{Key: key, From: c.config.From, To: []string{to}, Subject: rendered.Subject, HTML: rendered.HTML})
	if err != nil || result.Status != "accepted" {
		return ErrDelivery
	}
	return nil
}
