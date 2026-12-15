// Package sessions collects first-party session beacons (POST /__merqa/v) into
// anonymous aggregate counts and adds them to the platform's session_buffer,
// from where Jobs delivers them to the merchant's Woo
// (packages/contracts/analytics.md, "First-party sessions").
package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

const (
	// MaxBody is the largest beacon counted.
	MaxBody = 1024
	// maxKeys is the distinct dimension sets one instance keeps per store and
	// bucket; past it, source and landing fold into (other).
	maxKeys       = 500
	other         = "(other)"
	bucketSize    = 15 * time.Minute
	maxLanding    = 200
	maxUTM        = 100
	ratePerMinute = 60
	// Hard memory bounds during floods or prolonged DB outages.
	maxRateEntries  = 10000
	maxCountEntries = 5000
	// FlushInterval is how often counts go to the buffer; a crash loses at
	// most one interval (plan risk RISK-CRASH-LOSS).
	FlushInterval = 30 * time.Second
)

type Deps struct {
	DB     sqlc.DBTX
	Now    func() time.Time
	Logger *slog.Logger
}

// Beacon is one POST /__merqa/v as the route hands it over.
type Beacon struct {
	StoreID uuid.UUID
	// Origin is the request's Origin header; Self is the request's own
	// scheme://host.
	Origin, Self string
	UserAgent    string
	// ClientIP is used only in memory, for the rate limit.
	ClientIP string
	// Country is X-Merqa-Edge-Country from a verified Edge request, else "".
	Country string
	Body    []byte
}

// Key is one aggregate row: a store, a 15-minute UTC bucket and the dimensions.
type Key struct {
	StoreID                                   uuid.UUID
	Bucket                                    time.Time
	Channel, Source, Landing, Device, Country string
}

type Counts struct{ Sessions, Cart, Checkout int64 }

type storeBucket struct {
	store  uuid.UUID
	bucket time.Time
}

type allowance struct {
	tokens float64
	at     time.Time
}

// Collector validates beacons and keeps per-instance counts until the next flush.
//
// ponytail: counts live in memory and flush every 30 s (and on shutdown), so
// a crash loses at most one interval; upgrade to per-beacon buffer inserts if
// that loss becomes visible.
type Collector struct {
	deps   Deps
	mu     sync.Mutex
	counts map[Key]Counts
	// keys remembers the distinct dimension sets of each open bucket across
	// flushes, so the cap holds for the whole bucket.
	keys map[storeBucket]map[Key]bool
	// ponytail: the rate limit (60 a minute per store and client IP) is per
	// Storefront instance and in memory; with many instances a source gets 60
	// per instance. Upgrade path: the Edge's native rate limit for /__merqa/v.
	rate map[string]*allowance
}

func New(deps Deps) *Collector {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Collector{deps: deps, counts: map[Key]Counts{}, keys: map[storeBucket]map[Key]bool{}, rate: map[string]*allowance{}}
}

type body struct {
	E string `json:"e"`
	Visit
}

// Visit is a session's landing context: the beacon fields, and merqa_visit.d,
// which the attribution cookie hands to checkout as cur.d.
type Visit struct {
	P  string `json:"p"`
	R  string `json:"r"`
	US string `json:"us"`
	UM string `json:"um"`
	UC string `json:"uc"`
}

// Dimensions are what a session is counted under.
type Dimensions struct{ Channel, Source, Landing, Device, Country string }

// valid holds the beacon body rules for the landing context. No field may
// carry a control character: PostgreSQL text refuses NUL, and one such row
// would fail every flush of the batch it is in.
func (v Visit) valid() bool {
	return strings.HasPrefix(v.P, "/") && (v.R == "" || len(v.R) <= 253 && hostName.MatchString(strings.ToLower(v.R))) &&
		utf8.RuneCountInString(v.US) <= maxUTM && utf8.RuneCountInString(v.UM) <= maxUTM && utf8.RuneCountInString(v.UC) <= maxUTM &&
		printable(v.P) && printable(v.R) && printable(v.US) && printable(v.UM) && printable(v.UC)
}

func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// Dimensions are the dimensions the collector counts a session with this
// landing context under, seen with this UA and Edge country; false when its
// beacon would have been dropped. Checkout uses it to name the session an
// order converts (analytics.md "Converted sessions"). The 500-key fold into
// (other) is per instance and bucket and cannot be repeated here.
func (v Visit) Dimensions(userAgent, edgeCountry string) (Dimensions, bool) {
	if !v.valid() {
		return Dimensions{}, false
	}
	channel, source := classify(v.R, v.US, v.UM)
	return Dimensions{Channel: channel, Source: source, Landing: landing(v.P), Device: device(userAgent), Country: country(edgeCountry)}, true
}

