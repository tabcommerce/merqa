package publicapi_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/support"
)

func TestSupportAgent(t *testing.T) {
	h := newPublicHarness(t, nil)
	basic := h.token("products.read")
	if w := h.call("GET", "/support/pending", "", basic); w.Code != 403 {
		t.Fatalf("missing read scope: %d %s", w.Code, w.Body.String())
	}
	reader := h.token("support.read")
	writer := h.token("support.reply")
	path := "/support/conversations/" + uuid.NewString()
	if w := h.call("GET", path, "", writer); w.Code != 403 {
		t.Fatalf("reply granted read: %d", w.Code)
	}
	if w := h.call("POST", path+"/actions", "{}", reader); w.Code != 403 {
		t.Fatalf("read granted reply: %d", w.Code)
	}
	if w := h.call("GET", path, "", reader); w.Code != 404 {
		t.Fatalf("unknown conversation: %d", w.Code)
	}
	if w := h.call("GET", path+"/files/"+uuid.NewString(), "", writer); w.Code != 403 {
		t.Fatalf("reply granted attachment: %d", w.Code)
	}
	if w := h.call("POST", path+"/actions", `{"action":"release","idempotency_key":"x","expected_version":1}`, writer); w.Code != 422 {
		t.Fatalf("release exposed: %d", w.Code)
	}
}

func TestSupportAgentEvents(t *testing.T) {
	h := newPublicHarness(t, nil)
	basic := h.token("products.read")
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"bot","version":"1"},"capabilities":{}}}`
	list := `{"jsonrpc":"2.0","id":2,"method":"events/list","params":{}}`
	if w := h.rpc(basic, list); w.Code != 403 {
		t.Fatalf("unprivileged event operation: %d", w.Code)
	}
	if strings.Contains(h.rpc(basic, init).Body.String(), `"events"`) {
		t.Fatal("events advertised without support.read")
	}
	key := h.token("support.read")
	if w := h.rpc(key, init); w.Code != 200 || !strings.Contains(w.Body.String(), `"events":{}`) {
		t.Fatalf("events capability: %s", w.Body.String())
	}
	if w := h.rpc(key, list); w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"support.pending"`) {
		t.Fatalf("events discovery: %s", w.Body.String())
	}
	if w := h.rpc(key, list, "MCP-Protocol-Version", "bogus"); w.Code != 400 {
		t.Fatalf("event protocol version: %d", w.Code)
	}
	// Unsubscribe uses the URL rather than an opaque subscription ID and is
	// safe to retry after the subscription has already disappeared.
	const stop = `{"jsonrpc":"2.0","id":4,"method":"events/unsubscribe","params":{"name":"support.pending","arguments":{},"delivery":{"mode":"webhook","url":"https://example.org/opaque"}}}`
	for range 2 {
		w := h.rpc(key, stop)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"result":{}`) || strings.Contains(w.Body.String(), "opaque") {
			t.Fatalf("unsubscribe: %s", w.Body.String())
		}
	}
	for _, args := range []string{`{"queue":"other"}`, `{}`} {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"events/subscribe","params":{"name":"support.pending","arguments":%s,"delivery":{"mode":"webhook","url":"http://127.0.0.1","secret":"sensitive"}}}`, args)
		w := h.rpc(key, body)
		if !strings.Contains(w.Body.String(), `"code":-32602`) || strings.Contains(w.Body.String(), "sensitive") {
			t.Fatalf("invalid callback: %s", w.Body.String())
		}
	}
}

