package yundashi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUploadData401InvalidTokenInvalidatesSessionAndStopsRetry(t *testing.T) {
	var sessionHits atomic.Int32
	var uploadHits atomic.Int32

	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/desktop-auth/session" {
			sessionHits.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
			return
		}
		uploadHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"should-not-reach","content_url":"https://example.com/a.png"}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-expired",
		UserID:       10,
		Username:     "utoken_356",
		APIKey:       "sk-test",
		BridgeAPIKey: "sk-yundashi-10",
	})
	b.dataDir = t.TempDir()
	b.keys = newKeyPool(b)
	b.catalog = newCatalogCache(b)

	// Seed an upload ticket directly.
	b.mu.Lock()
	b.uploads["tk-401"] = &uploadTicket{
		ID:    "tk-401",
		Token: "tok-401",
		Kind:  "image",
		Mime:  "image/png",
	}
	b.mu.Unlock()

	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/media/uploads/{id}/data", b.handleUploadData)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/v1/media/uploads/tk-401/data?token=tok-401", bytes.NewBufferString("png-data"))
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT /v1/media/uploads/tk-401/data status = %d, want 401 (not 502), body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "upstream_unauthorized") || !strings.Contains(rec.Body.String(), "登录状态已失效") {
		t.Fatalf("unexpected 401 error body: %s", rec.Body.String())
	}
	if got := sessionHits.Load(); got != 1 {
		t.Fatalf("POST /api/desktop-auth/session hits = %d, want 1 (must trip circuit breaker on first 401)", got)
	}
	if got := uploadHits.Load(); got != 0 {
		t.Fatalf("upstream /pg/files/upload hits = %d, want 0", got)
	}
	if b.isAuthenticated() {
		t.Fatal("expected bridge session to be invalidated immediately after 401 invalid_token")
	}

	// Second PUT after circuit break must NOT hit /api/desktop-auth/session again and still returns 401.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPut, "/v1/media/uploads/tk-401/data?token=tok-401", bytes.NewBufferString("png-data"))
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("second PUT status = %d, want 401, body=%s", rec2.Code, rec2.Body.String())
	}
	if got := sessionHits.Load(); got != 1 {
		t.Fatalf("POST /api/desktop-auth/session hits after second PUT = %d, want 1", got)
	}
}

