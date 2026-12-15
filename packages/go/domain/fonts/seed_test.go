package fonts

import "testing"

func TestSeed(t *testing.T) {
	ids := Seed()
	seen := map[string]bool{}
	for _, id := range ids {
		if !fontsourceID.MatchString(id) || !ValidPlatformHandle(PlatformHandle(id)) || seen[id] {
			t.Errorf("seed id %q", id)
		}
		seen[id] = true
	}
	if len(ids) < 40 {
		t.Fatalf("seed has %d families", len(ids))
	}
}