func TestSupportAgentRoundTrip(t *testing.T) {
	h := newPublicHarness(t, nil)
	ctx := t.Context()
	guest := strings.Repeat("g", 32)
	read := h.token("support.read")
	reply := h.token("support.reply")
	send := func(key, text string) uuid.UUID {
		t.Helper()
		thread, err := h.support.Send(ctx, guest, support.Command{Text: text, IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return thread.Conversation.ID
	}
	id := send("first", "private question")
	path := "/support/conversations/" + id.String()
	queue := func(want bool) {
		t.Helper()
		w := h.call("GET", "/support/pending", "", read)
		if w.Code != 200 || strings.Contains(w.Body.String(), id.String()) != want || strings.Contains(w.Body.String(), "private question") {
			t.Fatalf("REST pending %d %s", w.Code, w.Body.String())
		}
		if got := h.tool(read, "list_pending_support", `{"limit":1}`, true); strings.Contains(got, id.String()) != want || strings.Contains(got, "private question") {
			t.Fatalf("MCP pending %s", got)
		}
	}
	queue(true)
	body := `{"action":"reply","text":"from merchant","expected_version":1,"idempotency_key":"reply-1"}`
	call := func(cmd string, want int) {
		t.Helper()
		w := h.call("POST", path+"/actions", cmd, reply)
		if w.Code != want || strings.Contains(w.Body.String(), "private question") || strings.Contains(w.Body.String(), "messages") {
			t.Fatalf("reply %d %s", w.Code, w.Body.String())
		}
	}
	call(body, 200)
	// Replay through MCP with the same credential. Only one message should be visible to the visitor.
	toolArgs := fmt.Sprintf(`{"conversation_id":%q,`, id.String()) + body[1:]
	h.tool(reply, "manage_support_conversation", toolArgs, true)
	call(strings.Replace(body, "from merchant", "changed", 1), 409)
	thread, err := h.support.Visit(ctx, guest, 1)
	if err != nil || len(thread.Messages) != 1 || thread.Messages[0].Text != "from merchant" || thread.Messages[0].Actor != "store" {
		t.Fatal(thread, err)
	}
	queue(false)
	send("second", "follow up")
	if got := h.tool(read, "get_support_conversation", fmt.Sprintf(`{"conversation_id":%q,"after":2}`, id.String()), true); !strings.Contains(got, "follow up") || strings.Contains(got, "private question") {
		t.Fatal(got)
	}
	if w := h.call("GET", path+"?after=2", "", read); w.Code != 200 || !strings.Contains(w.Body.String(), "follow up") || strings.Contains(w.Body.String(), "private question") {
		t.Fatal(w.Body.String())
	}
	h.tool(reply, "manage_support_conversation", fmt.Sprintf(`{"conversation_id":%q,"action":"handoff","expected_version":3,"idempotency_key":"help"}`, id.String()), true)
	send("third", "please respond")
	queue(false)
	call(`{"action":"reply","text":"late","expected_version":5,"idempotency_key":"late"}`, 409)
}

func TestSupportAgentFile(t *testing.T) {
	for _, v := range []string{"SUPPORT_S3_ENDPOINT", "SUPPORT_S3_BUCKET", "SUPPORT_S3_ACCESS_KEY_ID", "SUPPORT_S3_SECRET_ACCESS_KEY", "SUPPORT_S3_REGION", "MERQA_MANAGED_MEDIA"} {
		t.Setenv(v, "")
	}
	h := newPublicHarness(t, nil)
	key := h.token("support.read")
	var sample bytes.Buffer
	if err := png.Encode(&sample, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	thread, err := h.support.Send(t.Context(), strings.Repeat("c", 32), support.Command{IdempotencyKey: "file", Name: "sample.png", Data: sample.Bytes()})
	if err != nil || len(thread.Messages) != 1 || thread.Messages[0].File == nil {
		t.Fatal(thread, err)
	}
	args := func(id uuid.UUID) string {
		return fmt.Sprintf(`{"conversation_id":%q,"file_id":%q}`, id, thread.Messages[0].File.ID)
	}
	if w := h.rpc(key, invoke("get_support_file", args(thread.Conversation.ID))); w.Code != 200 || !strings.Contains(w.Body.String(), `"type":"image"`) || !strings.Contains(w.Body.String(), base64.StdEncoding.EncodeToString(sample.Bytes())) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := h.rpc(h.token("support.reply"), invoke("get_support_file", args(thread.Conversation.ID))); w.Code != 403 {
		t.Fatal(w.Code)
	}
	h.tool(key, "get_support_file", args(uuid.New()), false)
	file := "/files/" + thread.Messages[0].File.ID.String()
	if w := h.call("GET", "/support/conversations/"+thread.Conversation.ID.String()+file, "", key); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), sample.Bytes()) || w.Header().Get("Content-Disposition") != "attachment" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("download %d %q", w.Code, w.Body.String())
	}
	if w := h.call("GET", "/support/conversations/"+uuid.NewString()+file, "", key); w.Code != 404 {
		t.Fatalf("cross-conversation download %d", w.Code)
	}
}