func TestLegacyCanvasDomainMigrationOnLoad(t *testing.T) {
	dir := t.TempDir()

	// 1. Contract with legacy canvas.yundashi.com migrates canvasBaseUrl -> plavo.yundashi.com and updateFeedUrl -> token.yundashi.com
	contractPath := filepath.Join(dir, RuntimeFileName)
	legacyContract := `{
		"version": 1,
		"env": "prod",
		"productName": "PLAVO",
		"canvasBaseUrl": "https://canvas.yundashi.com",
		"utokenBaseUrl": "https://canvas.yundashi.com",
		"updateFeedUrl": "https://canvas.yundashi.com/api/v2/releases/latest",
		"update": {
			"feedUrl": "https://canvas.yundashi.com/api/v2/releases/latest"
		}
	}`
	if err := os.WriteFile(contractPath, []byte(legacyContract), 0o600); err != nil {
		t.Fatalf("write contract: %v", err)
	}
	c, ok := loadContract([]string{contractPath})
	if !ok {
		t.Fatal("expected loadContract to succeed")
	}
	if c.CanvasBaseURL != "https://plavo.yundashi.com" || c.EffectiveBaseURL() != "https://plavo.yundashi.com" {
		t.Fatalf("CanvasBaseURL = %q, want https://plavo.yundashi.com", c.CanvasBaseURL)
	}
	if c.UpdateFeedURL == nil || *c.UpdateFeedURL != "https://token.yundashi.com/api/v2/releases/latest" {
		t.Fatalf("UpdateFeedURL = %v, want https://token.yundashi.com/api/v2/releases/latest", c.UpdateFeedURL)
	}
	if c.Update == nil || c.Update.FeedURL != "https://token.yundashi.com/api/v2/releases/latest" {
		t.Fatalf("Update.FeedURL = %v, want https://token.yundashi.com/api/v2/releases/latest", c.Update)
	}

	// 2. Persisted yundashi-session.json & beeftv-connection.json with canvas.yundashi.com auto-migrate on loadSession
	sessPath := filepath.Join(dir, sessionFileName)
	connPath := filepath.Join(dir, "beeftv-connection.json")
	sessJSON, _ := json.Marshal(map[string]any{
		"desktop_token":  "dt-mig",
		"bridge_api_key": "sk-yundashi-mig",
		"api_key":        "sk-mig",
		"user_id":        10,
		"username":       "u10",
		"base_url":       "https://canvas.yundashi.com",
	})
	if err := os.WriteFile(sessPath, sessJSON, 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
	if err := os.WriteFile(connPath, []byte(`{"baseUrl":"https://canvas.yundashi.com/v1"}`), 0o600); err != nil {
		t.Fatalf("write connection: %v", err)
	}

	b := &Bridge{dataDir: dir, contract: RuntimeContract{CanvasBaseURL: "https://plavo.yundashi.com"}}
	if err := b.loadSession(); err != nil {
		t.Fatalf("loadSession failed: %v", err)
	}

	migratedSess, _ := os.ReadFile(sessPath)
	migratedConn, _ := os.ReadFile(connPath)
	if strings.Contains(string(migratedSess), "canvas.yundashi.com") || !strings.Contains(string(migratedSess), "https://plavo.yundashi.com") {
		t.Fatalf("expected yundashi-session.json migrated to plavo.yundashi.com, got: %s", string(migratedSess))
	}
	if strings.Contains(string(migratedConn), "canvas.yundashi.com") || !strings.Contains(string(migratedConn), "https://plavo.yundashi.com/v1") {
		t.Fatalf("expected beeftv-connection.json migrated to plavo.yundashi.com, got: %s", string(migratedConn))
	}
}

func TestCatalog401ThenReloginRecoversModels(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/modelsinfo/canvas":
			if r.Header.Get("Authorization") == "Bearer sk-old-expired" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"invalid_token"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedance-2.5","object":"model","type":"video"},{"id":"doubao-seedream-5-5","object":"model","type":"image"}]}`))
		case "/api/desktop-auth/session":
			if r.Header.Get("Authorization") == "Bearer dt-old-expired" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
				return
			}
			w.Header().Set("Set-Cookie", "session=fresh-cookie; Path=/")
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":17}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-old-expired",
		UserID:       10,
		Username:     "u10",
		APIKey:       "sk-old-expired",
		BridgeAPIKey: "sk-yundashi-old",
	})
	b.catalog = newCatalogCache(b)

	// 1. Old account hits 401 -> session invalidated & catalog returns auth expired
	if _, _, err := b.catalog.get(context.Background()); !errors.Is(err, errUpstreamAuthExpired) {
		t.Fatalf("expected errUpstreamAuthExpired on old account, got %v", err)
	}
	if b.isAuthenticated() {
		t.Fatal("expected old session to be invalidated")
	}

	// 2. Relogin with new account & clear catalog cache -> immediately fetches > 0 models
	b.mu.Lock()
	b.session = &persistedSession{
		DesktopToken: "dt-new-valid",
		UserID:       17,
		Username:     "qql",
		APIKey:       "sk-new-valid",
		BridgeAPIKey: "sk-yundashi-new",
	}
	b.resetCookieJarLocked()
	b.mu.Unlock()
	b.clearCatalogCache()

	raw, etag, err := b.catalog.get(context.Background())
	if err != nil {
		t.Fatalf("catalog.get after relogin failed: %v", err)
	}
	if etag == "" || !strings.Contains(string(raw), "doubao-seedance-2.5") || !strings.Contains(string(raw), "doubao-seedream-5-5") {
		t.Fatalf("expected recovered catalog models, got etag=%q body=%s", etag, string(raw))
	}
}

func TestRefreshSessionCookieConcurrentCoalesceAnd429Cooldown(t *testing.T) {
	var hits atomic.Int32
	var mode atomic.Int32 // 0 = 200 OK (slow), 1 = 429 Too Many Requests

	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop-auth/session" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if mode.Load() == 0 {
			time.Sleep(40 * time.Millisecond)
			w.Header().Set("Set-Cookie", "session=coalesced; Path=/")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		w.Header().Set("Retry-After", "25")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-concurrent",
		UserID:       17,
		Username:     "qql",
		APIKey:       "sk-qql",
		BridgeAPIKey: "sk-yundashi-17",
	})

	// 1. 10 concurrent callers -> singleflight coalesces to 1 upstream POST /api/desktop-auth/session
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = b.refreshSessionCookie(context.Background())
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("concurrent refreshSessionCookie hits = %d, want 1", got)
	}

	// 2. Subsequent call within 10s with valid cookie reuses cookie (0 extra hits)
	if err := b.refreshSessionCookie(context.Background()); err != nil {
		t.Fatalf("expected valid cookie reuse, got err=%v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("hits after valid cookie reuse = %d, want 1", got)
	}

	// 3. Forced refresh hitting 429 -> does NOT invalidate session, enters cooldown so follow-ups do not hammer upstream
	mode.Store(1)
	err := b.refreshSessionCookieWithForce(context.Background(), true)
	if !errors.Is(err, errSessionRateLimited) {
		t.Fatalf("expected errSessionRateLimited on 429, got %v", err)
	}
	if !b.isAuthenticated() {
		t.Fatal("429 rate limit must NOT invalidate authenticated session")
	}
	hitsAfter429 := hits.Load()
	for i := 0; i < 5; i++ {
		if cooldownErr := b.refreshSessionCookieWithForce(context.Background(), true); !errors.Is(cooldownErr, errSessionRateLimited) {
			t.Fatalf("expected cooldown errSessionRateLimited, got %v", cooldownErr)
		}
	}
	if got := hits.Load(); got != hitsAfter429 {
		t.Fatalf("expected 0 upstream hits during 429 cooldown, got delta=%d", got-hitsAfter429)
	}
}
