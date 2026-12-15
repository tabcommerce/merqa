package themeproto

import "testing"

func TestValidateAssetBeforeSnapshot(t *testing.T) {
	for _, tc := range []struct {
		path string
		body []byte
		want int
	}{
		{"assets/theme.css", []byte(`url(https://example.test/x) url('#mask') url(data:image/png;base64,abc)`), 0},
		{"assets/theme.css", []byte(`url(./bg.png) url("icons.svg")`), 2},
		{"assets/theme.js", []byte(`url(./bg.png)`), 0},
		{"layout/theme.liquid", nil, 1},
		{"assets/../bad.css", nil, 1},
		{"assets/large.png", make([]byte, MaxAssetBytes+1), 1},
	} {
		issues := ValidateAsset(tc.path, tc.body)
		if len(issues) != tc.want {
			t.Errorf("%s: got %v, want %d issues", tc.path, issues, tc.want)
		}
		for _, issue := range issues {
			if issue.Path != tc.path || issue.Message == "" {
				t.Errorf("incomplete issue: %+v", issue)
			}
		}
	}
}
