package developer

import (
	"context"
	"tabcommerce.io/domain/themedev"
	platformhttp "tabcommerce.io/platform/http"
)

type runtimeDTO struct {
	ProtocolMin   int    `json:"protocol_min"`
	ProtocolMax   int    `json:"protocol_max"`
	PageSchema    int    `json:"page_schema"`
	ThemeContract int    `json:"theme_contract"`
	EngineBuild   string `json:"engine_build"`
	RuntimeBuild  string `json:"runtime_build"`
	CustomCode    bool   `json:"custom_code"`
}
type runtimeOutput struct {
	Body platformhttp.Envelope[runtimeDTO]
}

func (h *Handler) runtime(ctx context.Context, in *BearerInput) (*runtimeOutput, error) {
	if _, err := h.bearer(ctx, in); err != nil {
		return nil, err
	}
	runtime := themedev.LocalRuntime()
	runtime.CustomCode = h.themes != nil && h.themes.DevelopmentEnabled()
	return &runtimeOutput{Body: platformhttp.Data(runtimeDTO(runtime))}, nil
}
