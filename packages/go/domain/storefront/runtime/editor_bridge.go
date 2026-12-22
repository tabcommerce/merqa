package runtime

import (
	_ "embed"
	"encoding/json"
	"html"
)

// The editor bridge ships with morphdom (MIT, vendor/morphdom-LICENSE), which
// it uses to merge fresh HTML into the page without reloading.
//
//go:embed vendor/morphdom-umd.min.js
var morphdomScript []byte

//go:embed editor-bridge.js
var bridgeScript []byte

// EditorBridge is the script an editor preview page loads: morphdom, then the
// bridge (editor-bridge.js). Storefront serves it on preview hosts and the
// CLI on the local editor's previews.
var EditorBridge = append(append(append([]byte{}, morphdomScript...), '\n'), bridgeScript...)

// EditorBridgeConfig configures the bridge on one preview page; the fields
// are documented in editor-bridge.js.
type EditorBridgeConfig struct {
	Resources     string `json:"resources,omitempty"`
	EditorOrigin  string `json:"editorOrigin"`
	Session       string `json:"session"`
	Sequence      int64  `json:"sequence"`
	Template      string `json:"template"`
	PathPrefix    string `json:"pathPrefix,omitempty"`
	SectionURL    string `json:"sectionURL,omitempty"`
	SequenceParam string `json:"sequenceParam,omitempty"`
	// Data is "sample" when the page shows synthetic data (merqa theme dev
	// --data sample): there is no cart to read, so themes show their sample
	// cart instead (editor-bridge.js documents the fields).
	Data string `json:"data,omitempty"`
}

// EditorBridgeHead is the head markup of an editor preview page: the JSON
// configuration element, then a parser-blocking script tag loading the
// bridge from src, so the configuration is in place before theme scripts.
// It contains no inline script.
func EditorBridgeHead(config EditorBridgeConfig, src string) string {
	// json.Marshal escapes <, > and &, so the JSON cannot close the element.
	body, _ := json.Marshal(config)
	return `<script type="application/json" id="merqa-preview-config">` + string(body) + `</script>` +
		`<script src="` + html.EscapeString(src) + `"></script>`
}
