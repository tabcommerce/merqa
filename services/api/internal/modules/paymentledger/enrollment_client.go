package paymentledger

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

func (c *AdminClient) Enroll(ctx context.Context, op string, cmd EnrollmentCommand) (EnrollmentResult, error) {
	var out EnrollmentResult
	if c == nil {
		return out, errAdminUnavailable
	}
	switch op {
	case "start", "finish", "cancel", "status", "revoke", "activate", "disable":
	default:
		return out, ErrAdminDenied
	}
	body, err := json.Marshal(enrollmentIntent{enrollmentAudience + op, time.Now().Unix(), cmd})
	if err != nil {
		return out, errAdminUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(c.endpoint, AdminRefundPath)+EnrollmentPath+op, bytes.NewReader(body))
	if err != nil {
		return out, errAdminUnavailable
	}
	req.Header.Set("Authorization", "Signature "+base64.RawURLEncoding.EncodeToString(ed25519.Sign(c.key, body)))
	req.Header.Set("Content-Type", "application/json")
	client := *c.http
	client.Timeout = 25 * time.Second
	res, err := client.Do(req)
	if err != nil {
		return out, errAdminUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode == 403 {
		return out, ErrAdminDenied
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&out) != nil || out.Source != cmd.Source || out.Generation == "" {
		return EnrollmentResult{}, errAdminUnavailable
	}
	return out, nil
}
