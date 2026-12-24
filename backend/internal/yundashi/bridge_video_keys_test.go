package yundashi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSingleAPIKeyLoginDecodeAndPersist(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"dt-new-1","api_key":"sk-unified-51-char-test-key-0123456789abcdefghijklm","user":{"id":42,"username":"alice","display_name":"Alice","group":"vip"}}`))
		case "/api/desktop-auth/session":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/api/desktop-auth/balance":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":{"wallet_balance":88.0,"wallet_quota":1000000}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, nil)
	b.pending = map[string]*pendingAuth{
		"dev-1": {DeviceCode: "dev-1", State: "st-1", CodeVerifier: "ver-1"},
	}

	rec := httptest.NewRecorder()
	b.handleDesktopCallback(rec, httptest.NewRequest(http.MethodGet, "/auth/callback?code=c1&state=st-1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("handleDesktopCallback status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	const wantKey = "sk-unified-51-char-test-key-0123456789abcdefghijklm"
	if sess == nil || sess.APIKey != wantKey {
		t.Fatalf("expected persisted APIKey=%q, got %+v", wantKey, sess)
	}

	raw, err := os.ReadFile(filepath.Join(b.dataDir, sessionFileName))
	if err != nil {
		t.Fatalf("read persisted session file: %v", err)
	}
	if !strings.Contains(string(raw), `"api_key": "`+wantKey+`"`) {
		t.Fatalf("session file missing api_key: %s", string(raw))
	}
}

func TestSingleAPIKeyResolvesAllRoutes(t *testing.T) {
	b := &Bridge{
		session: &persistedSession{
			DesktopToken: "dt-1",
			APIKey:       "sk-unified-all-routes",
			BridgeAPIKey: "sk-yundashi-1",
			UserID:       1,
		},
	}
	kp := newKeyPool(b)
	ctx := context.Background()

	cases := []struct {
		name   string
		path   string
		model  string
		is4K   bool
		proxy  bool
		method string
	}{
		{"text", "/v1/chat/completions", "gpt-4o", false, false, http.MethodPost},
		{"image", "/v1/images/generations", "doubao-seedream-4.0", false, false, http.MethodPost},
		{"video-any-model", "/v1/video/generations", "any-new-video-model", true, false, http.MethodPost},
		{"proxy-get", "/v1/tasks/yh_123", "", false, true, http.MethodGet},
		{"upload", "/v1/files", "", false, false, http.MethodPost},
	}
	for _, tc := range cases {
		var got string
		var err error
		if tc.proxy {
			got, err = kp.ResolveKeyForProxy(ctx, tc.method, tc.path, tc.model, tc.is4K)
		} else {
			got, err = kp.ResolveKeyForRequest(ctx, tc.path, tc.model, tc.is4K)
		}
		if err != nil || got != "sk-unified-all-routes" {
			t.Fatalf("%s: got (%q, %v), want (sk-unified-all-routes, nil)", tc.name, got, err)
		}
	}
}

func TestCatalogFetchSingleRequestWithAPIKey(t *testing.T) {
	var hits atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/modelsinfo/canvas" {
			hits.Add(1)
			if r.Header.Get("Authorization") != "Bearer sk-single-catalog" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o","object":"model","type":"text"},{"id":"doubao-seedance-2.5","object":"model","type":"video"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-1",
		APIKey:       "sk-single-catalog",
		BridgeAPIKey: "sk-yundashi-1",
		UserID:       1,
	})
	b.catalog = newCatalogCache(b)

	rec := httptest.NewRecorder()
	b.handleModels(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("handleModels status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected exactly 1 /v1/modelsinfo/canvas request, got %d", got)
	}
}

func TestLoadSessionDiscardsLegacyMultiKeyFile(t *testing.T) {
	dir := t.TempDir()
	legacyJSON := `{"desktop_token":"dt-old","language_api_key":"sk-lang-old","image_api_key":"sk-img-old","video_api_key":"sk-vid-old","bridge_api_key":"sk-yundashi-old","user_id":1,"username":"old"}`
	if err := os.WriteFile(filepath.Join(dir, sessionFileName), []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy session: %v", err)
	}

	b := &Bridge{dataDir: dir}
	if err := b.loadSession(); err == nil {
		t.Fatalf("expected legacy multi-key session to be discarded")
	}
	if b.session != nil {
		t.Fatalf("expected b.session to remain nil after discarding legacy session")
	}

	// Verify new api_key session loads cleanly
	newJSON, _ := json.Marshal(&persistedSession{
		DesktopToken: "dt-new",
		APIKey:       "sk-new-unified",
		BridgeAPIKey: "sk-yundashi-new",
		UserID:       2,
		Username:     "newuser",
	})
	if err := os.WriteFile(filepath.Join(dir, sessionFileName), newJSON, 0o600); err != nil {
		t.Fatalf("write new session: %v", err)
	}
	if err := b.loadSession(); err != nil {
		t.Fatalf("expected new api_key session to load, got err=%v", err)
	}
	if b.session == nil || b.session.APIKey != "sk-new-unified" {
		t.Fatalf("unexpected loaded session: %+v", b.session)
	}
}
