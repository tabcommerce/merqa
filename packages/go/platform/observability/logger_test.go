package observability

import (
	"bytes"
	"strings"
	"testing"
)

func TestUnknownLevelFallsBackToInfoWithWarning(t *testing.T) {
	var out bytes.Buffer
	logger := NewLogger("test", "loud", &out)
	logger.Debug("hidden")
	logger.Info("shown")

	got := out.String()
	if !strings.Contains(got, "unknown log level") {
		t.Errorf("missing fallback warning: %s", got)
	}
	if strings.Contains(got, "hidden") {
		t.Errorf("debug line should be filtered at info level: %s", got)
	}
	if !strings.Contains(got, "shown") {
		t.Errorf("info line missing: %s", got)
	}
}
