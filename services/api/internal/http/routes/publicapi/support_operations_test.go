package publicapi_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/support"
)

func TestSupportRecordTransport(t *testing.T) {
	h := newPublicHarness(t, nil)
	reader := h.token("support.read")
	writer := h.token("support.read", "support.reply")
	thread, err := h.support.Send(t.Context(), uuid.NewString(), support.Command{Text: "Hello", IdempotencyKey: "msg", Origin: &support.Origin{Market: "FR"}})
	if err != nil {
		t.Fatal(err)
	}
	id := thread.Conversation.ID.String()
	path := "/support/conversations/" + id + "/record"
	body := `{"expected_version":1,"expected_revision":0,"source_seq":1,"summary":"staff-only","reason":"exchanges","tags":["size"],"idempotency_key":"add"}`
	if w := h.call("PUT", path, body, reader); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := h.call("PUT", path, body, writer); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := h.call("GET", path, "", reader); w.Code != 200 || !strings.Contains(w.Body.String(), "staff-only") {
		t.Fatal(w.Code, w.Body.String())
	}
	h.tool(writer, "update_support_record", fmt.Sprintf(`{"conversation_id":%q,`, id)+body[1:], true)
	r := h.tool(reader, "get_support_record", fmt.Sprintf(`{"conversation_id":%q}`, id), true)
	if !strings.Contains(r, "staff-only") || !strings.Contains(r, "unverified_origin") || strings.Contains(r, "client_key") {
		t.Fatal(r)
	}
	if got := h.tool(reader, "filter_support_conversations", `{"tag":"size","market":"FR"}`, true); !strings.Contains(got, id) || strings.Contains(got, "staff-only") {
		t.Fatal(got)
	}
	if got := h.tool(reader, "support_report", `{"days":3}`, true); !strings.Contains(got, "unresolved_rate") {
		t.Fatal(got)
	}
}
