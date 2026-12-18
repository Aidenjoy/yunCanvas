package modelcatalog

import (
	"os"
	"path/filepath"
	"testing"

	"infinite-canvas/backend/internal/yundashi"
)

func TestTaskInputUsesCustomChannelAllowsBeeftvInUtokenOnly(t *testing.T) {
	t.Cleanup(func() { yundashi.ResetForTest() })
	yundashi.ResetForTest()
	cfgPath := filepath.Join(t.TempDir(), "yuncanvas-runtime.json")
	if err := os.WriteFile(cfgPath, []byte(`{"version":1,"utokenBaseUrl":"https://canvas.yundashi.com","utokenOnly":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(yundashi.RuntimeConfigEnv, cfgPath)

	managed := map[string]any{
		"config": map[string]any{
			"channelId": "beeftv",
			"baseUrl":   "http://127.0.0.1:12345",
			"apiKey":    "bridge-key",
		},
	}
	if TaskInputUsesCustomChannel(managed) {
		t.Fatal("expected beeftv managed channel to be allowed in utokenOnly mode")
	}

	thirdParty := map[string]any{
		"config": map[string]any{
			"baseUrl": "https://api.openai.com",
			"apiKey":  "sk-test",
		},
	}
	if !TaskInputUsesCustomChannel(thirdParty) {
		t.Fatal("expected third-party custom channel to still be flagged as custom")
	}

	resolved, err := ResolveSystemChannelModelSelection(map[string]any{
		"config": map[string]any{
			"channelId":     "",
			"baseUrl":       "http://127.0.0.1:12345",
			"apiKey":        "",
			"credentialRef": "beeftv",
			"model":         "gemini-3-pro-image",
		},
	}, "image", "generate", TaskSelectLookup{})
	if err != nil || resolved == nil {
		t.Fatalf("ResolveSystemChannelModelSelection failed for beeftv in utokenOnly: %v", err)
	}
}
