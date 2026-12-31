package bootstrap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/http/routes/cart"
	"tabcommerce.io/storefront/internal/modules/account"
	"tabcommerce.io/storefront/internal/svc"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func supportEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("EDGE_ORIGIN_SECRET", "")
	for _, name := range []string{"MERQA_MANAGED_MEDIA", "SUPPORT_S3_ENDPOINT", "SUPPORT_S3_REGION", "SUPPORT_S3_BUCKET", "SUPPORT_S3_ACCESS_KEY_ID", "SUPPORT_S3_SECRET_ACCESS_KEY"} {
		t.Setenv(name, "")
	}
}

func supportPrefix(t *testing.T, body string) string {
	t.Helper()
	var response struct {
		Data struct {
			Prefix string `json:"send_prefix"`
		}
	}
	if err := json.Unmarshal([]byte(body), &response); err != nil {
		t.Fatal(err)
	}
	prefix := response.Data.Prefix
	if _, err := hex.DecodeString(prefix); err != nil || len(prefix) != 16 || strings.ToLower(prefix) != prefix {
		t.Fatal("expected an opaque send prefix")
	}
	return prefix
}

func TestStorefrontSupport(t *testing.T) {
	supportEnvironment(t)
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), "INSERT INTO domains(host,kind,is_primary) VALUES ('shop.test','custom',true)"); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", AdminOrigin: "https://console.test", Secure: true, AssetsDir: t.TempDir()}, DB: db, SealingKey: key, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	modules := NewModules(sc)
	router := NewRouter(sc, modules)
	const shop = "https://shop.test"
	for _, host := range []string{shop, "https://rogue.test"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", host+"/.well-known/merqa", nil))
		if host == shop {
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"owner_mcp":"https://console.test/mcp"`) || w.Header().Get("Set-Cookie") != "" {
				t.Fatal(w.Code, w.Body.String())
			}
		} else if w.Code == 200 {
			t.Fatal("unexpected discovery")
		}
	}
	const path = "/api/storefront/v1/support"
	request := func(method, host, suffix, origin string, cookie *http.Cookie, body, mime string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, host+path+suffix, strings.NewReader(body))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if mime != "" {
			r.Header.Set("Content-Type", mime)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s status %d, want %d: %.256s", method, suffix, w.Code, status, w.Body.String())
		}
		return w
	}
	visit := func() *http.Cookie {
		t.Helper()
		w := request("GET", shop, "", "", nil, "", "", 200)
		for _, c := range w.Result().Cookies() {
			if c.Name == "__Host-merqa_support" && len(c.Value) >= 32 && c.HttpOnly && c.Path == "/" && c.Domain == "" && c.Secure && c.SameSite == http.SameSiteStrictMode && strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				return c
			}
		}
		t.Fatal("missing private visitor cookie")
		return nil
	}
	request("GET", shop, "", "", nil, "", "", 404)
	request("GET", shop, "/availability", "https://other.test", nil, "", "", 403)
	request("GET", "https://other.test", "/availability", "", nil, "", "", 404)
	owner := uuid.New()
	setVisitorAccess := func(enabled bool, version int64, key string) {
		t.Helper()
		_, err := modules.Support.UpdateSettings(t.Context(), owner, support.SettingsCommand{
			Enabled: enabled, ExpectedVersion: version, IdempotencyKey: key,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	setVisitorAccess(true, 0, "open")
	guest, other := visit(), visit()
	prefix := supportPrefix(t, request("GET", shop, "", "", guest, "", "", 200).Body.String())
	message := `{"text":"Private order question","idempotency_key":"` + prefix + `retry-1"}`
	const jsonType = "application/json"
	request("POST", shop, "", shop, nil, message, jsonType, 403)
	request("POST", shop, "", "https://bad.test", guest, message, jsonType, 403)
	request("POST", shop, "", "", guest, message, jsonType, 403)
	request("GET", "https://unknown.test", "", "", guest, "", "", 404)
	request("POST", shop, "", shop, other, message, jsonType, 412)
	request("POST", shop, "", shop, guest, strings.Replace(message, "retry-1", "", 1), jsonType, 412)
	if supportPrefix(t, request("POST", shop, "", shop, guest, message, jsonType, 200).Body.String()) != prefix {
		t.Fatal("send changed the session binding")
	}
	request("POST", shop, "", shop, guest, message, jsonType, 200)
	request("POST", shop, "", shop, guest, strings.Replace(message, "Private", "Another", 1), jsonType, 409)
	request("POST", shop, "", shop, guest, `{"text":"bad","order_id":"17","idempotency_key":"`+prefix+`spoof"}`, jsonType, 403)
	request("POST", shop, "", shop, guest, `{"text":"bad","customer_id":"71","idempotency_key":"spoof2"}`, jsonType, 400)
	signal := request("GET", shop, "/events?after=0", "", guest, "", "", 200)
	if !strings.HasPrefix(signal.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(signal.Body.String(), "event: changed") || strings.Contains(signal.Body.String(), "Private") {
		t.Fatal(signal.Body.String())
	}
	got := request("GET", shop, "", "", guest, "", "", 200).Body.String()
	if strings.Count(got, "Private order question") != 1 || strings.Contains(got, "conversation") || strings.Contains(got, guest.Value) {
		t.Fatalf("unexpected visitor transcript: %s", got)
	}
	if strings.Contains(request("GET", shop, "", "", other, "", "", 200).Body.String(), "Private") || strings.Contains(request("GET", shop, "?after=1", "", guest, "", "", 200).Body.String(), "Private") {
		t.Fatal("wrong visitor or page")
	}

	request("GET", shop, "?after=-1", "", guest, "", "", 400)
	request("POST", shop, "", shop, guest, `{"action":"takeover","text":"hello","idempotency_key":"inject"}`, jsonType, 400)
	request("POST", shop, "", shop, guest, strings.Repeat("z", 65537), jsonType, 413)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	upload := func(visitor *http.Cookie, blob []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		if err := writer.WriteField("idempotency_key", prefix+"upload-1"); err != nil {
			t.Fatal(err)
		}
		part, err := writer.CreateFormFile("file", "photo.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(blob); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return request("POST", shop, "", shop, visitor, form.String(), writer.FormDataContentType(), status)
	}
	upload(other, picture.Bytes(), 412)
	var stored bool
	if err := db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM commerce.support_files) OR EXISTS (SELECT FROM commerce.support_daily)").Scan(&stored); err != nil || stored {
		t.Fatal("rejected upload persisted a file or consumed daily quota", err)
	}
	upload(guest, []byte("<script>"), 400)
	upload(guest, make([]byte, 5<<20+1), 413)
	sent := upload(guest, append(picture.Bytes(), []byte("trailing")...), 200)
	var posted struct {
		Data struct {
			Messages []struct{ File struct{ ID string } }
		}
	}
	if err := json.Unmarshal(sent.Body.Bytes(), &posted); err != nil || len(posted.Data.Messages) != 1 || posted.Data.Messages[0].File.ID == "" {
		t.Fatalf("upload %v %s", err, sent.Body)
	}
	filePath := "/files/" + posted.Data.Messages[0].File.ID
	request("GET", shop, filePath, "", nil, "", "", 403)
	request("GET", shop, filePath, "", other, "", "", 404)
	download := request("GET", shop, filePath, "", guest, "", "", 200)
	if download.Header().Get("Content-Type") != "image/png" || download.Header().Get("Content-Disposition") != "attachment" || download.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(download.Body.Bytes(), picture.Bytes()) {
		t.Fatal("unsafe download")
	}
	setVisitorAccess(false, 1, "close")
	request("GET", shop, "", "", guest, "", "", 404)
	request("POST", shop, "", shop, guest, message, jsonType, 404)
	request("GET", shop, filePath, "", guest, "", "", 404)
	request("DELETE", shop, "", "https://bad.test", guest, "", "", 403)
	removed := request("DELETE", shop, "", shop, guest, "", "", 204)
	if removed.Header().Get("Set-Cookie") != "" {
		t.Fatal("deleting one conversation changed the shared browser cookie")
	}
	setVisitorAccess(true, 2, "reopen")
	if strings.Contains(request("GET", shop, "", "", guest, "", "", 200).Body.String(), "Private") {
		t.Fatal("erased transcript still readable")
	}

	request("GET", shop, filePath, "", guest, "", "", 404)
	var limited bool
	for range 21 {
		req := httptest.NewRequest("POST", shop+path, strings.NewReader("bad json"))
		req.Header.Set("Origin", shop)
		req.Header.Set("Content-Type", jsonType)
		req.AddCookie(other)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code == 429 && w.Header().Get("Retry-After") != "" {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("missing write limit")
	}
	if _, err := db.Exec(t.Context(), "UPDATE stores SET password_enabled=true,password='fixture' WHERE singleton"); err != nil {
		t.Fatal(err)
	}
	request("GET", shop, "", "", other, "", "", 401)
}

// The same browser retains its support cookie across account changes. Only a
// current account session may open a customer's thread or link its orders.
func TestStorefrontSupportIdentity(t *testing.T) {
	supportEnvironment(t)
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	store := nativefixture.New(t, db)
	store.Markets(nativefixture.USMarket)
	store.Exec("INSERT INTO domains(host,kind,is_primary) VALUES ('shop.test','custom',true)")
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", Secure: true, AssetsDir: t.TempDir()}, DB: db, SealingKey: key, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	modules := NewModules(sc)
	router := NewRouter(sc, modules)
	settings, err := modules.Support.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = modules.Support.UpdateSettings(ctx, uuid.New(), support.SettingsCommand{Enabled: true, ExpectedVersion: settings.Version, IdempotencyKey: "open"}); err != nil {
		t.Fatal(err)
	}

	var code string
	now := time.Now()
	native := &account.Native{DB: db, Key: key, Now: func() time.Time { return now }, Deliver: func(_ context.Context, _ account.CustomerScope, _, _, issued string) error { code = issued; return nil }}
	auth, err := native.For(store.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope := account.CustomerScope{Store: store.ID, Source: nativesource.ID(store.ID)}
	login := func(email string) string {
		t.Helper()
		const ip = "192.0.2.3"
		code = ""
		if err := auth.Request(ctx, scope, email, ip); err != nil {
			t.Fatal(err)
		}
		token, err := auth.Exchange(ctx, scope, email, code, ip)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	alice := store.ID64("INSERT INTO commerce.customers(email) VALUES('alice@example.test') RETURNING id")
	store.Exec("INSERT INTO commerce.customers(email) VALUES('bob@example.test')")
	store.Exec("INSERT INTO commerce.orders(id,customer_id) VALUES(91,$1)", alice)
	a, b := login("alice@example.test"), login("bob@example.test")

	const shop = "https://shop.test"
	const path = shop + "/api/storefront/v1/support"
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, session, suffix, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path+suffix, strings.NewReader(body))
		r.Header.Set("Origin", shop)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		for _, cookie := range jar.Cookies(r.URL) {
			r.AddCookie(cookie)
		}
		if session != "" {
			cookie, err := http.ParseSetCookie((cart.Cookies{Secure: true}).CustomerCookie(session, 0, false, time.Now()))
			if err != nil {
				t.Fatal(err)
			}
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s status %d, want %d", method, w.Code, want)
		}
		if want == 401 {
			if !strings.Contains(w.Body.String(), "sign_in_required") || !strings.Contains(w.Header().Get("Set-Cookie"), "__Host-merqa_customer=;") || !strings.Contains(w.Header().Get("Set-Cookie"), "Max-Age=0") {
				t.Fatal("expired customer session was not cleared")
			}
		}
		jar.SetCookies(r.URL, w.Result().Cookies())
		if strings.Contains(w.Body.String(), "customer_id") || strings.Contains(w.Body.String(), "order_id") {
			t.Fatal("exposed internal customer identifiers")
		}
		return w.Body.String()
	}
	call := func(method, session, body string, want int) string {
		t.Helper()
		return request(method, session, "", body, want)
	}
	opened := call("GET", "", "", 200)
	if !strings.Contains(call("POST", a, `{"text":"unbound","idempotency_key":"unbound"}`, 412), "support_session_changed") {
		t.Fatal("missing session change error")
	}
	guestPrefix := supportPrefix(t, opened)
	alicePrefix := supportPrefix(t, call("GET", a, "", 200))
	bobPrefix := supportPrefix(t, call("GET", b, "", 200))
	guestMessage := `{"text":"guest-only","idempotency_key":"` + guestPrefix + `first"}`
	aliceText := `{"text":"alice-only","idempotency_key":"` + alicePrefix + `first"}`
	message := `{"text":"alice-only","order_id":"91","idempotency_key":"` + alicePrefix + `first"}`
	// A different tab can change the session between reading and sending,
	// including when the customer signs back in to the same account.
	call("POST", a, guestMessage, 412)
	call("POST", "", aliceText, 412)
	call("POST", b, aliceText, 412)
	now = now.Add(2 * time.Minute)
	call("POST", login("alice@example.test"), aliceText, 412)
	var created bool
	if err := db.QueryRow(ctx, "SELECT EXISTS (SELECT FROM commerce.support_conversations) OR EXISTS (SELECT FROM commerce.support_messages)").Scan(&created); err != nil || created {
		t.Fatal("a stale send created a conversation or message", err)
	}
	call("POST", "", guestMessage, 200)
	call("POST", a, message, 200)
	call("POST", a, message, 200)
	call("POST", b, message, 412)
	call("POST", b, strings.Replace(message, alicePrefix, bobPrefix, 1), 403)
	call("POST", b, `{"text":"bob-only","idempotency_key":"`+bobPrefix+`first"}`, 200)
	check := func(session, allowed string) {
		t.Helper()
		body := call("GET", session, "", 200)
		for _, v := range []string{"alice-only", "bob-only", "guest-only"} {
			if strings.Contains(body, v) != (allowed == v) {
				t.Fatalf("incorrect transcript for %s", allowed)
			}
		}
	}
	check(a, "alice-only")
	check(b, "bob-only")
	check("", "guest-only")
	page, err := modules.Support.List(ctx, support.ListInput{Search: "alice-only"})
	if err != nil || len(page.Items) != 1 {
		t.Fatal("missing account thread", err)
	}
	thread, err := modules.Support.Read(ctx, page.Items[0].ID, 0)
	if err != nil || len(thread.Messages) != 1 || thread.Messages[0].CustomerID != fmt.Sprint(alice) || thread.Messages[0].OrderID != "91" {
		t.Fatal("missing verified context", err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	reply, err := modules.Support.Act(ctx, thread.Conversation.ID, support.Actor{Kind: "staff", ID: uuid.New()}, support.Command{Action: "reply", ExpectedVersion: thread.Conversation.Version, IdempotencyKey: "staff-photo", Name: "answer.png", Data: picture.Bytes()})
	if err != nil || len(reply.Messages) != 1 || reply.Messages[0].File == nil {
		t.Fatal("staff photo", err)
	}
	file := "/files/" + reply.Messages[0].File.ID.String()
	if got := request("GET", a, file, "", 200); got != picture.String() {
		t.Fatal("wrong attachment")
	}
	request("GET", b, file, "", 404)
	request("GET", "", file, "", 404)
	// Honor every Set-Cookie as a browser would, including expiry. Deleting
	// one thread must leave the other two reachable for reading and erasure.
	call("DELETE", b, "", 204)
	check(b, "")
	check(a, "alice-only")
	check("", "guest-only")
	call("DELETE", "", "", 204)
	check("", "")
	check(a, "alice-only")
	request("GET", a, file, "", 200)
	call("POST", "", guestMessage, 200)
	if err := native.Logout(ctx, store.ID, a); err != nil {
		t.Fatal(err)
	}
	check(a, "guest-only")
	request("GET", a, file, "", 404)
	call("POST", a, message, 401)
	call("POST", a, `{"text":"lost session","idempotency_key":"lost"}`, 401)
	call("DELETE", a, "", 401)
	check(b, "")
	check("", "guest-only")
}

// The single-origin server wraps storefront responses to apply its script
// policy. It exposes Unwrap without implementing http.Flusher directly.
type policyResponse struct{ http.ResponseWriter }

func (w policyResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestStorefrontSupportAvailability(t *testing.T) {
	supportEnvironment(t)
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), "INSERT INTO domains(host,kind,is_primary) VALUES ('shop.test','custom',true)"); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", AdminOrigin: "https://console.test", Secure: true, AssetsDir: t.TempDir()}, DB: db, SealingKey: key, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	modules := NewModules(sc)
	router := NewRouter(sc, modules)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "shop.test"
		router.ServeHTTP(policyResponse{w}, r)
	}))
	t.Cleanup(server.Close)
	client := &http.Client{Timeout: 8 * time.Second}
	subscribe := func() *bufio.Reader {
		t.Helper()
		resp, err := client.Get(server.URL + "/api/storefront/v1/support/availability")
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Set-Cookie") != "" || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
			resp.Body.Close()
			t.Fatal(resp.StatusCode, resp.Header)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return bufio.NewReader(resp.Body)
	}
	read := func(r *bufio.Reader, want bool) {
		t.Helper()
		frame := fmt.Sprintf("event: availability\ndata: {\"enabled\":%t}\n\n", want)
		got := make([]byte, len(frame))
		if _, err := io.ReadFull(r, got); err != nil || string(got) != frame {
			t.Fatalf("got %q, %v, want %q", got, err, frame)
		}
	}
	owner := uuid.New()
	a, b := subscribe(), subscribe()
	read(a, false)
	read(b, false)
	for i, on := range []bool{true, false, true} {
		if _, err := modules.Support.UpdateSettings(t.Context(), owner, support.SettingsCommand{Enabled: on, ExpectedVersion: int64(i), IdempotencyKey: fmt.Sprint("toggle-", i)}); err != nil {
			t.Fatal(err)
		}
		read(a, on)
		read(b, on)
		read(subscribe(), on)
	}
}
