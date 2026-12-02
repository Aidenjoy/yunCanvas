package handler

import "infinite-canvas/backend/internal/yundashi"

const DesktopContractVersion = 1

type DesktopCapabilities struct {
	LocalAssets   bool `json:"localAssets"`
	ProviderCalls bool `json:"providerCalls"`
}

type DesktopBrand struct {
	ProductName       string `json:"productName"`
	UtokenOnly        bool   `json:"utokenOnly"`
	HideUpstreamLinks bool   `json:"hideUpstreamLinks"`
	ManagedOrigin     string `json:"managedOrigin,omitempty"`
}

type DesktopContract struct {
	Version      int                 `json:"contractVersion"`
	Profile      string              `json:"profile"`
	Capabilities DesktopCapabilities `json:"capabilities"`
	Brand        *DesktopBrand       `json:"brand,omitempty"`
}

func LocalDesktopContract() DesktopContract {
	contract := DesktopContract{
		Version: DesktopContractVersion,
		Profile: "local",
		Capabilities: DesktopCapabilities{
			LocalAssets:   true,
			ProviderCalls: true,
		},
	}
	if cfg, ok := yundashi.Contract(); ok {
		contract.Brand = &DesktopBrand{
			ProductName:       cfg.ProductName,
			UtokenOnly:        cfg.UtokenOnly,
			HideUpstreamLinks: cfg.HideUpstreamLinks,
			ManagedOrigin:     yundashi.ManagedOrigin(),
		}
	}
	return contract
}
