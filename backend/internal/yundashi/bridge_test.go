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
				"access_token":     "dt-access-token-xyz",
				"token_type":       "Bearer",
				"expires_in":       7776000,
				"language_api_key": "sk-lang-123",
				"image_api_key":    "sk-img-123",
				"video_api_key":    "sk-video-99",
				"video_model":      "doubao-seedance-1-0-pro",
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
			if r.Header.Get("Authorization") != "Bearer sk-video-99" {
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
	_ = os.WriteFile(cfg, []byte(`{"version":1,"env":"dev","productName":"云大师画布","shortName":"云大师画布","appId":"com.yundashi.canvas","protocolScheme":"yundashi-canvas","artifactPrefix":"YundashiCanvas","dataDirName":"YundashiCanvas","runtimeDirName":".yundashi-canvas","utokenBaseUrl":"`+utoken.URL+`","insecure":true,"utokenOnly":true,"hideUpstreamLinks":true}`), 0o600)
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
		APIKey     string `json:"api_key"`
		BalanceCNY string `json:"balance_cny"`
		Market     string `json:"market"`
	}
	_ = json.NewDecoder(dtResp.Body).Decode(&dt)
	_ = dtResp.Body.Close()
	if !strings.HasPrefix(dt.APIKey, "sk-yundashi-") || dt.BalanceCNY != "12.35" || dt.Market != "enterprise" {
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
		contract:    RuntimeContract{UtokenBaseURL: srv.URL},
		jar:         jar,
		httpClient:  &http.Client{Jar: jar, Timeout: 5 * time.Second},
		tokenClient: &http.Client{Timeout: 5 * time.Second},
		session:     &persistedSession{DesktopToken: "desktop-tok-xyz"},
	}

	if err := b.refreshSessionCookie(context.Background()); err != nil {
		t.Fatalf("refreshSessionCookie failed: %v", err)
	}
	balCNY, quota := b.fetchBalance(context.Background())
	if balCNY != "9.07" || quota != 4534355 {
		t.Fatalf("expected (9.07, 4534355), got (%q, %d)", balCNY, quota)
	}
}
