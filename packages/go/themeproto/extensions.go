package themeproto

// AppExtensions travels with a single public render, never with a reusable
// theme snapshot. A worker resolves paths relative to the named package.
type AppExtensions struct {
	Packages   map[string]AppPackage `json:"packages"`
	Placements []AppPlacement        `json:"placements"`
}

type AppPackage struct {
	Sequence int64             `json:"sequence"`
	Version  string            `json:"version"`
	AssetURL string            `json:"asset_url"`
	Files    map[string]string `json:"files"`
}

type AppPlacement struct {
	ID       string         `json:"id"`
	Package  string         `json:"package"`
	Path     string         `json:"path"`
	Target   string         `json:"target"`
	Section  string         `json:"section,omitempty"`
	Index    int            `json:"index,omitempty"`
	Position string         `json:"position,omitempty"`
	Settings map[string]any `json:"settings,omitempty"`
}
