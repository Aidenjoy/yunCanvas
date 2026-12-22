package yundashi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayLogDisabledZeroOverhead(t *testing.T) {
	t.Setenv("YUNDASHI_GATEWAY_LOG", "0")
	dir := t.TempDir()
	b := &Bridge{
		dataDir:  dir,
		contract: RuntimeContract{GatewayDebugLog: true}, // env=0 overrides profile=true
	}
	if tr := b.upstreamTransport(); tr != http.DefaultTransport {
		t.Fatalf("expected unwrapped http.DefaultTransport when disabled, got %T", tr)
	}
	logPath := filepath.Join(dir, "logs", "gateway-upstream.jsonl")
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("expected no log file when disabled, err=%v", err)
	}
}

func TestGatewayLogLosslessRedactionAndRotation(t *testing.T) {
	t.Setenv("YUNDASHI_GATEWAY_LOG", "1")
	dir := t.TempDir()
	logger := newGatewayLogger(dir)
	logger.maxBytes = 300 // small threshold to trigger rotation

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "req-test-123")
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"api_key":"sk-supersecret123456"}`))
		case "/err":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid token","token":"tok-secret-999"}`))
		case "/bin":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write([]byte("PK\x03\x04binary-zip-content"))
		}
	}))
	defer upstream.Close()

	client := &http.Client{
		Transport: &gatewayLogRoundTripper{
			base:   http.DefaultTransport,
			logger: logger,
		},
	}

	// 1. 200 JSON (lossless + redacted)
	req1, _ := http.NewRequest(http.MethodGet, upstream.URL+"/ok?token=query-secret&a=1", nil)
	req1.Header.Set("Authorization", "Bearer my-plaintext-bearer-token")
	resp1, err := client.Do(req1)
	if err != nil {
		t.Fatalf("ok request failed: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if string(body1) != `{"ok":true,"api_key":"sk-supersecret123456"}` {
		t.Fatalf("lossless 200 body broken: %q", string(body1))
	}

	// 2. 401 JSON (lossless + redacted)
	req2, _ := http.NewRequest(http.MethodGet, upstream.URL+"/err", nil)
	req2.Header.Set("Cookie", "session=cookie-secret-abc")
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatalf("err request failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized || string(body2) != `{"error":"invalid token","token":"tok-secret-999"}` {
		t.Fatalf("lossless 401 body broken: status=%d body=%q", resp2.StatusCode, string(body2))
	}

	// 3. Binary ZIP (skipped in log, lossless downstream)
	req3, _ := http.NewRequest(http.MethodGet, upstream.URL+"/bin", nil)
	resp3, err := client.Do(req3)
	if err != nil {
		t.Fatalf("bin request failed: %v", err)
	}
	body3, _ := io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if string(body3) != "PK\x03\x04binary-zip-content" {
		t.Fatalf("lossless zip body broken: %q", string(body3))
	}

	// Check rotation occurred
	if _, err := os.Stat(logger.prevPath); err != nil {
		t.Fatalf("expected rotated prev log file at %s, err=%v", logger.prevPath, err)
	}
	curRaw, err := os.ReadFile(logger.path)
	if err != nil {
		t.Fatalf("read cur log: %v", err)
	}
	prevRaw, err := os.ReadFile(logger.prevPath)
	if err != nil {
		t.Fatalf("read prev log: %v", err)
	}
	all := string(prevRaw) + string(curRaw)
	for _, secret := range []string{"my-plaintext-bearer-token", "cookie-secret-abc", "sk-supersecret123456", "tok-secret-999", "query-secret"} {
		if strings.Contains(all, secret) {
			t.Fatalf("plaintext secret %q leaked into gateway log:\n%s", secret, all)
		}
	}
	// Verify valid JSONL lines
	for _, line := range strings.Split(strings.TrimSpace(all), "\n") {
		if line == "" {
			continue
		}
		var entry gatewayLogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid jsonl line: %q err=%v", line, err)
		}
	}
}
