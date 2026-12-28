package yundashi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBridgeEndToEnd(t *testing.T) {
	var (
		sessionCalls atomic.Int32
		tokenCreates atomic.Int32
		revoked      atomic.Bool
		require401   atomic.Bool
	)

	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/desktop-auth/authorize":
			q := r.URL.Query()
			if q.Get("client_id") != "yun-token-desktop" || q.Get("code_challenge_method") != "S256" {
				http.Error(w, "bad authorize params", http.StatusBadRequest)
				return
			}
			redir := q.Get("redirect_uri") + "?code=auth-code-123&state=" + url.QueryEscape(q.Get("state"))
			http.Redirect(w, r, redir, http.StatusFound)

		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/token":
			if !strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
				http.Error(w, "expected form-urlencoded", http.StatusBadRequest)
				return
			}
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "auth-code-123" {
				http.Error(w, "invalid grant", http.StatusBadRequest)
				return
			}
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			_ = base64.RawURLEncoding.EncodeToString(sum[:])
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": "dt-access-token-xyz",
				"token_type":   "Bearer",
				"expires_in":   7776000,
				"api_key":      "sk-unified-123",
				"video_model":  "doubao-seedance-1-0-pro",
				"user": map[string]any{
					"id":           42,
					"username":     "alice",
					"display_name": "Alice",
					"group":        "default",
				},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/session":
			sessionCalls.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "sess-cookie-ok", Path: "/"})
			writeJSON(w, http.StatusOK, map[string]any{"success": true})

		case r.Method == http.MethodGet && r.URL.Path == "/api/desktop-auth/balance":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    map[string]any{"wallet_balance": 12.345, "wallet_quota": 6172500},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/v1/modelsinfo/canvas":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": []map[string]any{
					{"id": "doubao-seedance-1-0-pro", "object": "model", "created": 1700000000, "owned_by": "volcengine", "type": "video"},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/pricing":
			writeJSON(w, http.StatusOK, map[string]any{
				"success":     true,
				"group_ratio": map[string]float64{"default": 1.0},
				"data":        []map[string]any{{"model_name": "doubao-seedance-1-0-pro", "model_price": 0.5, "billing_mode": "per_call"}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/token/":
			if require401.Swap(false) {
				http.Error(w, "expired", http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"items": []any{}}})

		case r.Method == http.MethodPost && r.URL.Path == "/api/token/":
			tokenCreates.Add(1)
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": 99}})

		case r.Method == http.MethodPost && r.URL.Path == "/api/token/99/key":
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"key": "sk-video-99"}})

		case r.Method == http.MethodPost && r.URL.Path == "/pg/files/upload":
			if require401.Swap(false) {
				http.Error(w, "expired", http.StatusUnauthorized)
				return
			}
			c, err := r.Cookie("session")
			if err != nil || c.Value != "sess-cookie-ok" || r.Header.Get("New-Api-User") != "42" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": "f1", "content_url": "https://tos.example.com/f1.png"})

		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			if r.Header.Get("Authorization") != "Bearer sk-unified-123" {
				http.Error(w, "wrong sk key: "+r.Header.Get("Authorization"), http.StatusForbidden)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": "task-1"})

		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/revoke":
			revoked.Store(true)
			w.WriteHeader(http.StatusNoContent)

		default:
			http.NotFound(w, r)
		}
	}))
	defer utoken.Close()

	dir := t.TempDir()
	cfg := filepath.Join(dir, RuntimeFileName)
	_ = os.WriteFile(cfg, []byte(`{"version":1,"env":"dev","productName":"云大师画布","shortName":"云大师画布","appId":"com.yundashi.canvas","protocolScheme":"yundashi-canvas","artifactPrefix":"YundashiCanvas","dataDirName":"YundashiCanvas","runtimeDirName":".yundashi-canvas","canvasBaseUrl":"`+utoken.URL+`","insecure":true,"utokenOnly":true,"hideUpstreamLinks":true}`), 0o600)
	t.Setenv(RuntimeConfigEnv, cfg)
	ResetForTest()
	t.Cleanup(ResetForTest)

	b, err := StartBridge(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	// 1. Device code + PKCE flow
	dcResp, err := http.Post(b.Origin()+"/api/oauth/device/code", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var dc struct {
		DeviceCode              string `json:"device_code"`
		VerificationURIComplete string `json:"verification_uri_complete"`
	}
	_ = json.NewDecoder(dcResp.Body).Decode(&dc)
	_ = dcResp.Body.Close()

	// Follow redirects from /desktop-auth -> utoken /authorize -> /desktop-auth/callback
	cbResp, err := http.Get(dc.VerificationURIComplete)
	if err != nil || cbResp.StatusCode != http.StatusOK {
		t.Fatalf("PKCE callback failed: err=%v status=%v", err, cbResp)
	}
	_ = cbResp.Body.Close()

	// 2. Poll device/token
	dtResp, err := http.Post(b.Origin()+"/api/oauth/device/token", "application/json", strings.NewReader(`{"device_code":"`+dc.DeviceCode+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	var dt struct {
		APIKey           string `json:"api_key"`
		Points           int64  `json:"points"`
		QuotaDisplayType string `json:"quota_display_type"`
		Market           string `json:"market"`
	}
	_ = json.NewDecoder(dtResp.Body).Decode(&dt)
	_ = dtResp.Body.Close()
	if !strings.HasPrefix(dt.APIKey, "sk-yundashi-") || dt.Points != 6172500 || dt.QuotaDisplayType != "POINTS" || dt.Market != "enterprise" {
		t.Fatalf("unexpected device token response: %+v", dt)
	}

	// 3. /v1/models ETag + 304
	reqModels, _ := http.NewRequest(http.MethodGet, b.Origin()+"/v1/models", nil)
	reqModels.Header.Set("Authorization", "Bearer "+dt.APIKey)
	mResp, err := http.DefaultClient.Do(reqModels)
	if err != nil || mResp.StatusCode != http.StatusOK {
		t.Fatalf("models failed: %v", err)
	}
	etag := mResp.Header.Get("ETag")
	_ = mResp.Body.Close()

	req304, _ := http.NewRequest(http.MethodGet, b.Origin()+"/v1/models", nil)
	req304.Header.Set("Authorization", "Bearer "+dt.APIKey)
	req304.Header.Set("If-None-Match", etag)
	m304, _ := http.DefaultClient.Do(req304)
	if m304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", m304.StatusCode)
	}
	_ = m304.Body.Close()

	// 4. Upload with 401 CookieJar auto-refresh
	require401.Store(true)
	upReq, _ := http.NewRequest(http.MethodPost, b.Origin()+"/v1/media/uploads", strings.NewReader(`{"kind":"image","mime":"image/png","bytes":3,"sha256":"8f8cbb7dcf46e0bc7d53265749a6c17d116093a6ba95e442764060c76fd4a86c"}`))
	upReq.Header.Set("Authorization", "Bearer "+dt.APIKey)
	upResp, _ := http.DefaultClient.Do(upReq)
	var upCreate struct {
		Ticket    string `json:"ticket"`
		UploadURL string `json:"upload_url"`
	}
	_ = json.NewDecoder(upResp.Body).Decode(&upCreate)
	_ = upResp.Body.Close()

	putReq, _ := http.NewRequest(http.MethodPut, upCreate.UploadURL, bytes.NewReader([]byte("png")))
	putResp, _ := http.DefaultClient.Do(putReq)
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("upload PUT failed: %d", putResp.StatusCode)
	}
	_ = putResp.Body.Close()

	compReq, _ := http.NewRequest(http.MethodPost, b.Origin()+"/v1/media/uploads/complete", strings.NewReader(`{"ticket":"`+upCreate.Ticket+`"}`))
	compReq.Header.Set("Authorization", "Bearer "+dt.APIKey)
	compResp, _ := http.DefaultClient.Do(compReq)
	var compBody struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(compResp.Body).Decode(&compBody)
	_ = compResp.Body.Close()
	if compBody.URL != "https://tos.example.com/f1.png" {
		t.Fatalf("unexpected upload complete url: %q", compBody.URL)
	}
	if sessionCalls.Load() < 2 {
		t.Fatalf("expected session cookie refresh on 401, got %d calls", sessionCalls.Load())
	}

	// 5. Video proxy key resolution
	vReq, _ := http.NewRequest(http.MethodPost, b.Origin()+"/v1/videos", strings.NewReader(`{"model":"doubao-seedance-1-0-pro"}`))
	vReq.Header.Set("Authorization", "Bearer "+dt.APIKey)
	vResp, err := http.DefaultClient.Do(vReq)
	if err != nil || vResp.StatusCode != http.StatusOK {
		t.Fatalf("video proxy failed: err=%v status=%v", err, vResp)
	}
	rawV, _ := io.ReadAll(vResp.Body)
	_ = vResp.Body.Close()
	if !strings.Contains(string(rawV), "task-1") || tokenCreates.Load() != 0 {
		t.Fatalf("unexpected video proxy result: %s creates=%d", string(rawV), tokenCreates.Load())
	}

	// 6. DELETE /v1/beeftv/connection -> revoke
	delReq, _ := http.NewRequest(http.MethodDelete, b.Origin()+"/v1/beeftv/connection", nil)
	delReq.Header.Set("Authorization", "Bearer "+dt.APIKey)
	delResp, _ := http.DefaultClient.Do(delReq)
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent || !revoked.Load() {
		t.Fatalf("expected 204 and revoke called")
	}
}

func TestFetchBalanceDoesNotSendSessionCookie(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "secret-cookie", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/api/desktop-auth/balance":
			if r.Header.Get("Cookie") != "" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"无权进行此操作，未提供 New-Api-User","success":false}`))
				return
			}
			if r.Header.Get("Authorization") != "Bearer desktop-tok-xyz" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"user_id":            329,
					"wallet_balance":     9.06871,
					"wallet_quota":       4534355,
					"quota_display_type": "CNY",
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	b := &Bridge{
		contract:    RuntimeContract{CanvasBaseURL: srv.URL},
		jar:         jar,
		httpClient:  &http.Client{Jar: jar, Timeout: 5 * time.Second},
		tokenClient: &http.Client{Timeout: 5 * time.Second},
		session:     &persistedSession{DesktopToken: "desktop-tok-xyz"},
	}

	if err := b.refreshSessionCookie(context.Background()); err != nil {
		t.Fatalf("refreshSessionCookie failed: %v", err)
	}
	bal, ok := b.fetchBalance(context.Background())
	if !ok || bal.Points != 4534355 || bal.Quota != 4534355 {
		t.Fatalf("expected (points=4534355, quota=4534355, true), got (%+v, %v)", bal, ok)
	}
}

func TestFetchBalanceFailureReportsUnknown(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "upstream 502",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "bad gateway", http.StatusBadGateway)
			},
		},
		{
			name: "success false",
			handler: func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": "upstream error"})
			},
		},
		{
			name: "invalid json",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("not-json"))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			b := &Bridge{
				contract:   RuntimeContract{CanvasBaseURL: srv.URL},
				httpClient: &http.Client{Timeout: 5 * time.Second},
				session:    &persistedSession{DesktopToken: "desktop-tok-xyz"},
			}
			bal, ok := b.fetchBalance(context.Background())
			if ok || bal.Points != 0 || bal.Quota != 0 {
				t.Fatalf("expected unknown balance, got (%+v, %v)", bal, ok)
			}

			// 桥层对外响应不得把刷新失败写成余额 0 / quota 0。
			b.catalog = newCatalogCache(b)
			rec := httptest.NewRecorder()
			b.handleGetConnection(rec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("handleGetConnection status = %d, body = %s", rec.Code, rec.Body.String())
			}
			var payload map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("unmarshal connection: %v", err)
			}
			if _, exists := payload["balance_cny"]; exists {
				t.Fatalf("expected balance_cny omitted on failure, got %v", payload["balance_cny"])
			}
			if _, exists := payload["points"]; exists {
				t.Fatalf("expected points omitted on failure, got %v", payload["points"])
			}
			if _, exists := payload["quota"]; exists {
				t.Fatalf("expected quota omitted on failure, got %v", payload["quota"])
			}
		})
	}
}

func TestFetchBalanceNetworkErrorReportsUnknown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := srv.URL
	srv.Close()
	b := &Bridge{
		contract:   RuntimeContract{CanvasBaseURL: closedURL},
		httpClient: &http.Client{Timeout: 2 * time.Second},
		session:    &persistedSession{DesktopToken: "desktop-tok-xyz"},
	}
	bal, ok := b.fetchBalance(context.Background())
	if ok || bal.Points != 0 || bal.Quota != 0 {
		t.Fatalf("expected unknown balance on network error, got (%+v, %v)", bal, ok)
	}
}

func TestSFGroupDoRecoversPanic(t *testing.T) {
	var g sfGroup
	started := make(chan struct{})
	release := make(chan struct{})
	leaderErr := make(chan error, 1)
	go func() {
		_, err := g.Do("k", func() (any, error) {
			close(started)
			<-release
			panic("boom")
		})
		leaderErr <- err
	}()
	<-started

	waiterErr := make(chan error, 1)
	go func() {
		_, err := g.Do("k", func() (any, error) {
			return "unexpected", nil
		})
		waiterErr <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)

	select {
	case err := <-leaderErr:
		if err == nil || !strings.Contains(err.Error(), "panic") {
			t.Fatalf("expected panic converted to error, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("leader blocked after panic")
	}
	select {
	case err := <-waiterErr:
		if err == nil || !strings.Contains(err.Error(), "panic") {
			t.Fatalf("expected waiter to observe panic error, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("waiter blocked after fn panic")
	}

	g.mu.Lock()
	remaining := len(g.m)
	g.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected singleflight map cleaned after panic, got %d entries", remaining)
	}
	val, err := g.Do("k", func() (any, error) { return "ok", nil })
	if err != nil || val != "ok" {
		t.Fatalf("expected subsequent call to run normally, got (%v, %v)", val, err)
	}
}

func TestPendingAuthPrunesExpiredAndCapsSize(t *testing.T) {
	b := &Bridge{pending: make(map[string]*pendingAuth)}
	now := time.Now()
	b.pending["old"] = &pendingAuth{DeviceCode: "old", State: "s-old", CreatedAt: now.Add(-pendingAuthTTL - time.Minute)}
	b.mu.Lock()
	b.prunePendingLocked(now)
	b.mu.Unlock()
	if _, exists := b.pending["old"]; exists {
		t.Fatalf("expected expired pending auth pruned")
	}
	for i := 0; i < maxPendingAuthCount; i++ {
		code := "c" + strconv.Itoa(i)
		b.pending[code] = &pendingAuth{DeviceCode: code, CreatedAt: now.Add(time.Duration(i) * time.Second)}
	}
	b.mu.Lock()
	b.prunePendingLocked(now)
	b.mu.Unlock()
	if len(b.pending) != maxPendingAuthCount-1 {
		t.Fatalf("expected oldest entry evicted down to %d, got %d", maxPendingAuthCount-1, len(b.pending))
	}
	if _, exists := b.pending["c0"]; exists {
		t.Fatalf("expected oldest entry c0 evicted")
	}
}
