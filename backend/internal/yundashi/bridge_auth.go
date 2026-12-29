package yundashi

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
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

// 回调页由桌面端本机端口提供，随程序内嵌页面和分镜，不依赖官网静态资源。
//
//go:embed desktop_auth_success.html
var desktopAuthSuccessHTML string

//go:embed desktop_auth_orbit.jpg
var desktopAuthOrbit []byte

var desktopAuthSuccessPage = template.Must(template.New("desktop-auth-success").Parse(desktopAuthSuccessHTML))

type pendingAuth struct {
	DeviceCode   string
	UserCode     string
	State        string
	CodeVerifier string
	Authorized   bool
	ErrCode      string
	Points       int64
	FrozenPoints int64
	Quota        int64
	BalanceOK    bool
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

// handleDesktopCallback 校验本机回调并完成换码，仅在会话就绪后向浏览器展示授权成功页。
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
		AccessToken string `json:"access_token"`
		APIKey      string `json:"api_key"`
		User        struct {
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

	sess := &persistedSession{
		DesktopToken: tokenResp.AccessToken,
		APIKey:       strings.TrimSpace(tokenResp.APIKey),
		BridgeAPIKey: "sk-yundashi-" + randomHex(16),
		UserID:       tokenResp.User.ID,
		Username:     tokenResp.User.Username,
		DisplayName:  tokenResp.User.DisplayName,
		Group:        tokenResp.User.Group,
	}
	b.mu.Lock()
	b.session = sess
	b.resetCookieJarLocked()
	b.mu.Unlock()
	b.clearCatalogCache()
	b.clearLocalKeyUnavailableResults()
	_ = b.saveSession(sess)

	// Populate CookieJar immediately and proactively warm model catalog when api_key is present.
	_ = b.refreshSessionCookie(r.Context())
	if sess.APIKey != "" && b.catalog != nil {
		_, _, _ = b.catalog.get(r.Context())
	}

	bal, balanceOK := b.fetchBalance(r.Context())

	b.mu.Lock()
	target.Authorized = true
	if balanceOK {
		target.Points = bal.Points
		target.FrozenPoints = bal.FrozenPoints
		target.Quota = bal.Quota
		target.BalanceOK = true
	}
	b.mu.Unlock()

	brandName := strings.TrimSpace(b.contract.ProductName)
	if brandName == "" {
		brandName = strings.TrimSpace(ProductName())
	}
	if brandName == "" {
		brandName = "PLAVO"
	}
	// 成功页只接收品牌名和静态图片，不向外部资源发送带授权参数的回调地址。
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	_ = desktopAuthSuccessPage.Execute(w, struct {
		Brand string
		Orbit string
	}{
		Brand: brandName,
		Orbit: base64.StdEncoding.EncodeToString(desktopAuthOrbit),
	})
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
	keyName := strings.TrimSpace(b.contract.ProductName)
	if keyName == "" {
		keyName = strings.TrimSpace(ProductName())
	}
	if keyName == "" {
		keyName = "PLAVO"
	}
	payload := map[string]any{
		"api_key":  sess.BridgeAPIKey,
		"base_url": b.origin + "/v1",
		"market":   "enterprise",
		"group":    "enterprise",
		"key_name": keyName,
		"token_id": sess.UserID,
		"account": map[string]any{
			"id":           sess.UserID,
			"username":     sess.Username,
			"display_name": displayName,
			"email":        "",
		},
		"quota_display_type": "POINTS",
	}
	if p.BalanceOK {
		payload["points"] = p.Points
		payload["frozen_points"] = p.FrozenPoints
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
	b.clearCatalogCache()
	w.WriteHeader(http.StatusNoContent)
}

var (
	errSessionAuthExpired = errors.New("desktop session expired")
	errSessionRateLimited = errors.New("desktop session rate limited")
)

func parseRetryAfterSeconds(raw string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || secs <= 0 {
		return 0
	}
	d := time.Duration(secs) * time.Second
	if d < 15*time.Second {
		return 15 * time.Second
	}
	if d > 60*time.Second {
		return 60 * time.Second
	}
	return d
}

func (b *Bridge) refreshSessionCookie(ctx context.Context) error {
	return b.refreshSessionCookieWithForce(ctx, false)
}

func (b *Bridge) refreshSessionCookieWithForce(ctx context.Context, force bool) error {
	_, err := b.sf.Do("refresh_session_cookie", func() (any, error) {
		b.mu.RLock()
		sess := b.session
		jar := b.jar
		b.mu.RUnlock()
		if sess == nil || sess.DesktopToken == "" {
			return nil, fmt.Errorf("%w: no desktop session", errSessionAuthExpired)
		}
		now := time.Now()
		b.sessionCookieMu.Lock()
		cooldownUntil := b.sessionCooldownUntil
		lastAt := b.sessionCookieAt
		b.sessionCookieMu.Unlock()
		if now.Before(cooldownUntil) {
			return nil, fmt.Errorf("%w: cooldown until %s", errSessionRateLimited, cooldownUntil.Format(time.RFC3339))
		}
		if !force && jar != nil && !lastAt.IsZero() && now.Sub(lastAt) < 10*time.Second {
			if u, err := url.Parse(b.utokenURL("/api/canvas/points")); err == nil && len(jar.Cookies(u)) > 0 {
				return nil, nil
			}
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, b.utokenURL("/api/desktop-auth/session"), nil)
		req.Header.Set("Authorization", "Bearer "+sess.DesktopToken)
		resp, err := b.sessionHTTPClient().Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			b.invalidateExpiredSession(sess)
			return nil, fmt.Errorf("%w: desktop-auth/session returned 401", errSessionAuthExpired)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			wait := parseRetryAfterSeconds(resp.Header.Get("Retry-After"))
			b.sessionCookieMu.Lock()
			if wait == 0 {
				if b.session429Backoff <= 0 {
					b.session429Backoff = 15 * time.Second
				} else {
					b.session429Backoff *= 2
					if b.session429Backoff > 60*time.Second {
						b.session429Backoff = 60 * time.Second
					}
				}
				wait = b.session429Backoff
			} else {
				b.session429Backoff = wait
			}
			b.sessionCooldownUntil = time.Now().Add(wait)
			b.sessionCookieMu.Unlock()
			return nil, fmt.Errorf("%w: desktop-auth/session returned 429", errSessionRateLimited)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("desktop-auth/session returned %d", resp.StatusCode)
		}
		b.sessionCookieMu.Lock()
		b.sessionCookieAt = time.Now()
		b.sessionCooldownUntil = time.Time{}
		b.session429Backoff = 0
		b.sessionCookieMu.Unlock()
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
		if err := b.refreshSessionCookieWithForce(ctx, true); err != nil {
			return nil, err
		}
		return send()
	}
	return resp, nil
}
