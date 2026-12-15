package account

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/notifications"
)

func MailDelivery(origin, key string, development bool, logger *slog.Logger) func(context.Context, CustomerScope, string, string, string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" || u.Scheme != "https" && !(development && u.Scheme == "http") || notifications.CustomerLetterMAC(key, nil) == "" {
		return nil
	}
	u.Path = notifications.CustomerCodePath
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, s CustomerScope, locale, email, code string) error {
		raw, err := json.Marshal(notifications.CustomerLetter{Store: s.Store, Source: s.Source, Delivery: uuid.New(), At: time.Now().Unix(), Email: email, Code: code, Locale: locale})
		if err != nil {
			return err
		}
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
		if err != nil {
			return err
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Merqa-Letter", notifications.CustomerLetterMAC(key, raw))
		resp, err := client.Do(r)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNoContent {
				return nil
			}
		}
		logger.WarnContext(ctx, "customer code delivery unconfirmed", "store_id", s.Store)
		return errAuthority
	}
}
