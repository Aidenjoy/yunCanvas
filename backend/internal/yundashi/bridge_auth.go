package yundashi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	utokenDesktopClientID = "yun-token-desktop"
	pendingAuthTTL        = 10 * time.Minute
	maxPendingAuthCount   = 128
)

type pendingAuth struct {
	DeviceCode   string
	UserCode     string
	State        string
	CodeVerifier string
	Authorized   bool
	ErrCode      string
	BalanceCNY   string
	Quota        int64
	QuotaPerUnit int64
	CreatedAt    time.Time
}

// pendingAuthExpired 判断待授权记录是否已超时；CreatedAt 为零值（历史调用方直接构造）视为未过期。
func pendingAuthExpired(p *pendingAuth, now time.Time) bool {
	if p == nil {
		return true
	}
	return !p.CreatedAt.IsZero() && now.Sub(p.CreatedAt) > pendingAuthTTL
}

// prunePendingLocked 清理过期待授权记录，并在达到上限时淘汰最旧条目。调用方必须持有 b.mu。
func (b *Bridge) prunePendingLocked(now time.Time) {
	if b.pending == nil {
		b.pending = make(map[string]*pendingAuth)
		return
	}
	for code, p := range b.pending {
		if pendingAuthExpired(p, now) {
			delete(b.pending, code)
		}
	}
	for len(b.pending) >= maxPendingAuthCount {
		oldestCode := ""
		var oldest time.Time
		for code, p := range b.pending {
			if oldestCode == "" || p.CreatedAt.Before(oldest) {
				oldestCode = code
				oldest = p.CreatedAt
			}
		}
		if oldestCode == "" {
			break
		}
		delete(b.pending, oldestCode)
	}
}

func (b *Bridge) handleDeviceCode(w http.ResponseWriter, r *http.Request) {
	state := randomHex(16) // 32 chars
	deviceCode := randomHex(24)
	userCode := strings.ToUpper(randomHex(4))
	now := time.Now()

	b.mu.Lock()
	b.prunePendingLocked(now)
	b.pending[deviceCode] = &pendingAuth{
		DeviceCode: deviceCode,
		UserCode:   userCode,
		State:      state,
		CreatedAt:  now,
	}
	b.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":               deviceCode,
		"user_code":                 userCode,
		"verification_uri":          b.origin + "/desktop-auth",
		"verification_uri_complete": b.origin + "/desktop-auth?state=" + url.QueryEscape(state),
		"expires_in":                600,
		"interval":                  2,
	})
}

func (b *Bridge) handleDesktopAuth(w http.ResponseWriter, r *http.Request) {
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if state == "" {
		http.Error(w, "missing state", http.StatusBadRequest)
		return
	}
	now := time.Now()
	b.mu.Lock()
	var target *pendingAuth
	for code, p := range b.pending {
		if pendingAuthExpired(p, now) {
			delete(b.pending, code)
			continue
		}
		if p.State == state {
			target = p
			break
		}
	}
	if target == nil {
		b.mu.Unlock()
		http.Error(w, "invalid state", http.StatusBadRequest)
		return
	}
	verifier := randomHex(32) // 64 chars
	target.CodeVerifier = verifier
	b.mu.Unlock()

	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", utokenDesktopClientID)
	q.Set("redirect_uri", b.origin+"/desktop-auth/callback")
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")

	http.Redirect(w, r, b.utokenURL("/api/desktop-auth/authorize?"+q.Encode()), http.StatusFound)
}