func TestSupportAgentSubscription(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token("support.read")
	const path = "/support/wakeups"
	const body = `{"url":"https://example.org/private-hook","secret":"sensitive"}`
	if w := h.call("POST", path, body, h.token("support.reply")); w.Code != 403 {
		t.Fatalf("subscription without read grant %d", w.Code)
	}
	if w := h.call("POST", path, strings.Replace(body, "https://example.org", "http://127.0.0.1", 1), key); w.Code != 422 || strings.Contains(w.Body.String(), "sensitive") {
		t.Fatalf("unsafe endpoint %d %s", w.Code, w.Body.String())
	}
	w := h.call("POST", path, body, key)
	var out struct{ Data struct{ ID uuid.UUID } }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Data.ID == uuid.Nil || strings.Contains(w.Body.String(), "sensitive") || strings.Contains(w.Body.String(), "private-hook") {
		t.Fatalf("unsafe subscription %d %s", w.Code, w.Body.String())
	}
	for range 2 {
		if w := h.call("DELETE", path+"/"+out.Data.ID.String(), "", key); w.Code != 200 {
			t.Fatalf("unsubscribe %d %s", w.Code, w.Body.String())
		}
	}
}

func TestSupportAgentSearch(t *testing.T) {
	h := newPublicHarness(t, nil)
	ctx := t.Context()
	key := h.token("support.read")
	path := "/support/conversations/search"
	if w := h.call("POST", path, "{}", h.token("support.reply")); w.Code != 403 {
		t.Fatalf("search without read access: %d", w.Code)
	}
	seed := func(text string) uuid.UUID {
		t.Helper()
		thread, err := h.support.Send(ctx, uuid.NewString(), support.Command{Text: text, IdempotencyKey: "first"})
		if err != nil {
			t.Fatal(err)
		}
		return thread.Conversation.ID
	}
	old := seed("Size 42? private detail")
	if _, err := h.support.Act(ctx, old, support.Actor{Kind: "staff", ID: h.user}, support.Command{Action: "resolve", ExpectedVersion: 1, IdempotencyKey: "resolved"}); err != nil {
		t.Fatal(err)
	}
	recent := seed("Size 43?")
	seed("Color?")
	w := h.call("POST", path, `{"q":"size","limit":1}`, key)
	var out struct{ Data support.Page }
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Data.Items) != 1 || out.Data.Items[0].ID != recent || out.Data.NextCursor == "" {
		t.Fatalf("history: %d %s", w.Code, w.Body.String())
	}
	got := h.tool(key, "search_support_conversations", fmt.Sprintf(`{"q":"size","before":%q}`, out.Data.NextCursor), true)
	if !strings.Contains(got, old.String()) || strings.Contains(got, "private detail") || strings.Contains(got, recent.String()) {
		t.Fatal(got)
	}
	if got := h.tool(key, "list_pending_support", "{}", true); strings.Contains(got, old.String()) {
		t.Fatal("resolved conversation in pending queue")
	}
}

func TestSupportAgentApp(t *testing.T) {
	h := newPublicHarness(t, nil)
	const app = "mq_at_1111111111111111111111111111111111111111111"
	_, err := h.db.Exec(t.Context(), `WITH token AS (
 INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'support',sha256($1),'{support.read}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(id,client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT gen_random_uuid(),'https://example.org/app','support','{"merqa":{"webhook_hosts":["allowed.example.org"]}}',sha256('{}'),'{support.read}',id,sha256('family'),sha256('refresh') FROM token`, []byte(app))
	if err != nil {
		t.Fatal(err)
	}
	if w := h.call("GET", "/support/pending", "", app); w.Code != 200 {
		t.Fatalf("app read %d %s", w.Code, w.Body.String())
	}
	if w := h.rpc(app, discover); w.Code != 401 {
		t.Fatal("app crossed into owner MCP")
	}
	if w := h.call("POST", "/support/conversations/"+uuid.NewString()+"/actions", "{}", app); w.Code != 403 {
		t.Fatal("read-only app granted write")
	}
	for host, want := range map[string]int{"denied.example.org": 403, "allowed.example.org": 200} {
		w := h.call("POST", "/support/wakeups", fmt.Sprintf(`{"url":"https://%s/private","secret":"sensitive"}`, host), app)
		if w.Code != want {
			t.Fatalf("app receiver %s: %d %s", host, w.Code, w.Body.String())
		}
	}
}

