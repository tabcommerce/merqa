package account

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/downloads"
)

type DownloadRequest struct {
	Order string `json:"order,omitempty" maxLength:"19"`
	Key   string `json:"key,omitempty" maxLength:"64"`
	Email string `json:"email,omitempty" maxLength:"254"`
	Code  string `json:"code,omitempty" pattern:"^[0-9]{6}$"`
}

type PurchaseFile struct {
	downloads.DigitalGrant
	Proof string `json:"proof,omitempty"`
}

// Recovery challenges have a separate purpose and never issue a customer session.
func (s *Service) SendDownloadCode(ctx context.Context, v Visit, raw string) error {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return err
	}
	b := c.native
	email := emailKey(raw)
	if email == "" {
		return ErrInvalidEmail
	}
	now := b.now()
	if err := b.admit(ctx, b.scope, b.digest(b.scope, "email", email), v.Shopper.IP, true, now); err != nil {
		return err
	}
	files, err := downloads.List(ctx, b.DB, downloads.Scope{Address: email})
	if err != nil || len(files) == 0 {
		return err
	}
	if b.Deliver == nil {
		return errAuthority
	}
	return b.issue(ctx, b.scope, b.digest(b.scope, "download-recovery", email), email, 0, now)
}

func (s *Service) Downloads(ctx context.Context, v Visit, in DownloadRequest) ([]PurchaseFile, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	b := c.native
	var scope downloads.Scope
	switch {
	case in.Order != "":
		if in.Key != "" || in.Code != "" || in.Email != "" {
			return nil, ErrNoOrder
		}
		order, err := c.fileOrder(ctx, v, AttachmentAccess{Order: in.Order})
		if err != nil {
			return nil, err
		}
		scope.Purchase = order
	case in.Code != "":
		email := emailKey(in.Email)
		if email == "" {
			return nil, ErrInvalidEmail
		}
		if _, err := b.consume(ctx, b.scope, b.digest(b.scope, "download-recovery", email), email, in.Code, v.Shopper.IP); err != nil {
			return nil, err
		}
		scope.Address = email
	case in.Key != "":
		order, err := c.fileOrder(ctx, v, AttachmentAccess{Key: in.Key, Email: in.Email})
		if err != nil {
			return nil, err
		}
		scope.Purchase = order
	default:
		who, err := b.Resolve(ctx, b.scope, v.Session)
		if err != nil || who.ID <= 0 {
			return nil, ErrSignedOut
		}
		scope.Buyer = who.ID
	}
	rows, err := downloads.List(ctx, b.DB, scope)
	if err != nil {
		return nil, err
	}
	out := make([]PurchaseFile, 0, len(rows))
	end := strconv.FormatInt(b.now().Add(15*time.Minute).Unix(), 10)
	for _, row := range rows {
		f := PurchaseFile{DigitalGrant: row}
		if row.Status == "ready" {
			f.Proof = end + "." + base64.RawURLEncoding.EncodeToString(b.digest(b.scope, "download-grant", row.ID, end))
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Service) OpenDownload(ctx context.Context, v Visit, id, proof, attempt string) (*downloads.Transfer, error) {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	b := c.native
	end, signature, _ := strings.Cut(proof, ".")
	ts, e := strconv.ParseInt(end, 10, 64)
	mac, e2 := base64.RawURLEncoding.DecodeString(signature)
	grant, e3 := uuid.Parse(id)
	retry, e4 := uuid.Parse(attempt)
	if e != nil || e2 != nil || e3 != nil || e4 != nil || ts <= b.now().Unix() || !hmac.Equal(mac, b.digest(b.scope, "download-grant", id, end)) {
		return nil, downloads.ErrDenied
	}
	return downloads.Open(ctx, b.DB, grant, retry, v.Shopper.IP, v.Shopper.UserAgent)
}

func (s *Service) HasDownloads(ctx context.Context, v Visit, customer int64) bool {
	c, err := s.resolve(ctx, v)
	if err != nil {
		return false
	}
	found, err := downloads.HasPurchases(ctx, c.native.DB, customer)
	return err == nil && found
}
