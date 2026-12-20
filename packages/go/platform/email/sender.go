package email

import (
	"cmp"
	"encoding/json"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SenderProfile contains overrides only. Domain scopes LocalPart to a specific grant.
type SenderProfile struct {
	Name      string `json:"name"`
	ReplyTo   string `json:"reply_to"`
	Domain    string `json:"domain"`
	LocalPart string `json:"local_part"`
}

var localPart = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,63}$`)

func validSenderName(s string) bool {
	return utf8.RuneCountInString(s) <= 80 && !strings.ContainsAny(s, "<>@") && !strings.Contains(s, "=?") && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) < 0
}

func validReply(s string) bool {
	a, e := mail.ParseAddress(s)
	return len(s) <= 254 && !strings.ContainsAny(s, ",;\r\n") && e == nil && a.Address == s
}

func (p SenderProfile) Valid() bool {
	if !validSenderName(p.Name) || strings.TrimSpace(p.Name) != p.Name || p.ReplyTo != "" && !validReply(p.ReplyTo) {
		return false
	}
	return p.LocalPart == "" || p.Domain != "" && localPart.MatchString(p.LocalPart) && !strings.Contains(p.LocalPart, "..") && !strings.HasSuffix(p.LocalPart, ".") && len(p.LocalPart)+1+len(p.Domain) <= 254
}

// ApplySender uses store data at send time, so inherited fields follow store changes.
func (c *Config) ApplySender(raw []byte, name, contact string) (SenderProfile, string, string, error) {
	var p SenderProfile
	if !c.managed || json.Unmarshal(raw, &p) != nil {
		return p, "", "", ErrConfiguration
	}
	if p.Domain != c.customDomain {
		p.Domain = c.customDomain
		p.LocalPart = ""
	}
	if !p.Valid() {
		return p, "", "", ErrConfiguration
	}
	if p.LocalPart != "" {
		c.From = p.LocalPart + "@" + p.Domain
	}
	name = strings.TrimSpace(name)
	if !validSenderName(name) {
		name = ""
	}
	if !validReply(contact) {
		contact = ""
	}
	c.senderName = cmp.Or(p.Name, name)
	c.replyTo = cmp.Or(p.ReplyTo, contact)
	return p, name, contact, nil
}
