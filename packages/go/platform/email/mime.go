package email

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"
)

// headerWidth is the folded header line length (RFC 5322 2.1.1 recommends 78).
const headerWidth = 78

// mimeMessage is the SMTP DATA of m: multipart/alternative with the text part first and the HTML
// second (the last part is the preferred one), both UTF-8 quoted-printable, so no body line is
// longer than 76 octets. Headers are RFC 2047 encoded and folded.
func mimeMessage(m Message, from *mail.Address, now time.Time) []byte {
	var raw bytes.Buffer
	header := func(name, value string) {
		raw.WriteString(fold(name+": "+value) + "\r\n")
	}
	header("From", from.String())
	header("To", addressList(m.To))
	if m.ReplyTo != "" {
		header("Reply-To", addressList([]string{m.ReplyTo}))
	}
	header("Subject", encodeHeader(m.Subject, len("Subject: ")))
	header("Date", now.Format(time.RFC1123Z))
	header("Message-ID", messageID(m.Key, from.Address))
	for _, h := range m.unsubscribeHeaders() {
		header(h[0], h[1])
	}
	boundary := newBoundary()
	header("MIME-Version", "1.0")
	header("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	raw.WriteString("\r\n")
	for _, part := range []struct{ kind, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		raw.WriteString("--" + boundary + "\r\n")
		raw.WriteString("Content-Type: " + part.kind + "; charset=UTF-8\r\n")
		raw.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		qp := quotedprintable.NewWriter(&raw)
		_, _ = qp.Write([]byte(part.body))
		_ = qp.Close()
		raw.WriteString("\r\n")
	}
	raw.WriteString("--" + boundary + "--\r\n")
	return raw.Bytes()
}

// newBoundary is a random multipart boundary of digits, which quoted-printable bodies cannot contain
// after "--" at a line start.
func newBoundary() string {
	n, err := rand.Int(rand.Reader, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
	if err != nil {
		return "000000000000000000000000000000merqa"
	}
	return "=_" + strings.Repeat("0", 30-len(n.String())) + n.String()
}

// messageID is stable for a delivery key, so a retried copy of the same delivery carries the same
// Message-ID, at the sender's domain. The key itself (store and event identifiers) is not exposed.
func messageID(key, address string) string {
	sum := sha256.Sum256([]byte("merqa-message-id\x00" + key))
	domain := address[strings.LastIndexByte(address, '@')+1:]
	return "<" + hex.EncodeToString(sum[:16]) + "@" + domain + ">"
}

// addressList renders addresses with encoded display names, one per comma.
func addressList(list []string) string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		if a, err := mail.ParseAddress(item); err == nil {
			out = append(out, a.String())
		}
	}
	return strings.Join(out, ", ")
}

// encodeHeader returns ASCII text as is and otherwise RFC 2047 Q encoded words of at most 75
// octets, the first fitting after a header name of first octets, joined by spaces for folding.
func encodeHeader(s string, first int) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			ascii = false
			break
		}
	}
	if ascii && !strings.Contains(s, "=?") {
		return s
	}
	const prefix, suffix = "=?UTF-8?q?", "?="
	var words []string
	var word strings.Builder
	limit := min(75, headerWidth-first)
	for _, r := range s {
		var enc strings.Builder
		var buf [utf8.UTFMax]byte
		n := utf8.EncodeRune(buf[:], r)
		for _, b := range buf[:n] {
			switch {
			case b == ' ':
				enc.WriteByte('_')
			case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', strings.IndexByte("!*+-/", b) >= 0:
				enc.WriteByte(b)
			default:
				enc.WriteString("=" + strings.ToUpper(hex.EncodeToString([]byte{b})))
			}
		}
		if word.Len() > 0 && len(prefix)+word.Len()+enc.Len()+len(suffix) > limit {
			words = append(words, prefix+word.String()+suffix)
			word.Reset()
			limit = 75
		}
		word.WriteString(enc.String())
	}
	if word.Len() > 0 {
		words = append(words, prefix+word.String()+suffix)
	}
	return strings.Join(words, " ")
}

// fold breaks a header line at spaces into lines of at most 78 octets, continuing with a space; a
// token longer than that stays whole (the transport limits headers to 998 octets).
func fold(line string) string {
	if len(line) <= headerWidth {
		return line
	}
	var out strings.Builder
	current := 0
	for i, token := range strings.Split(line, " ") {
		switch {
		case i == 0:
			out.WriteString(token)
			current = len(token)
		case current+1+len(token) > headerWidth && current > 1:
			out.WriteString("\r\n " + token)
			current = 1 + len(token)
		default:
			out.WriteString(" " + token)
			current += 1 + len(token)
		}
	}
	return out.String()
}

// truncateText cuts derived text to at most n bytes at a line end.
func truncateText(text string, n int) string {
	text = text[:n]
	if i := strings.LastIndexByte(text, '\n'); i > 0 {
		return text[:i+1]
	}
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}
