package svc

import (
	"fmt"
	"net/mail"
	"strings"
)

func validateAccountMail(c Config) error {
	if c.ResendKey == "" && c.ResendFrom == "" {
		return nil
	}
	if !strings.HasPrefix(c.ResendKey, "re_") || c.ResendFrom == "" {
		return fmt.Errorf("account email requires RESEND_API_KEY and RESEND_FROM together")
	}
	if strings.ContainsAny(c.ResendFrom, "\r\n") {
		return fmt.Errorf("invalid RESEND_FROM")
	}
	if _, e := mail.ParseAddress(c.ResendFrom); e != nil {
		return fmt.Errorf("invalid RESEND_FROM")
	}
	return nil
}
