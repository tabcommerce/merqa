package reviews

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func reviewUploadFixture(t *testing.T) (MediaIssuer, MediaAuthority, MediaUploadRequest) {
	t.Helper()
	db := pgtest.Pool(t)
	a := MediaAuthority{StoreID: pgtest.Store(t, db), SourceID: uuid.New()}
	ctx := t.Context()
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM stores WHERE singleton`) })
	if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,body,rating,author) VALUES($1,1,'text',4,'author') RETURNING id`, a.SourceID).Scan(&a.ReviewID); err != nil {
		t.Fatal(err)
	}
	d := sha256.Sum256([]byte("png"))
	return MediaIssuer{DB: db, Quota: func(context.Context, uuid.UUID) (int64, error) { return 100, nil }, TxLimit: func(context.Context, pgx.Tx, uuid.UUID) (int64, error) { return 1 << 30, nil }, Stage: assetstore.R2{Endpoint: "https://r2.example.test", Bucket: "private", AccessKeyID: "stage-signer", SecretAccessKey: "sentinel-private-never-ship"}}, a, MediaUploadRequest{RequestID: uuid.New(), ContentType: "image/png", Length: 3, SHA256: hex.EncodeToString(d[:])}
}

func TestObjectSecretsStayServerSide(t *testing.T) {
	i, a, r := reviewUploadFixture(t)
	ctx := t.Context()
	for _, bad := range []MediaAuthority{{}, {StoreID: a.StoreID, SourceID: a.SourceID}, {StoreID: uuid.New(), SourceID: a.SourceID, ReviewID: a.ReviewID}} {
		grant, err := i.Issue(ctx, bad, r)
		if err == nil || grant.PutURL != "" {
			t.Fatal("untrusted authority issued a grant")
		}
	}
	g, err := i.Issue(ctx, a, r)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(g)
	if err != nil || strings.Contains(string(raw), i.Stage.SecretAccessKey) {
		t.Fatal("private credential in grant")
	}
	var persisted string
	if err = i.DB.QueryRow(ctx, `SELECT to_jsonb(u)::text FROM commerce.review_media_uploads u WHERE id=$1`, g.ID).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(persisted, i.Stage.SecretAccessKey) || strings.Contains(persisted, "X-Amz-") {
		t.Fatal("durable record contains reusable credentials")
	}
}

