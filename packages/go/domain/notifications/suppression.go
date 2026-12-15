package notifications

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Bounces and complaints (notifications.md "Bounces and complaints"). The store's provider reports a
// permanent bounce or a spam complaint through its webhook; the address then enters public.email_suppressions
// until the merchant removes it.
//
// The policy follows common practice for transactional senders:
//   - A permanent (hard) bounce stops all mail to the address: it cannot arrive, and repeated hard bounces
//     damage the store's sender reputation with every mailbox provider.
//   - A complaint stops mail the recipient did not need to receive: review invitations and reminders and
//     subscription confirmations. Mail that completes a purchase or an account action (order confirmation,
//     shipment, refund, withdrawal acknowledgement, sign-in codes, mail to the store's own team) still goes,
//     because the recipient asked for it by ordering or signing in.
const (
	SuppressionBounced    = "bounced"
	SuppressionComplained = "complained"
)

// Querier is a pool, connection or transaction.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// SuppressionAddress is the key an address is listed under: the bare address, lower case. It is empty for
// text that is not one address.
func SuppressionAddress(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 320 || strings.ContainsAny(raw, "\r\n\x00") {
		return ""
	}
	a, err := mail.ParseAddress(raw)
	if err != nil || len(a.Address) < 3 || strings.Index(a.Address, "@") < 1 {
		return ""
	}
	return strings.ToLower(a.Address)
}

// Blocks reports whether a listing for reason stops a message of this kind.
func Blocks(reason string, transactional bool) bool {
	switch reason {
	case SuppressionBounced:
		return true
	case SuppressionComplained:
		return !transactional
	}
	return false
}

// Suppressed returns the listing reason when the store must not send this kind of message to the address,
// or "" when it may. An address it cannot read is not listed.
func Suppressed(ctx context.Context, q Querier, address string, transactional bool) (string, error) {
	key := SuppressionAddress(address)
	if key == "" {
		return "", nil
	}
	var reason string
	err := q.QueryRow(ctx, `SELECT reason FROM public.email_suppressions WHERE address = $1`, key).Scan(&reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if Blocks(reason, transactional) {
		return reason, nil
	}
	return "", nil
}
