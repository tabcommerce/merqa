package notifications

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
)

const CustomerCodePath = "/api/internal/customer-code"

// CustomerLetter is short-lived transport, never a job argument or a stored document.
type CustomerLetter struct {
	Store    uuid.UUID `json:"store"`
	Source   uuid.UUID `json:"source"`
	Delivery uuid.UUID `json:"delivery"`
	At       int64     `json:"at"`
	Email    string    `json:"email"`
	Code     string    `json:"code"`
	// Locale is the language the shopper browses the storefront in (de_DE, zh_CN); the email is written in it,
	// else in the store's default language.
	Locale string `json:"locale,omitempty"`
}

func (l CustomerLetter) Valid(now time.Time) bool {
	a, err := mail.ParseAddress(l.Email)
	return l.Store != uuid.Nil && l.Source != uuid.Nil && l.Delivery != uuid.Nil && l.At <= now.Unix()+5 && l.At >= now.Unix()-60 && err == nil && a.Address == l.Email && len(l.Email) <= 254 && len(l.Code) == 6 && strings.Trim(l.Code, "0123456789") == "" && len(l.Locale) <= 35
}

func CustomerLetterMAC(key string, body []byte) string {
	k, err := hex.DecodeString(key)
	if err != nil || len(k) != 32 {
		return ""
	}
	m := hmac.New(sha256.New, k)
	m.Write([]byte("merqa/v1/customer-code\x00"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}
