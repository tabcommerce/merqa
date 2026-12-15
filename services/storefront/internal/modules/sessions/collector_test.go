package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	comparison "tabcommerce.io/domain/speedcomparison"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

const (
	iphone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
	ipad    = "Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
	windows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	self    = "https://shop.example"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

func collector(t *testing.T, deps Deps) (*Collector, *clock) {
	t.Helper()
	at := &clock{now: time.Date(2026, 10, 25, 13, 22, 10, 0, time.UTC)}
	if deps.Now == nil {
		deps.Now = at.Now
	}
	deps.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(deps), at
}

func beacon(store uuid.UUID, body string) Beacon {
	return Beacon{StoreID: store, Origin: self, Self: self, UserAgent: iphone, ClientIP: "192.0.2.4", Country: "US", Body: []byte(body)}
}

func key(store uuid.UUID, bucket time.Time, channel, source, landing, device, country string) Key {
	return Key{StoreID: store, Bucket: bucket, Channel: channel, Source: source, Landing: landing, Device: device, Country: country}
}

var bucket = time.Date(2026, 10, 25, 13, 15, 0, 0, time.UTC)

func TestCollectorCountsValidBeacons(t *testing.T) {
	c, _ := collector(t, Deps{})
	store := uuid.New()
	landing := `"p":"/products/tee","r":"www.google.com","us":"","um":"","uc":""`
	for _, body := range []string{`{"e":"s",` + landing + `}`, `{"e":"c",` + landing + `}`, `{"e":"k",` + landing + `}`, `{"e":"s",` + landing + `}`} {
		if !c.Collect(beacon(store, body)) {
			t.Fatalf("valid beacon %s was not counted", body)
		}
	}
	// Query and fragment are dropped; UTM decides the channel; country only
	// as two capital letters; device from the UA. Optional fields may be absent.
	paid := beacon(store, `{"e":"s","p":"/sale?utm_source=x#top","us":"Google","um":"cpc","uc":"autumn"}`)
	paid.UserAgent, paid.Country = ipad, "XX"
	direct := beacon(store, `{"e":"s","p":"/","r":""}`)
	direct.UserAgent, direct.Country = windows, "de"
	for _, b := range []Beacon{paid, direct} {
		if !c.Collect(b) {
			t.Fatalf("valid beacon %s was not counted", b.Body)
		}
	}
	got := c.drain()
	want := map[Key]Counts{
		key(store, bucket, "organic_search", "google.com", "/products/tee", "mobile", "US"): {Sessions: 2, Cart: 1, Checkout: 1},
		key(store, bucket, "paid_search", "google", "/sale", "tablet", ""):                  {Sessions: 1},
		key(store, bucket, "direct", "", "/", "desktop", ""):                                {Sessions: 1},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("counts = %v\nwant %v", got, want)
	}
	if len(c.drain()) != 0 {
		t.Error("a drain leaves counts behind")
	}
}

func TestCollectorRejectsForeignOversizedAndBotBeacons(t *testing.T) {
	c, _ := collector(t, Deps{})
	store := uuid.New()
	valid := `{"e":"s","p":"/","r":"","us":"","um":"","uc":""}`
	with := func(mutate func(*Beacon)) Beacon {
		b := beacon(store, valid)
		mutate(&b)
		return b
	}
	cases := map[string]Beacon{
		"foreign origin":       with(func(b *Beacon) { b.Origin = "https://evil.example" }),
		"other scheme":         with(func(b *Beacon) { b.Origin = "http://shop.example" }),
		"no origin":            with(func(b *Beacon) { b.Origin = "" }),
		"oversized":            beacon(store, `{"e":"s","p":"/`+strings.Repeat("a", 1024)+`"}`),
		"not json":             beacon(store, `e=s&p=/`),
		"trailing data":        beacon(store, valid+`{}`),
		"unknown field":        beacon(store, `{"e":"s","p":"/","cid":"123.456"}`),
		"unknown event":        beacon(store, `{"e":"pv","p":"/"}`),
		"no event":             beacon(store, `{"p":"/"}`),
		"relative path":        beacon(store, `{"e":"s","p":"products/tee"}`),
		"url as path":          beacon(store, `{"e":"s","p":"https://shop.example/"}`),
		"referrer url":         beacon(store, `{"e":"s","p":"/","r":"https://google.com/"}`),
		"referrer with spaces": beacon(store, `{"e":"s","p":"/","r":"goo gle.com"}`),
		"long utm":             beacon(store, `{"e":"s","p":"/","us":"`+strings.Repeat("x", 101)+`"}`),
		"wrong type":           beacon(store, `{"e":"s","p":"/","us":5}`),
		"empty ua":             with(func(b *Beacon) { b.UserAgent = "" }),
		"crawler": with(func(b *Beacon) {
			b.UserAgent = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
		}),
		"headless": with(func(b *Beacon) {
			b.UserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/120.0.0.0 Safari/537.36"
		}),
		"preview fetcher": with(func(b *Beacon) {
			b.UserAgent = "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)"
		}),
		"http library": with(func(b *Beacon) { b.UserAgent = "python-requests/2.31.0" }),
		"curl":         with(func(b *Beacon) { b.UserAgent = "curl/8.4.0" }),
	}
	for name, b := range cases {
		if c.Collect(b) {
			t.Errorf("%s: counted", name)
		}
	}
	if got := c.drain(); len(got) != 0 {
		t.Errorf("rejected beacons left counts: %v", got)
	}
	// The same body from a real browser on the store's own page counts.
	if !c.Collect(beacon(store, valid)) {
		t.Error("the valid beacon is rejected")
	}
}

func TestCollectorRateLimitsOneSource(t *testing.T) {
	c, at := collector(t, Deps{})
	store, other := uuid.New(), uuid.New()
	body := `{"e":"s","p":"/","r":""}`
	counted := 0
	for range 75 {
		if c.Collect(beacon(store, body)) {
			counted++
		}
	}
	if counted != 60 {
		t.Errorf("one store and IP counted %d of 75 beacons in a minute, want 60", counted)
	}
	elsewhere := beacon(store, body)
	elsewhere.ClientIP = "198.51.100.7"
	if !c.Collect(elsewhere) || !c.Collect(beacon(other, body)) {
		t.Error("another IP or another store is limited by this source")
	}
	at.add(time.Minute)
	if !c.Collect(beacon(store, body)) {
		t.Error("the source is still limited a minute later")
	}
	if got := c.drain()[key(store, bucket, "direct", "", "/", "mobile", "US")].Sessions; got != 62 {
		t.Errorf("sessions = %d, want 62", got)
	}
}

func TestCollectorFoldsLongTailIntoOther(t *testing.T) {
	c, at := collector(t, Deps{})
	store := uuid.New()
	path := func(i int) string { return fmt.Sprintf("/products/p%d", i) }
	// Distinct visitors, so the rate limit stays out of the way.
	visitor := func(i int, body string) Beacon {
		b := beacon(store, body)
		b.ClientIP = fmt.Sprintf("10.0.%d.%d", i/256, i%256)
		return b
	}
	for i := range maxKeys {
		c.Collect(visitor(i, `{"e":"s","p":"`+path(i)+`","r":"ref`+fmt.Sprint(i)+`.example"}`))
	}
	first := c.drain()
	if len(first) != maxKeys {
		t.Fatalf("%d keys before the cap, want %d", len(first), maxKeys)
	}
	// Past the cap (also after a flush in the same bucket), new keys fold into
	// (other); keys already seen keep their own row.
	c.Collect(beacon(store, `{"e":"s","p":"/new-a","r":"new.example"}`))
	c.Collect(beacon(store, `{"e":"c","p":"/new-b","us":"spam"}`))
	c.Collect(beacon(store, `{"e":"s","p":"`+path(3)+`","r":"ref3.example"}`))
	got := c.drain()
	want := map[Key]Counts{
		key(store, bucket, "referral", "(other)", "(other)", "mobile", "US"):    {Sessions: 1, Cart: 1},
		key(store, bucket, "referral", "ref3.example", path(3), "mobile", "US"): {Sessions: 1},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("past the cap = %v\nwant %v", got, want)
	}
	// The next bucket starts with a fresh allowance; long paths are capped.
	at.add(15 * time.Minute)
	long := "/" + strings.Repeat("a", 300)
	c.Collect(beacon(store, `{"e":"s","p":"`+long[:250]+`"}`))
	got = c.drain()
	next := bucket.Add(15 * time.Minute)
	if want := key(store, next, "direct", "", long[:200], "mobile", "US"); got[want].Sessions != 1 || len(got) != 1 {
		t.Errorf("next bucket = %v, want one row for %v", got, want)
	}
}

func TestFlushAddsAcrossInstances(t *testing.T) {
	pool := pgtest.Pool(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	a, _ := collector(t, Deps{DB: pool})
	b, _ := collector(t, Deps{DB: pool})
	shared := `"p":"/","r":"www.google.com"`
	for range 3 {
		a.Collect(beacon(store, `{"e":"s",`+shared+`}`))
		b.Collect(beacon(store, `{"e":"s",`+shared+`}`))
	}
	a.Collect(beacon(store, `{"e":"c",`+shared+`}`))
	b.Collect(beacon(store, `{"e":"k",`+shared+`}`))
	b.Collect(beacon(store, `{"e":"s","p":"/about"}`))
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, c := range []*Collector{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = c.Flush(ctx) }()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("flush: %v", errs)
	}
	type row struct {
		landing, channel         string
		sessions, cart, checkout int64
		claimed                  bool
	}
	read := func() []row {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT landing, channel, sessions, cart_sessions, checkout_sessions, batch_id IS NOT NULL
			FROM session_buffer ORDER BY landing, batch_id NULLS LAST`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.landing, &r.channel, &r.sessions, &r.cart, &r.checkout, &r.claimed); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	want := []row{{"/", "organic_search", 6, 1, 1, false}, {"/about", "direct", 1, 0, 0, false}}
	if got := read(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("buffer = %v\nwant %v", got, want)
	}
	// Jobs claims the rows; later counts for the same key start an open row
	// and never change the claimed batch.
	if _, err := pool.Exec(ctx, `UPDATE session_buffer SET batch_id = $1, claimed_at = now()`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	a.Collect(beacon(store, `{"e":"s",`+shared+`}`))
	if err := a.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	want = []row{{"/", "organic_search", 6, 1, 1, true}, {"/", "organic_search", 1, 0, 0, false}, {"/about", "direct", 1, 0, 0, true}}
	if got := read(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("after a claim = %v\nwant %v", got, want)
	}
	// Nothing left to write: a flush is a no-op.
	if err := a.Flush(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestFailedFlushKeepsCounts(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	c, _ := collector(t, Deps{DB: pool})
	c.Collect(beacon(store, `{"e":"s","p":"/"}`))
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Flush(cancelled); err == nil {
		t.Fatal("a flush on a cancelled context succeeded")
	}
	c.Collect(beacon(store, `{"e":"s","p":"/"}`))
	if got := c.drain()[key(store, bucket, "direct", "", "/", "mobile", "US")].Sessions; got != 2 {
		t.Errorf("after a failed flush sessions = %d, want 2", got)
	}
}

// Classification must survive the real buffer constraint before Jobs can deliver it.
func TestFlushPersistsEveryAttributionChannel(t *testing.T) {
	pool := pgtest.Pool(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	c, _ := collector(t, Deps{DB: pool})
	cases := []struct{ source, medium, channel string }{
		{"", "", "direct"}, {"google", "organic", "organic_search"},
		{"instagram", "social", "organic_social"}, {"newsletter", "email", "email"},
		{"partner", "referral", "referral"}, {"google", "cpc", "paid_search"},
		{"instagram", "paid_social", "paid_social"}, {"network", "display", "paid_other"},
	}
	for _, tt := range cases {
		for _, event := range []string{"s", "c", "k"} {
			if !c.Collect(beacon(store, fmt.Sprintf(`{"e":%q,"p":"/","us":%q,"um":%q}`, event, tt.source, tt.medium))) {
				t.Fatalf("rejected %s %s", tt.channel, event)
			}
		}
	}
	if err := c.Flush(ctx); err != nil {
		t.Fatalf("classified traffic cannot reach durable buffer: %v", err)
	}
	rows, err := pool.Query(ctx, `SELECT channel,sessions,cart_sessions,checkout_sessions FROM session_buffer`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]Counts{}
	for rows.Next() {
		var channel string
		var counts Counts
		if err := rows.Scan(&channel, &counts.Sessions, &counts.Cart, &counts.Checkout); err != nil {
			t.Fatal(err)
		}
		got[channel] = counts
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(cases) {
		t.Fatalf("stored channels: %v", got)
	}
	for _, tt := range cases {
		if got[tt.channel] != (Counts{Sessions: 1, Cart: 1, Checkout: 1}) {
			t.Errorf("%s: %+v", tt.channel, got[tt.channel])
		}
	}
}

// A checkout names its session by the landing context kept in merqa_visit.d; the
// dimensions it hands Woo must be the key the collector counted the session's
// start beacon under (analytics.md "Converted sessions").
func TestCheckoutSessionMatchesBeaconDimensions(t *testing.T) {
	for _, tc := range []struct {
		name        string
		visit       Visit
		ua, country string
	}{
		{"utm email on a phone", Visit{P: "/products/tee", R: "mail.google.com", US: "Newsletter ", UM: "Email", UC: "fall"}, iphone, "US"},
		{"search referrer on a tablet", Visit{P: "/", R: "www.google.co.uk"}, ipad, "GB"},
		{"direct on desktop, no edge country", Visit{P: "/shop/"}, windows, ""},
		{"paid social, invalid edge country", Visit{P: "/a?b#c", US: "instagram", UM: "paid_social"}, iphone, "XX"},
		{"long unicode landing and source", Visit{P: "/" + strings.Repeat("é", 150), US: strings.Repeat("Ü", 100)}, windows, "DE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := collector(t, Deps{})
			store := uuid.New()
			raw, _ := json.Marshal(struct {
				E string `json:"e"`
				Visit
			}{"s", tc.visit})
			b := beacon(store, string(raw))
			b.UserAgent, b.Country = tc.ua, tc.country
			if !c.Collect(b) {
				t.Fatalf("beacon %s not counted", raw)
			}
			var counted Key
			for k := range c.drain() {
				counted = k
			}
			got, ok := tc.visit.Dimensions(tc.ua, tc.country)
			want := Dimensions{Channel: counted.Channel, Source: counted.Source, Landing: counted.Landing, Device: counted.Device, Country: counted.Country}
			if !ok || got != want {
				t.Fatalf("checkout dims %+v (%v), beacon counted %+v", got, ok, want)
			}
		})
	}
	for _, bad := range []Visit{{P: "shop"}, {P: ""}, {P: "/", R: "not a host"}, {P: "/", US: strings.Repeat("x", 101)}, {P: "/", R: strings.Repeat("a", 254)}} {
		if _, ok := bad.Dimensions(windows, "US"); ok {
			t.Fatalf("%+v resolved, but its beacon would have been dropped", bad)
		}
	}
}

// SF1-01: PostgreSQL text holds no NUL, so a control character in any beacon
// field would make the whole flush fail; such beacons are not counted.
func TestVisitRejectsControlCharacters(t *testing.T) {
	for name, body := range map[string]string{
		"nul in path":        `{"e":"s","p":"/\u0000"}`,
		"nul after query":    `{"e":"s","p":"/?utm_source=\u0000"}`,
		"tab in path":        `{"e":"s","p":"/a\tb"}`,
		"newline in source":  `{"e":"s","p":"/","us":"news\nletter"}`,
		"unit sep in medium": `{"e":"s","p":"/","um":"cpc\u001f"}`,
		"del in campaign":    `{"e":"s","p":"/","uc":"x\u007f"}`,
		"nul in referrer":    `{"e":"s","p":"/","r":"google.com\u0000"}`,
	} {
		if _, ok := parse([]byte(body)); ok {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, ok := (Visit{P: "/", US: "a\x00"}).Dimensions(iphone, "US"); ok {
		t.Error("checkout names a session for a visit with a control character")
	}
	if _, ok := parse([]byte(`{"e":"s","p":"/café","us":"Google Ads"}`)); !ok {
		t.Error("printable text is rejected")
	}
}

// SF1-01: when the database rejects the batch as invalid data, the flush
// writes every other key and drops only the rows it rejects; nothing is kept
// to fail the next flush again.
func TestFlushDropsRowsTheDatabaseRejects(t *testing.T) {
	pool := pgtest.Pool(t)
	ctx := context.Background()
	a, b := pgtest.Store(t, pool), pgtest.Store(t, pool)
	c, _ := collector(t, Deps{DB: pool})
	c.Collect(beacon(a, `{"e":"s","p":"/"}`))
	c.Collect(beacon(b, `{"e":"s","p":"/about"}`))
	// Rows the database refuses: NUL and invalid UTF-8 (SQLSTATE 22021).
	c.mu.Lock()
	c.counts[key(a, bucket, "direct", "", "/\x00", "mobile", "US")] = Counts{Sessions: 1}
	c.counts[key(b, bucket, "direct", "", "/\xff", "mobile", "US")] = Counts{Sessions: 1}
	c.mu.Unlock()
	if err := c.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	var landings []string
	rows, err := pool.Query(ctx, `SELECT landing FROM session_buffer ORDER BY landing`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		landings = append(landings, l)
	}
	rows.Close()
	if fmt.Sprint(landings) != "[/ /about]" {
		t.Fatalf("buffer landings = %q, want the two valid keys", landings)
	}
	if left := c.drain(); len(left) != 0 {
		t.Fatalf("rejected rows were kept for the next flush: %v", left)
	}
	c.Collect(beacon(a, `{"e":"s","p":"/"}`))
	if err := c.Flush(ctx); err != nil {
		t.Fatalf("next flush: %v", err)
	}
}

func TestFullRateTableAdmitsNewSources(t *testing.T) {
	c, _ := collector(t, Deps{})
	store := uuid.New()
	body := `{"e":"s","p":"/","r":""}`
	for i := range maxRateEntries {
		b := beacon(store, body)
		b.ClientIP = fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
		c.Collect(b)
	}
	if n := len(c.rate); n != maxRateEntries {
		t.Fatalf("rate table holds %d sources before the new visitor", n)
	}
	fresh := beacon(store, body)
	fresh.ClientIP = "198.51.100.200"
	if !c.Collect(fresh) {
		t.Fatal("a full rate table refused a new visitor")
	}
	if n := len(c.rate); n > maxRateEntries {
		t.Fatalf("rate table grew to %d", n)
	}
}

func TestIPv6SourcesShareA64(t *testing.T) {
	c, _ := collector(t, Deps{})
	store := uuid.New()
	body := `{"e":"s","p":"/","r":""}`
	counted := 0
	for i := range 75 {
		b := beacon(store, body)
		b.ClientIP = fmt.Sprintf("2001:db8:1:2::%x", i+1)
		if c.Collect(b) {
			counted++
		}
	}
	if counted != 60 {
		t.Fatalf("one /64 counted %d of 75 beacons, want 60", counted)
	}
	other := beacon(store, body)
	other.ClientIP = "2001:db8:1:3::1"
	if !c.Collect(other) {
		t.Fatal("another /64 was limited")
	}
}

func TestSpeedComparisonUserAgentExcluded(t *testing.T) {
	c, _ := collector(t, Deps{})
	b := beacon(uuid.New(), `{"e":"s","p":"/products/shirt"}`)
	funnelInput := FunnelInput{Name: "PageView"}
	const browser = "fb.1.1790000000000.12"
	source := self + "/products/shirt/"
	now := time.Now()
	if _, accepted := funnelEvent(b, funnelInput, source, browser, "", now); !accepted {
		t.Fatal("shopper fixture did not qualify for the marketing funnel")
	}
	b.UserAgent = comparison.UserAgent
	if c.Collect(b) || len(c.drain()) != 0 {
		t.Fatal("a measurement counted as a shopper session")
	}
	if _, accepted := funnelEvent(b, funnelInput, source, browser, "", now); accepted {
		t.Fatal("a measurement qualified for the marketing funnel")
	}

}
