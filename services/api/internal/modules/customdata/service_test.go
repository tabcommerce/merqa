package customdata

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestAuditExcludesMerchantContent(t *testing.T) {
	w := auditMetadata("entries/update", json.RawMessage(`{"id":"3","expected_revision":"2","expected_schema_revision":"5","name":"secret-name","operations":[{"op":"set","key":"email","value":"private@example.com"}]}`))
	if w.Action != "custom_data.entries_update" || !regexp.MustCompile(`^[a-z_]+\.[a-z_]+$`).MatchString(w.Action) {
		t.Fatalf("invalid audit action %q", w.Action)
	}
	b, _ := json.Marshal(w)
	if strings.Contains(string(b), "secret-name") || strings.Contains(string(b), "private@example.com") || w.ResourceID != "3" || !strings.Contains(string(b), "email:set") {
		t.Fatalf("unsafe audit %s", b)
	}
}