func (b *Bridge) handleDesktopCallback(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		http.Error(w, "missing code or state", http.StatusBadRequest)
		return
	}

	now := time.Now()
	b.mu.RLock()
	var target *pendingAuth
	for _, p := range b.pending {
		if p.State == state && !pendingAuthExpired(p, now) {
			target = p
			break
		}
	}
	var verifier string
	if target != nil {
		verifier = target.CodeVerifier
	}
	b.mu.RUnlock()

	if target == nil || verifier == "" {
		http.Error(w, "invalid or expired state", http.StatusBadRequest)
		return
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", utokenDesktopClientID)
	form.Set("code", code)
	form.Set("redirect_uri", b.origin+"/desktop-auth/callback")
	form.Set("code_verifier", verifier)

	req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, b.utokenURL("/api/desktop-auth/token"), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := b.tokenHTTPClient().Do(req)
	if err != nil {
		http.Error(w, "token exchange failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, "token exchange rejected", http.StatusBadGateway)
		return
	}

	var tokenResp struct {
		AccessToken    string            `json:"access_token"`
		LanguageAPIKey string            `json:"language_api_key"`
		ImageAPIKey    string            `json:"image_api_key"`
		VideoAPIKey    string            `json:"video_api_key"`
		VideoModel     string            `json:"video_model"`
		Video4K        bool              `json:"video_4k"`
		VideoAPIKeys   []DesktopVideoKey `json:"video_api_keys"`
		User           struct {
			ID          int    `json:"id"`
			Username    string `json:"username"`
			DisplayName string `json:"display_name"`
			Group       string `json:"group"`
		} `json:"user"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil || tokenResp.AccessToken == "" {
		http.Error(w, "invalid token response", http.StatusBadGateway)
		return
	}

	videoKeys := make([]DesktopVideoKey, 0, len(tokenResp.VideoAPIKeys))
	for _, vk := range tokenResp.VideoAPIKeys {
		key := strings.TrimSpace(vk.APIKey)
		if key == "" {
			continue
		}
		videoKeys = append(videoKeys, DesktopVideoKey{
			Model:   strings.TrimSpace(vk.Model),
			APIKey:  key,
			Video4K: vk.Video4K,
		})
	}
	legacyKey := strings.TrimSpace(tokenResp.VideoAPIKey)
	legacyModel := strings.TrimSpace(tokenResp.VideoModel)
	legacy4K := tokenResp.Video4K
	if len(videoKeys) == 0 && legacyKey != "" {
		videoKeys = []DesktopVideoKey{{
			Model:   legacyModel,
			APIKey:  legacyKey,
			Video4K: legacy4K,
		}}
	} else if legacyKey == "" && len(videoKeys) > 0 {
		legacyKey = videoKeys[0].APIKey
		legacyModel = videoKeys[0].Model
		legacy4K = videoKeys[0].Video4K
	}

	sess := &persistedSession{
		DesktopToken:   tokenResp.AccessToken,
		LanguageAPIKey: tokenResp.LanguageAPIKey,
		ImageAPIKey:    strings.TrimSpace(tokenResp.ImageAPIKey),
		VideoAPIKey:    legacyKey,
		VideoModel:     legacyModel,
		Video4K:        legacy4K,
		VideoKeys:      videoKeys,
		BridgeAPIKey:   "sk-yundashi-" + randomHex(16),
		UserID:         tokenResp.User.ID,
		Username:       tokenResp.User.Username,
		DisplayName:    tokenResp.User.DisplayName,
		Group:          tokenResp.User.Group,
	}
	b.mu.Lock()
	b.session = sess
	b.resetCookieJarLocked()
	b.mu.Unlock()
	b.clearCatalogCache()
	b.clearLocalKeyUnavailableResults()
	_ = b.saveSession(sess)

	// Populate CookieJar immediately
	_ = b.refreshSessionCookie(r.Context())

	balCNY, quota, balanceOK := b.fetchBalance(r.Context())

	b.mu.Lock()
	target.Authorized = true
	if balanceOK {
		target.BalanceCNY = balCNY
		target.Quota = quota
	}
	target.QuotaPerUnit = 500000
	b.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<!doctype html><html><meta charset="utf-8"><title>授权成功</title><body style="font-family:sans-serif;text-align:center;padding:48px;"><h2>授权成功，可返回云大师画布</h2></body></html>`))
}

