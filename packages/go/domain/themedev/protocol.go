package themedev

import (
	"fmt"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/runtime"
	"tabcommerce.io/platform/renderworker"
)

const ProtocolVersion = 1

type Runtime struct {
	ProtocolMin   int    `json:"protocol_min"`
	ProtocolMax   int    `json:"protocol_max"`
	PageSchema    int    `json:"page_schema"`
	ThemeContract int    `json:"theme_contract"`
	EngineBuild   string `json:"engine_build"`
	RuntimeBuild  string `json:"runtime_build"`
	CustomCode    bool   `json:"custom_code"`
}

func LocalRuntime() Runtime {
	d := renderworker.Runtime()
	return Runtime{ProtocolMin: ProtocolVersion, ProtocolMax: ProtocolVersion, PageSchema: data.DevelopmentSchemaVersion, ThemeContract: d.ThemeContract, EngineBuild: d.BuildID, RuntimeBuild: runtime.BuildID()}
}
func CheckRuntime(remote Runtime) error {
	local := LocalRuntime()
	if remote.ProtocolMin > ProtocolVersion || remote.ProtocolMax < ProtocolVersion || remote.ProtocolMin < 1 || remote.ProtocolMin > remote.ProtocolMax {
		return fmt.Errorf("unsupported development protocol; install a compatible CLI")
	}
	if remote.PageSchema != local.PageSchema || remote.ThemeContract != local.ThemeContract {
		return fmt.Errorf("unsupported theme or page schema; install a compatible CLI")
	}
	if remote.EngineBuild == "" || remote.RuntimeBuild != local.RuntimeBuild {
		return fmt.Errorf("missing renderer or trusted runtime build mismatch; install the CLI matching this server")
	}
	return nil
}
