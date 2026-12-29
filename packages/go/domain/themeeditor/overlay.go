package themeeditor

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/settings"
)

// Overlay limits: the documents of one template plus its groups and
// settings fit comfortably.
const (
	MaxOverlayFiles     = 20
	MaxOverlayFileBytes = 512 << 10
	MaxOverlayBytes     = 2 << 20
)

var ErrStaleSequence = errors.New("a newer preview update was already applied")

// OverlayError lists why an overlay update was refused.
type OverlayError struct {
	Issues []themeproto.Issue
}

func (e *OverlayError) Error() string {
	return fmt.Sprintf("the preview update has %d problem(s)", len(e.Issues))
}

// ValidateOverlay checks unsaved documents before a preview renders them:
// only the editor's documents (IsDocument), within the limits, and each must
// parse. It returns an *OverlayError listing every problem.
func ValidateOverlay(files map[string]string) error {
	var issues []themeproto.Issue
	if len(files) > MaxOverlayFiles {
		issues = append(issues, themeproto.Issue{Message: fmt.Sprintf("at most %d files per preview update", MaxOverlayFiles)})
	}
	total := 0
	for _, p := range sortedKeys(files) {
		content := files[p]
		total += len(content)
		if !IsDocument(p) || themeproto.ValidatePath(p) != nil {
			issues = append(issues, themeproto.Issue{Path: p, Message: "only templates, section groups, settings data, the checkout and account layouts and market overrides can be previewed unsaved"})
			continue
		}
		if len(content) > MaxOverlayFileBytes {
			issues = append(issues, themeproto.Issue{Path: p, Message: fmt.Sprintf("file exceeds %d bytes", MaxOverlayFileBytes)})
			continue
		}
		switch {
		case p == settings.MarketsPath:
			if _, err := settings.ParseMarkets([]byte(content)); err != nil {
				issues = append(issues, themeproto.Issue{Path: p, Message: err.Error()})
			}
			continue
		case settings.IsMarketFile(p):
			// Context files are partial documents; the preview merges them
			// (settings.MarketReader) and saves validate the merged result.
			var v map[string]json.RawMessage
			if json.Unmarshal(themeproto.StripJSONComments([]byte(content)), &v) != nil {
				issues = append(issues, themeproto.Issue{Path: p, Message: "a market context file must be a JSON object"})
			}
			continue
		}
		switch p {
		case settings.CheckoutLayoutPath:
			if _, err := settings.ParseCheckoutLayout([]byte(content)); err != nil {
				issues = append(issues, themeproto.Issue{Path: p, Message: err.Error()})
			}
		case settings.AccountsLayoutPath:
			if _, err := settings.ParseAccountsLayout([]byte(content)); err != nil {
				issues = append(issues, themeproto.Issue{Path: p, Message: err.Error()})
			}
		case SettingsDataPath:
			if _, err := settings.ParseCheckoutPresentation([]byte(content)); err != nil {
				issues = append(issues, themeproto.Issue{Path: p, Message: err.Error()})
			}
		default:
			if _, err := settings.ParseTemplate([]byte(content)); err != nil {
				issues = append(issues, themeproto.Issue{Path: p, Message: err.Error()})
			}
		}
	}
	if total > MaxOverlayBytes {
		issues = append(issues, themeproto.Issue{Message: fmt.Sprintf("a preview update holds at most %d bytes", MaxOverlayBytes)})
	}
	if len(issues) > 0 {
		return &OverlayError{Issues: issues}
	}
	return nil
}

// Overlay holds one editor session's unsaved documents in memory (the local
// editor; the API keeps its overlays in the database). The zero value is an
// empty overlay at sequence 0. It is safe for concurrent use.
type Overlay struct {
	mu       sync.Mutex
	sequence int64
	files    map[string]string
}

// Update replaces the documents when sequence is newer than the applied one
// and the files validate. A stale sequence returns the applied sequence and
// ErrStaleSequence.
func (o *Overlay) Update(sequence int64, files map[string]string) (int64, error) {
	if err := ValidateOverlay(files); err != nil {
		return 0, err
	}
	copied := make(map[string]string, len(files))
	for p, c := range files {
		copied[p] = c
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if sequence <= o.sequence {
		return o.sequence, ErrStaleSequence
	}
	o.sequence, o.files = sequence, copied
	return sequence, nil
}

// Snapshot returns the applied sequence and a copy of the documents.
func (o *Overlay) Snapshot() (int64, map[string]string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make(map[string]string, len(o.files))
	for p, c := range o.files {
		out[p] = c
	}
	return o.sequence, out
}

// Reset drops the documents (after a save) and keeps the sequence, so
// updates already in flight still compare against it.
func (o *Overlay) Reset() {
	o.mu.Lock()
	o.files = nil
	o.mu.Unlock()
}