func (b *Bridge) handleDeviceToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceCode string `json:"device_code"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	b.mu.Lock()
	p := b.pending[req.DeviceCode]
	if pendingAuthExpired(p, time.Now()) {
		delete(b.pending, req.DeviceCode)
		p = nil
	}
	sess := b.session
	b.mu.Unlock()

	if p == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "expired_token", "error_description": "device code not found"})
		return
	}
	if !p.Authorized || sess == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "authorization_pending", "error_description": "waiting for user"})
		return
	}

	displayName := sess.DisplayName
	if displayName == "" {
		displayName = sess.Username
	}
	payload := map[string]any{
		"api_key":  sess.BridgeAPIKey,
		"base_url": b.origin + "/v1",
		"market":   "enterprise",
		"group":    "enterprise",
		"key_name": "云大师画布",
		"token_id": sess.UserID,
		"account": map[string]any{
			"id":           sess.UserID,
			"username":     sess.Username,
			"display_name": displayName,
			"email":        "",
		},
		"quota_per_unit": p.QuotaPerUnit,
	}
	if p.BalanceCNY != "" {
		payload["balance_cny"] = p.BalanceCNY
		payload["quota"] = p.Quota
	}
	writeJSON(w, http.StatusOK, payload)
}

func (b *Bridge) handleDeviceComplete(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (b *Bridge) handleDeviceCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceCode string `json:"device_code"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	b.mu.Lock()
	delete(b.pending, req.DeviceCode)
	b.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (b *Bridge) handleDeleteConnection(w http.ResponseWriter, r *http.Request) {
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess != nil && sess.DesktopToken != "" {
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, b.utokenURL("/api/desktop-auth/revoke"), nil)
		req.Header.Set("Authorization", "Bearer "+sess.DesktopToken)
		if resp, err := b.tokenHTTPClient().Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
	b.clearSession()
	w.WriteHeader(http.StatusNoContent)
}

func (b *Bridge) refreshSessionCookie(ctx context.Context) error {
	_, err := b.sf.Do("refresh_session_cookie", func() (any, error) {
		b.mu.RLock()
		sess := b.session
		b.mu.RUnlock()
		if sess == nil || sess.DesktopToken == "" {
			return nil, errors.New("no desktop session")
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, b.utokenURL("/api/desktop-auth/session"), nil)
		req.Header.Set("Authorization", "Bearer "+sess.DesktopToken)
		resp, err := b.sessionHTTPClient().Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("desktop-auth/session returned %d", resp.StatusCode)
		}
		return nil, nil
	})
	return err
}

// doUserAuthRequest executes a UserAuth-protected utoken request with CookieJar + New-Api-User,
// automatically refreshing the session cookie on 401 and retrying once.
func (b *Bridge) doUserAuthRequest(ctx context.Context, method, path, contentType string, body []byte) (*http.Response, error) {
	return b.doUserAuthRequestWithClient(ctx, nil, method, path, contentType, body)
}

// doUserAuthRequestWithClient 与 doUserAuthRequest 相同，但允许指定超时更长的客户端
// （大文件上传需要 180s，普通会话请求仍是 30s）。client 为 nil 时沿用会话客户端。
func (b *Bridge) doUserAuthRequestWithClient(ctx context.Context, client *http.Client, method, path, contentType string, body []byte) (*http.Response, error) {
	return b.doUserAuthRequestWithOptions(ctx, client, method, path, contentType, func() (io.Reader, error) {
		if body == nil {
			return nil, nil
		}
		return bytes.NewReader(body), nil
	}, nil)
}

func (b *Bridge) doUserAuthRequestWithOptions(
	ctx context.Context,
	client *http.Client,
	method, path, contentType string,
	bodyFactory func() (io.Reader, error),
	headers http.Header,
) (*http.Response, error) {
	b.mu.RLock()
	sess := b.session
	jar := b.jar
	b.mu.RUnlock()
	if sess == nil {
		return nil, errors.New("not authenticated")
	}
	if client == nil {
		client = b.sessionHTTPClient()
	}

	u, _ := url.Parse(b.utokenURL(path))
	if jar == nil || len(jar.Cookies(u)) == 0 {
		if err := b.refreshSessionCookie(ctx); err != nil {
			return nil, err
		}
	}

	send := func() (*http.Response, error) {
		var reader io.Reader
		if bodyFactory != nil {
			var err error
			reader, err = bodyFactory()
			if err != nil {
				return nil, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, b.utokenURL(path), reader)
		if err != nil {
			return nil, err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		req.Header.Set("New-Api-User", strconv.Itoa(sess.UserID))
		for k, vals := range headers {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		return client.Do(req)
	}

	resp, err := send()
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close()
		if err := b.refreshSessionCookie(ctx); err != nil {
			return nil, err
		}
		return send()
	}
	return resp, nil
}
