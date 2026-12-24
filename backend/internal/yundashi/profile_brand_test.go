package yundashi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrandProfilesMatchPLAVOContractAndPreserveUpgradeIDs(t *testing.T) {
	for _, name := range []string{"dev.json", "prod.json"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "..", "yuncanvas-shell", "profiles", name))
			if err != nil {
				t.Fatalf("read %s: %v", name, err)
			}
			var profile struct {
				ProductName     string `json:"productName"`
				ShortName       string `json:"shortName"`
				InstallerPrefix string `json:"installerPrefix"`
				BrandSlug       string `json:"brandSlug"`
				AppID           string `json:"appId"`
				ProtocolScheme  string `json:"protocolScheme"`
				ArtifactPrefix  string `json:"artifactPrefix"`
				DataDirName     string `json:"dataDirName"`
				RuntimeDirName  string `json:"runtimeDirName"`
				MCP             struct {
					ServerName  string `json:"serverName"`
					CliName     string `json:"cliName"`
					SkillPrefix string `json:"skillPrefix"`
					EnvPrefix   string `json:"envPrefix"`
					DisplayName string `json:"displayName"`
				} `json:"mcp"`
			}
			if err := json.Unmarshal(raw, &profile); err != nil {
				t.Fatalf("unmarshal %s: %v", name, err)
			}
			if profile.ProductName != "PLAVO" {
				t.Errorf("%s productName = %q, want PLAVO", name, profile.ProductName)
			}
			if profile.ShortName != "PLAVO" {
				t.Errorf("%s shortName = %q, want PLAVO", name, profile.ShortName)
			}
			if profile.InstallerPrefix != "PLAVO" {
				t.Errorf("%s installerPrefix = %q, want PLAVO", name, profile.InstallerPrefix)
			}
			if profile.BrandSlug != "plavo" {
				t.Errorf("%s brandSlug = %q, want plavo", name, profile.BrandSlug)
			}
			if profile.MCP.DisplayName != "PLAVO" {
				t.Errorf("%s mcp.displayName = %q, want PLAVO", name, profile.MCP.DisplayName)
			}
			// Smooth upgrade & internal compatibility invariants
			if profile.DataDirName != "YundashiCanvas" {
				t.Errorf("%s dataDirName = %q, want YundashiCanvas", name, profile.DataDirName)
			}
			if profile.RuntimeDirName != ".yundashi-canvas" {
				t.Errorf("%s runtimeDirName = %q, want .yundashi-canvas", name, profile.RuntimeDirName)
			}
			if profile.AppID != "com.yundashi.canvas" {
				t.Errorf("%s appId = %q, want com.yundashi.canvas", name, profile.AppID)
			}
			if profile.ProtocolScheme != "yundashi-canvas" {
				t.Errorf("%s protocolScheme = %q, want yundashi-canvas", name, profile.ProtocolScheme)
			}
			if profile.ArtifactPrefix != "YundashiCanvas" {
				t.Errorf("%s artifactPrefix = %q, want YundashiCanvas", name, profile.ArtifactPrefix)
			}
			if profile.MCP.ServerName != "yuncanvas" || profile.MCP.CliName != "yuncanvas" || profile.MCP.SkillPrefix != "yuncanvas" || profile.MCP.EnvPrefix != "YUNCANVAS" {
				t.Errorf("%s mcp identifiers changed unexpectedly: %+v", name, profile.MCP)
			}
		})
	}
}

func TestAppSlugPrefersBrandSlug(t *testing.T) {
	ResetForTest()
	t.Cleanup(ResetForTest)

	tmp := t.TempDir()
	cfg := filepath.Join(tmp, RuntimeFileName)
	body := `{"version":1,"env":"dev","productName":"PLAVO","shortName":"PLAVO","brandSlug":"plavo","artifactPrefix":"YundashiCanvas","dataDirName":"YundashiCanvas","canvasBaseUrl":"https://canvas.yundashi.com"}`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv(RuntimeConfigEnv, cfg)

	if got := AppSlug(); got != "plavo" {
		t.Fatalf("AppSlug() = %q, want plavo", got)
	}
	if got := productLabel(); got != "PLAVO" {
		t.Fatalf("productLabel() = %q, want PLAVO", got)
	}
	if got := loginRequiredMessage(); !strings.Contains(got, "PLAVO") {
		t.Fatalf("loginRequiredMessage() = %q, want to contain PLAVO", got)
	}
}
