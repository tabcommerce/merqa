package catalog

import (
	"regexp"
	"testing"
)

// D5 (S6 acceptance): the withdrawal acknowledgement and order emails said "du" while the storefront says "Sie".
// German order emails address shoppers as "Sie" throughout.
var germanDu = regexp.MustCompile(`\b(du|dich|dir|dein|deine|deinen|deinem|deiner|deines|Du|Dein|Deine|Deinen|Deinem|Deiner)\b|\b(Bewahre|Überweise|überweise|Antworte|antworte|Bezahle|bezahle|Gib|Wähle|Prüfe|Melde|Klicke)\b`)

func TestGermanEmailsSaySie(t *testing.T) {
	for _, p := range German {
		if germanDu.MatchString(p.Text) {
			t.Errorf("%s uses du: %q", p.ID, p.Text)
		}
	}
}
