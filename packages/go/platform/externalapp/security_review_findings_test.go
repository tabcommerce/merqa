package externalapp

import (
	"strings"
	"testing"
)

// XS-04: the name is shown on the consent page. Directional overrides, zero-width
// and blank names pass because only category Cc is refused.
func TestReviewClientNameRefusesInvisibleText(t *testing.T) {
	for _, name := range []string{"Demo‮moc.live", "⁦Demo", "De​mo", "​", " ", "　", "De mo"} {
		if _, err := ParseManifest(id, []byte(strings.Replace(valid, "Hello", name, 1)), scopes, false); err == nil {
			t.Errorf("accepted client_name %+q", name)
		}
	}
}

func TestReviewNameJoiners(t *testing.T) {
	for _, name := range []string{"\u200dDemo", "Demo\u200c", "D\u200d mo", "A\u200c\u200dB", "\u0301", "\u2029", "\u3164"} {
		if _, err := ParseManifest(id, []byte(strings.Replace(valid, "Hello", name, 1)), scopes, false); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, name := range []string{"می\u200cخواهم", "क्\u200dष"} {
		if _, err := ParseManifest(id, []byte(strings.Replace(valid, "Hello", name, 1)), scopes, false); err != nil {
			t.Errorf("rejected %q", name)
		}
	}
}