var hostName = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)*$`)

// parse reads a beacon body strictly: one JSON object, known fields only.
func parse(raw []byte) (body, bool) {
	var b body
	if len(raw) > MaxBody {
		return b, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil {
		return b, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return b, false
	}
	return b, (b.E == "s" || b.E == "c" || b.E == "k") && b.Visit.valid()
}

// Collect counts b when every rule of the contract holds and reports whether
// it did. Nothing of the beacon but the derived dimensions is kept.
func (c *Collector) Collect(b Beacon) bool {
	if b.Origin == "" || b.Origin != b.Self || isBot(b.UserAgent) {
		return false
	}
	parsed, ok := parse(b.Body)
	if !ok {
		return false
	}
	d, _ := parsed.Dimensions(b.UserAgent, b.Country)
	now := c.deps.Now().UTC()
	k := Key{StoreID: b.StoreID, Bucket: now.Truncate(bucketSize), Channel: d.Channel, Source: d.Source, Landing: d.Landing, Device: d.Device, Country: d.Country}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.allow(b.StoreID.String()+"|"+rateSource(b.ClientIP), now) {
		return false
	}
	sb := storeBucket{b.StoreID, k.Bucket}
	seen := c.keys[sb]
	if seen == nil {
		seen = map[Key]bool{}
		c.keys[sb] = seen
	}
	if !seen[k] {
		if len(seen) >= maxKeys {
			k.Source, k.Landing = other, other
		} else {
			seen[k] = true
		}
	}
	n, exists := c.counts[k]
	if !exists && len(c.counts) >= maxCountEntries {
		return false
	}
	switch parsed.E {
	case "s":
		n.Sessions++
	case "c":
		n.Cart++
	case "k":
		n.Checkout++
	}
	c.counts[k] = n
	return true
}

// rateSource is the address the limit counts: IPv6 visitors by their /64,
// which one household or host usually holds.
func rateSource(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is6() || addr.Is4In6() {
		return ip
	}
	prefix, _ := addr.Prefix(64)
	return prefix.String()
}

// allow is a token bucket of 60 a minute; c.mu is held. A full table drops
// idle sources, then the least recently seen one: it never refuses every
// new visitor (SF1-08).
func (c *Collector) allow(source string, now time.Time) bool {
	a := c.rate[source]
	if a == nil {
		if len(c.rate) >= maxRateEntries {
			oldest, oldestAt := "", now
			for k, v := range c.rate {
				if now.Sub(v.at) >= time.Minute {
					delete(c.rate, k)
				} else if !v.at.After(oldestAt) {
					oldest, oldestAt = k, v.at
				}
			}
			if len(c.rate) >= maxRateEntries {
				delete(c.rate, oldest)
			}
		}
		a = &allowance{tokens: ratePerMinute, at: now}
		c.rate[source] = a
	}
	a.tokens = min(ratePerMinute, a.tokens+now.Sub(a.at).Minutes()*ratePerMinute)
	a.at = now
	if a.tokens < 1 {
		return false
	}
	a.tokens--
	return true
}

func landing(p string) string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	if len(p) > maxLanding {
		p = strings.ToValidUTF8(p[:maxLanding], "")
	}
	return p
}

func country(code string) string {
	if len(code) != 2 || code == "XX" || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
		return ""
	}
	return code
}

// drain takes the counts gathered since the last flush and forgets rate
// allowances and buckets that no longer matter.
func (c *Collector) drain() map[Key]Counts {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.counts
	c.counts = map[Key]Counts{}
	now := c.deps.Now().UTC()
	current := now.Truncate(bucketSize)
	for sb := range c.keys {
		if sb.bucket.Before(current) {
			delete(c.keys, sb)
		}
	}
	for source, a := range c.rate {
		if now.Sub(a.at) >= time.Minute {
			delete(c.rate, source)
		}
	}
	return out
}

// restore puts counts back after a failed write; they are not lost up to maxCountEntries.
func (c *Collector) restore(counts map[Key]Counts) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, n := range counts {
		m, exists := c.counts[k]
		if !exists && len(c.counts) >= maxCountEntries {
			continue
		}
		c.counts[k] = Counts{Sessions: m.Sessions + n.Sessions, Cart: m.Cart + n.Cart, Checkout: m.Checkout + n.Checkout}
	}
}

// Flush adds the counts gathered since the last flush to session_buffer in
// one statement. Rows the database rejects as invalid data are dropped (see
// write); on any other failure the unwritten counts stay for the next flush.
func (c *Collector) Flush(ctx context.Context) error {
	counts := c.drain()
	if len(counts) == 0 {
		return nil
	}
	rows := make([]countRow, 0, len(counts))
	for k, n := range counts {
		rows = append(rows, countRow{k, n})
	}
	dropped, unwritten, err := c.write(ctx, rows)
	if len(dropped) > 0 && c.deps.Logger != nil {
		c.deps.Logger.WarnContext(ctx, "session counts the database rejected were dropped", "rows", len(dropped))
	}
	if err != nil {
		back := make(map[Key]Counts, len(unwritten))
		for _, r := range unwritten {
			back[r.key] = r.counts
		}
		c.restore(back)
		return err
	}
	return nil
}

type countRow struct {
	key    Key
	counts Counts
}

// write adds rows in one statement. When the database rejects the statement
// as invalid data (SQLSTATE class 22 or 23), retrying it can never succeed,
// so write halves the batch and writes each half the same way: every row is
// written except those rejected on their own, which it returns as dropped,
// at the cost of about two statements per halving for each bad row. Any
// other error stops it and returns the rows not yet written.
func (c *Collector) write(ctx context.Context, rows []countRow) (dropped, unwritten []countRow, err error) {
	err = sqlc.New(c.deps.DB).AddSessionCounts(ctx, countParams(rows))
	if err == nil {
		return nil, nil, nil
	}
	if !rejectedData(err) {
		return nil, rows, err
	}
	if len(rows) == 1 {
		return rows, nil, nil
	}
	half := len(rows) / 2
	dropped, unwritten, err = c.write(ctx, rows[:half])
	if err != nil {
		return dropped, append(append([]countRow{}, unwritten...), rows[half:]...), err
	}
	more, unwritten, err := c.write(ctx, rows[half:])
	return append(dropped, more...), unwritten, err
}

// rejectedData reports a data exception (class 22, such as NUL or invalid
// UTF-8 in text) or an integrity constraint violation (class 23).
func rejectedData(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23"))
}

func countParams(rows []countRow) sqlc.AddSessionCountsParams {
	p := sqlc.AddSessionCountsParams{
		BucketStarts:     make([]pgtype.Timestamptz, 0, len(rows)),
		Channels:         make([]string, 0, len(rows)),
		Sources:          make([]string, 0, len(rows)),
		Landings:         make([]string, 0, len(rows)),
		Devices:          make([]string, 0, len(rows)),
		Countries:        make([]string, 0, len(rows)),
		Sessions:         make([]int64, 0, len(rows)),
		CartSessions:     make([]int64, 0, len(rows)),
		CheckoutSessions: make([]int64, 0, len(rows)),
	}
	for _, r := range rows {
		k, n := r.key, r.counts
		p.BucketStarts = append(p.BucketStarts, pgtype.Timestamptz{Time: k.Bucket, Valid: true})
		p.Channels, p.Sources, p.Landings = append(p.Channels, k.Channel), append(p.Sources, k.Source), append(p.Landings, k.Landing)
		p.Devices, p.Countries = append(p.Devices, k.Device), append(p.Countries, k.Country)
		p.Sessions, p.CartSessions, p.CheckoutSessions = append(p.Sessions, n.Sessions), append(p.CartSessions, n.Cart), append(p.CheckoutSessions, n.Checkout)
	}
	return p
}

// Run flushes every FlushInterval until ctx ends. The caller flushes once
// more after the server stops taking beacons.
func (c *Collector) Run(ctx context.Context) {
	ticker := time.NewTicker(FlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.Flush(ctx); err != nil && ctx.Err() == nil {
				c.deps.Logger.WarnContext(ctx, "session counts flush failed; kept for the next flush", "error", err)
			}
		}
	}
}

var ErrConsentBudget = errors.New("store consent budget exhausted")

// CountConsentInteraction increments a daily counter. No request metadata enters the row.
func (c *Collector) CountConsentInteraction(ctx context.Context, store uuid.UUID, market, event string) error {
	n, err := sqlc.New(c.deps.DB).CountConsentInteraction(ctx, sqlc.CountConsentInteractionParams{Market: market, Event: event})
	if err == nil && n == 0 {
		return ErrConsentBudget
	}
	return err
}
