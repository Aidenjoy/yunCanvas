package beeftv

import (
	"os"
	"path/filepath"
	"testing"

	"infinite-canvas/backend/internal/yundashi"
)

func TestValidateWalletURLWithYundashiContract(t *testing.T) {
	t.Cleanup(func() {
		yundashi.ResetForTest()
	})

	for _, baseURL := range []string{"http://192.168.110.152:3000", "https://canvas.yundashi.com"} {
		yundashi.ResetForTest()
		cfgPath := filepath.Join(t.TempDir(), "yuncanvas-runtime.json")
		if err := os.WriteFile(cfgPath, []byte(`{"version":1,"utokenBaseUrl":"`+baseURL+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(yundashi.RuntimeConfigEnv, cfgPath)

		got := WalletURL("http://127.0.0.1:54321")
		want := baseURL + "/wallet"
		if got != want {
			t.Fatalf("WalletURL() = %q, want %q", got, want)
		}
		parsed, err := ValidateWalletURL("http://127.0.0.1:54321", got)
		if err != nil {
			t.Fatalf("ValidateWalletURL(%q) error = %v", got, err)
		}
		if parsed.String() != want {
			t.Fatalf("ValidateWalletURL() = %q, want %q", parsed.String(), want)
		}
	}
}