func onlineSupport(t *testing.T) (*publicHarness, string, string) {
	h := newPublicHarness(t, nil)
	ctx := t.Context()
	online := "mq_on_" + strings.Repeat("b", 43)
	offline := "mq_at_" + strings.Repeat("a", 43)
	_, err := h.db.Exec(ctx, `WITH token AS (
 INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'support',sha256($1),'{support.read,support.reply}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(id,client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT gen_random_uuid(),'https://example.org/app','support','{}',sha256('{}'),'{support.read,support.reply}',id,sha256('family'),sha256('refresh') FROM token RETURNING id,revision),
 login AS (INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(sha256('login'),$2,now()+interval '1 hour') RETURNING token_hash)
 INSERT INTO external_app_online_access(token_hash,assertion_id,login_hash,installation_id,installation_revision,member_role,member_revision,role_revision,expires_at)
 SELECT sha256($3),gen_random_uuid(),login.token_hash,app.id,app.revision,'owner',m.revision,0,now()+interval '1 hour'
 FROM app,login,memberships m WHERE m.user_id=$2`, []byte(offline), h.user, []byte(online))
	if err != nil {
		t.Fatal(err)
	}
	return h, online, offline
}

func TestOnlineSupportBotAvailability(t *testing.T) {
	h, online, offline := onlineSupport(t)
	ctx := t.Context()
	thread, err := h.support.Send(ctx, uuid.NewString(), support.Command{Text: "help", IdempotencyKey: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/support/conversations/" + thread.Conversation.ID.String() + "?after=1"
	check := func(want bool) {
		t.Helper()
		w := h.call("GET", path, "", online)
		var out struct {
			Data struct {
				BotAvailable *bool `json:"bot_available"`
				Conversation support.Conversation
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Data.BotAvailable == nil || *out.Data.BotAvailable != want || out.Data.Conversation.Mode != "bot" || !out.Data.Conversation.NeedsReply {
			t.Fatalf("want availability %t on unanswered thread, got %d %s", want, w.Code, w.Body.String())
		}
	}
	check(false)
	if w := h.call("GET", "/support/pending", "", offline); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	check(true)
	if w := h.call("GET", path, "", offline); w.Code != 200 || strings.Contains(w.Body.String(), "bot_available") {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := h.support.SetDuty(ctx, h.user, support.DutyCommand{Paused: true, IdempotencyKey: "pause"}); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err := h.support.SetDuty(ctx, h.user, support.DutyCommand{ExpectedVersion: 1, IdempotencyKey: "resume"}); err != nil {
		t.Fatal(err)
	}
	check(true)
	if _, err := h.db.Exec(ctx, "UPDATE commerce.support_duty_tokens SET last_sync_at=now()-interval '16 minutes'"); err != nil {
		t.Fatal(err)
	}
	check(false)
	bot, tokenID := h.credential("support.read", "support.reply")
	if w := h.call("GET", "/support/pending", "", bot); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	check(true)
	if _, err := h.db.Exec(ctx, "UPDATE integration_tokens SET revoked_at=now() WHERE id=$1", tokenID); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestOnlineSupportTakeover(t *testing.T) {
	h, online, offline := onlineSupport(t)
	ctx := t.Context()
	thread, err := h.support.Send(ctx, strings.Repeat("g", 32), support.Command{Text: "help", IdempotencyKey: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/support/conversations/" + thread.Conversation.ID.String() + "/actions"
	act := func(key, action string, v, want int) {
		t.Helper()
		text := ""
		if action == "reply" {
			text = "hello"
		}
		body := fmt.Sprintf(`{"action":%q,"text":%q,"expected_version":%d,"idempotency_key":"step-%d-%s"}`, action, text, v, v, action)
		if w := h.call("POST", path, body, key); w.Code != want {
			t.Fatalf("%s: got %d want %d", action, w.Code, want)
		}
	}
	act(offline, "takeover", 1, 422)
	act(online, "takeover", 1, 200)
	act(offline, "reply", 2, 409)
	act(online, "reply", 2, 200)
	act(online, "release", 3, 200)
	var n int
	if err := h.db.QueryRow(ctx, "SELECT count(*) FROM commerce.support_messages WHERE actor_kind='staff' AND actor_id=$1 AND conversation_id=$2", h.user, thread.Conversation.ID).Scan(&n); err != nil || n != 3 {
		t.Fatal("staff attribution", n, err)
	}
	if w := h.call("POST", "/support/wakeups", "{}", online); w.Code != 403 {
		t.Fatal("online wakeup", w.Code)
	}
}

func TestSupportOperations(t *testing.T) {
	for _, v := range []string{"SUPPORT_S3_ENDPOINT", "SUPPORT_S3_BUCKET", "SUPPORT_S3_ACCESS_KEY_ID", "SUPPORT_S3_SECRET_ACCESS_KEY", "SUPPORT_S3_REGION", "MERQA_MANAGED_MEDIA"} {
		t.Setenv(v, "")
	}
	h := newPublicHarness(t, nil)
	key := h.token("support.read", "support.reply")
	guest := strings.Repeat("u", 32)
	first, err := h.support.Send(t.Context(), guest, support.Command{Text: "test_100%!", IdempotencyKey: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	id := first.Conversation.ID.String()
	var photo bytes.Buffer
	if err = png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	p := "/support/conversations/" + id + "/actions"
	in := fmt.Sprintf(`{"action":"reply","expected_version":1,"idempotency_key":"file","filename":"small.png","attachment":%q}`, base64.StdEncoding.EncodeToString(photo.Bytes()))
	if got := h.call("POST", p, in, key); got.Code != 200 {
		t.Fatal(got.Code, got.Body.String())
	}
	h.tool(key, "manage_support_conversation", `{"conversation_id":"`+id+`",`+in[1:], true)
	th, e := h.support.Visit(t.Context(), guest, 1)
	if e != nil || len(th.Messages) != 1 || th.Messages[0].File == nil {
		t.Fatal(e, th)
	}
	f, e := h.support.Download(t.Context(), guest, th.Messages[0].File.ID)
	if e != nil || !bytes.Equal(f.Data, photo.Bytes()) {
		t.Fatal(e)
	}
	for _, term := range []string{"T_100%!", "%!"} {
		if !strings.Contains(h.tool(key, "search_support_conversations", fmt.Sprintf(`{"q":%q}`, term), true), id) {
			t.Fatal(term)
		}
	}
	if strings.Contains(h.tool(key, "search_support_conversations", `{"q":"%%"}`, true), id) {
		t.Fatal("wildcard")
	}
	metrics := h.tool(key, "support_metrics", `{"days":1}`, true)
	if !strings.Contains(metrics, `"bot_replies":1`) || !strings.Contains(metrics, fmt.Sprintf(`"attachment_bytes":%d`, photo.Len())) || !strings.Contains(metrics, `"text_bytes":10`) {
		t.Fatal("metrics")
	}
	if got := h.call("GET", "/support/metrics?days=1", "", h.token("support.reply")); got.Code != 403 {
		t.Fatal("metrics scope", got.Code)
	}
	page := h.call("GET", "/support/activity?limit=1", "", key)
	var delta struct{ Data support.Page }
	if page.Code != 200 || json.Unmarshal(page.Body.Bytes(), &delta) != nil || delta.Data.NextCursor == "" || !strings.Contains(page.Body.String(), id) {
		t.Fatal("delta", page.Body.String())
	}
	args := fmt.Sprintf(`{"since":%q}`, delta.Data.NextCursor)
	if strings.Contains(h.tool(key, "support_activity", args, true), id) {
		t.Fatal("duplicate")
	}
	if _, err = h.support.Send(t.Context(), guest, support.Command{Text: "more", IdempotencyKey: "follow"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.tool(key, "support_activity", args, true), id) {
		t.Fatal("lost activity")
	}
}

func TestSupportEventStream(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token("support.read")
	if _, e := h.support.Send(t.Context(), strings.Repeat("s", 64), support.Command{Text: "confidential", IdempotencyKey: "first"}); e != nil {
		t.Fatal(e)
	}
	w := h.call("GET", "/support/events", "", key)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(w.Body.String(), "event: changed") || strings.Contains(w.Body.String(), "confidential") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = h.call("GET", "/support/events", "", h.token("support.reply")); w.Code != 403 {
		t.Fatal(w.Code)
	}
}