func TestScopedReviewUploadReservation(t *testing.T) {
	i, a, r := reviewUploadFixture(t)
	ctx := t.Context()
	at := time.Now().UTC().Truncate(time.Second)
	i.Now = func() time.Time { return at }
	var serverUnix atomic.Int64
	serverUnix.Store(at.Unix())
	stage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !validFixtureSignature(req, i.Stage.SecretAccessKey, serverUnix.Load()) {
			http.Error(w, "invalid capability", http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != "png" {
			t.Error("unexpected staged bytes")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer stage.Close()
	i.Stage.Endpoint = stage.URL
	for _, change := range []func(*MediaAuthority){func(b *MediaAuthority) { b.SourceID = uuid.New() }, func(b *MediaAuthority) { b.ReviewID++ }, func(b *MediaAuthority) { b.StoreID = uuid.New() }} {
		b := a
		change(&b)
		if g, err := i.Issue(ctx, b, r); !errors.Is(err, ErrMediaAuthority) || g.PutURL != "" {
			t.Fatalf("foreign review, source or store: %v", err)
		}
	}
	for _, extra := range []string{`"key":"../other"`, `"store_id":"other"`, `"bucket":"public"`, `"method":"GET"`} {
		raw, _ := json.Marshal(r)
		if _, err := DecodeMediaUploadRequest(append(raw[:len(raw)-1], []byte(","+extra+"}")...)); err == nil {
			t.Fatal("accepted upload destination override")
		}
	}
	for _, bad := range []struct {
		mime string
		size int64
	}{{"image/svg+xml", 3}, {"text/html", 3}, {"image/png", 5<<20 + 1}, {"video/mp4", 20<<20 + 1}, {"image/jpeg", 0}} {
		x := r
		x.ContentType = bad.mime
		x.Length = bad.size
		if _, err := i.Issue(ctx, a, x); !errors.Is(err, ErrMediaUpload) {
			t.Fatalf("unbounded input: %v", err)
		}
	}
	if _, err := i.DB.Exec(ctx, `INSERT INTO merchant_media_usage(allocated_bytes) VALUES(97)`); err != nil {
		t.Fatal(err)
	}
	var admitted, denied atomic.Int32
	var wg sync.WaitGroup
	var winners = make(chan MediaUploadRequest, 8)
	for range 8 {
		wg.Go(func() {
			x := r
			x.RequestID = uuid.New()
			_, err := i.Issue(ctx, a, x)
			switch {
			case err == nil:
				admitted.Add(1)
				winners <- x
			case errors.Is(err, ErrMediaQuota):
				denied.Add(1)
			default:
				t.Errorf("unexpected result: %v", err)
			}
		})
	}
	wg.Wait()
	if admitted.Load() != 1 || denied.Load() != 7 {
		t.Fatalf("shared quota allowed %d denied %d", admitted.Load(), denied.Load())
	}
	r = <-winners
	g, err := i.Issue(ctx, a, r)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(g.PutURL)
	if err != nil {
		t.Fatal(err)
	}
	want := "/private/stores/" + a.StoreID.String() + "/reviews/" + strconv.FormatInt(a.ReviewID, 10) + "/stage/" + g.ID.String()
	ttl, _ := strconv.Atoi(u.Query().Get("X-Amz-Expires"))
	if u.Path != want || u.Query().Get("X-Amz-SignedHeaders") != "content-length;content-type;host" || ttl < 1 || ttl > 300 || g.Headers["Content-Length"] != "3" || g.Headers["Content-Type"] != "image/png" {
		t.Fatal("unsigned or unconstrained grant")
	}
	for _, test := range []struct {
		method, path, body, mime string
		age                      int64
		status                   int
	}{
		{"PUT", want, "png", "image/png", 0, 204}, {"GET", want, "png", "image/png", 0, 403},
		{"PUT", want + "-other", "png", "image/png", 0, 403}, {"PUT", want, "png!", "image/png", 0, 403},
		{"PUT", want, "png", "image/jpeg", 0, 403}, {"PUT", want, "png", "image/png", 300, 403},
	} {
		serverUnix.Store(at.Unix() + test.age)
		target := *u
		target.Path = test.path
		req, err := http.NewRequestWithContext(ctx, test.method, target.String(), strings.NewReader(test.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", test.mime)
		res, err := stage.Client().Do(req)
		if err != nil {
			t.Fatal("stage request failed")
		}
		res.Body.Close()
		if res.StatusCode != test.status {
			t.Fatalf("stage accepted wrong capability: got %d want %d", res.StatusCode, test.status)
		}
	}
	x := r
	x.Length++
	if _, err = i.Issue(ctx, a, x); !errors.Is(err, ErrMediaConflict) {
		t.Fatalf("changed retry: %v", err)
	}
}

// Local object endpoint: verify the wire request against SigV4, independently
// of the issuing package; do not simply compare it to the expected method/key.
func validFixtureSignature(r *http.Request, secret string, now int64) bool {
	q := r.URL.Query()
	at, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	if err != nil {
		return false
	}
	ttl, err := strconv.ParseInt(q.Get("X-Amz-Expires"), 10, 64)
	if err != nil || now < at.Unix() || now >= at.Unix()+ttl {
		return false
	}
	credential := strings.Split(q.Get("X-Amz-Credential"), "/")
	if len(credential) != 5 {
		return false
	}
	signature, err := hex.DecodeString(q.Get("X-Amz-Signature"))
	if err != nil {
		return false
	}
	q.Del("X-Amz-Signature")
	headers := "content-length:" + strconv.FormatInt(r.ContentLength, 10) + "\ncontent-type:" + r.Header.Get("Content-Type") + "\nhost:" + r.Host + "\n"
	canonical := strings.Join([]string{r.Method, r.URL.EscapedPath(), q.Encode(), headers, q.Get("X-Amz-SignedHeaders"), "UNSIGNED-PAYLOAD"}, "\n")
	hash := sha256.Sum256([]byte(canonical))
	toSign := strings.Join([]string{q.Get("X-Amz-Algorithm"), q.Get("X-Amz-Date"), strings.Join(credential[1:], "/"), hex.EncodeToString(hash[:])}, "\n")
	mac := func(key []byte, data string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(data))
		return h.Sum(nil)
	}
	key := []byte("AWS4" + secret)
	for _, part := range credential[1:] {
		key = mac(key, part)
	}
	return hmac.Equal(signature, mac(key, toSign))
}

func TestReviewMediaSlotsExpiryDowngradeAndOrphanCleanup(t *testing.T) {
	i, a, r := reviewUploadFixture(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	i.Now = func() time.Time { return now }
	var g MediaUploadGrant
	for n := 0; n < 6; n++ {
		r.RequestID = uuid.New()
		var err error
		g, err = i.Issue(ctx, a, r)
		if n < 5 && err != nil || n == 5 && !errors.Is(err, ErrMediaSlots) {
			t.Fatalf("photo %d: %v", n+1, err)
		}
	}
	r.ContentType = "video/webm"
	r.RequestID = uuid.New()
	g, err := i.Issue(ctx, a, r)
	if err != nil {
		t.Fatal(err)
	}
	x := r
	x.RequestID = uuid.New()
	if _, err = i.Issue(ctx, a, x); !errors.Is(err, ErrMediaSlots) {
		t.Fatalf("second video: %v", err)
	}
	now = now.Add(time.Minute)
	retry, err := i.Issue(ctx, a, r)
	if err != nil || retry.ID != g.ID || !retry.ExpiresAt.Equal(g.ExpiresAt) {
		t.Fatal("grant renewed on retry")
	}
	u, _ := url.Parse(retry.PutURL)
	if u.Query().Get("X-Amz-Expires") != "240" {
		t.Fatal("original expiry not respected")
	}
	if state, err := i.Complete(ctx, a, g.ID); err != nil || state != "queued" {
		t.Fatalf("queue validation: %s, %v", state, err)
	}
	retry, err = i.Issue(ctx, a, r)
	if err != nil || retry.PutURL != "" || retry.State != "queued" {
		t.Fatal("queued upload got a new URL")
	}
	if _, err = i.DB.Exec(ctx, `INSERT INTO merchant_media_retention(state,entitled,observed_at) VALUES('grace_retention',false,now())`); err != nil {
		t.Fatal(err)
	}
	if _, err = i.Issue(ctx, a, x); !errors.Is(err, ErrMediaEntitlement) {
		t.Fatalf("downgrade issued a new URL: %v", err)
	}
	if _, err = i.Complete(ctx, a, g.ID); !errors.Is(err, ErrMediaEntitlement) {
		t.Fatalf("downgrade allowed completion: %v", err)
	}
	if n, err := i.Reap(ctx, a.StoreID); err != nil || n != 15 {
		t.Fatalf("reserved photos not refunded: %d, %v", n, err)
	}
	if n, err := i.Reap(ctx, a.StoreID); err != nil || n != 0 {
		t.Fatal("double refund")
	}
	if pending, err := i.PendingStageCleanup(ctx, a.StoreID); err != nil || len(pending) != 0 {
		t.Fatal("orphan deletion raced outstanding upload URL")
	}
	now = g.ExpiresAt.Add(time.Minute)
	pending, err := i.PendingStageCleanup(ctx, a.StoreID)
	if err != nil || len(pending) != 5 {
		t.Fatalf("orphan cleanup: %d candidates, %v", len(pending), err)
	}
	for _, item := range pending {
		if err := i.AckStageCleanup(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	if pending, err = i.PendingStageCleanup(ctx, a.StoreID); err != nil || len(pending) != 0 {
		t.Fatal("cleanup acknowledgement lost")
	}
	if _, err = i.DB.Exec(ctx, `UPDATE merchant_media_retention SET state='active',entitled=true WHERE true`); err != nil {
		t.Fatal(err)
	}
	x.ContentType = "image/jpeg"
	fresh, err := i.Issue(ctx, a, x)
	if err != nil {
		t.Fatal(err)
	}
	now = fresh.ExpiresAt
	if _, err = i.Complete(ctx, a, fresh.ID); !errors.Is(err, ErrMediaExpired) {
		t.Fatalf("late completion: %v", err)
	}
	if _, err = i.Issue(ctx, a, x); !errors.Is(err, ErrMediaExpired) {
		t.Fatal("expired request renewed")
	}
	if n, err := i.Reap(ctx, a.StoreID); err != nil || n != 3 {
		t.Fatalf("expired reservation: %d %v", n, err)
	}
}

func TestMediaReservationRechecksAuthorityAfterBilling(t *testing.T) {
	i, a, r := reviewUploadFixture(t)
	ctx := t.Context()
	providerErr := errors.New("provider unavailable")
	i.Quota = func(context.Context, uuid.UUID) (int64, error) { return 0, providerErr }
	if g, err := i.Issue(ctx, a, r); !errors.Is(err, providerErr) || g.PutURL != "" {
		t.Fatalf("provider failure: %v", err)
	}
	i.Quota = func(context.Context, uuid.UUID) (int64, error) { return 0, nil }
	if g, err := i.Issue(ctx, a, r); !errors.Is(err, ErrMediaEntitlement) || g.PutURL != "" {
		t.Fatalf("free: %v", err)
	}
	i.Quota = func(ctx context.Context, store uuid.UUID) (int64, error) {
		if store != a.StoreID {
			t.Fatal("provider checked another tenant")
		}
		// The review is trashed during the provider read. Its row must be unlocked
		// here, yet the now-stale authority must not be admitted on return.
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err := i.DB.Exec(short, `UPDATE commerce.review_records SET status='trash' WHERE id=$1`, a.ReviewID)
		return 100, err
	}
	if g, err := i.Issue(ctx, a, r); !errors.Is(err, ErrMediaAuthority) || g.PutURL != "" {
		t.Fatalf("revoked while checking billing: %v", err)
	}
	var count int
	if err := i.DB.QueryRow(ctx, `SELECT count(*) FROM commerce.review_media_uploads WHERE true`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("denied request reserved bytes: %v", err)
	}
}

func TestMediaReservationUsesPaidTierAfterProviderRead(t *testing.T) {
	i, a, r := reviewUploadFixture(t)
	ctx := t.Context()
	const limit int64 = 50
	if _, err := i.DB.Exec(ctx, `INSERT INTO merchant_media_usage(allocated_bytes) VALUES($1)`, limit-r.Length); err != nil {
		t.Fatal(err)
	}
	// The configured provider limit is 100. The current transaction permits only 50.
	i.TxLimit = func(context.Context, pgx.Tx, uuid.UUID) (int64, error) { return limit, nil }
	over := r
	over.RequestID, over.Length = uuid.New(), r.Length+1
	if g, err := i.Issue(ctx, a, over); !errors.Is(err, ErrMediaQuota) || g.PutURL != "" {
		t.Fatalf("stale provider admitted over-limit upload: signed=%t err=%v", g.PutURL != "", err)
	}
	g, err := i.Issue(ctx, a, r)
	if err != nil || g.PutURL == "" {
		t.Fatalf("exactly at transaction limit: %v", err)
	}
	// A still-positive provider receipt cannot renew a capability or queue an
	// existing reservation once the paid P2 entitlement disappears.
	i.TxLimit = func(context.Context, pgx.Tx, uuid.UUID) (int64, error) { return 0, nil }
	if again, err := i.Issue(ctx, a, r); !errors.Is(err, ErrMediaEntitlement) || again.PutURL != "" {
		t.Fatalf("renewed without a paid tier: %v", err)
	}
	if _, err := i.Complete(ctx, a, g.ID); !errors.Is(err, ErrMediaEntitlement) {
		t.Fatalf("queued without a paid tier: %v", err)
	}
	i.TxLimit = nil
	if again, err := i.Issue(ctx, a, r); !errors.Is(err, ErrMediaEntitlement) || again.PutURL != "" {
		t.Fatalf("missing transaction policy renewed a grant: %v", err)
	}
	var used int64
	var reserved int
	if err := i.DB.QueryRow(ctx, `SELECT allocated_bytes,(SELECT count(*) FROM commerce.review_media_uploads WHERE state='reserved') FROM merchant_media_usage WHERE true`).Scan(&used, &reserved); err != nil || used != limit || reserved != 1 {
		t.Fatalf("usage=%d reserved=%d: %v", used, reserved, err)
	}
}
