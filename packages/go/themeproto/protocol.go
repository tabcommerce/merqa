// Package themeproto defines the data contract shared by theme hosts and renderers.
package themeproto

const (
	WorkerProtocol    = 5
	MaxWireBytes      = 128 << 20
	MaxResultBytes    = 8 << 20
	MaxRenderSections = 16
)

type Description struct {
	AppExtensionsVersion int    `json:"app_extensions_version,omitempty"`
	Release              string `json:"release"`
	Protocol             int    `json:"protocol"`
	ThemeContract        int    `json:"theme_contract"`
	BuildID              string `json:"build_id"`
}
