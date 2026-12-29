package yundashi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var activeBridge atomic.Pointer[Bridge]

// ActiveSessionExpired reports whether a managed yundashi bridge is running
// in the current process and its session has been invalidated/expired.
func ActiveSessionExpired() bool {
	if !Active() {
		return false
	}
	b := activeBridge.Load()
	return b != nil && !b.isAuthenticated()
}

const (
	sessionFileName    = "yundashi-session.json"
	bridgePortFileName = "bridge-port"
)

type Bridge struct {
	contract     RuntimeContract
	dataDir      string
	listener     net.Listener
	server       *http.Server
	origin       string
	httpClient   *http.Client // sessionClient with CookieJar for UserAuth endpoints
	tokenClient  *http.Client // cookieless client for Bearer desktop_token / APIKey endpoints
	mediaClient  *http.Client // long-timeout cookieless client for sync image / media submit endpoints
	uploadClient *http.Client // long-timeout session client (CookieJar) for large media uploads
	jar          *cookiejar.Jar

	mu          sync.RWMutex
	session     *persistedSession
	pending     map[string]*pendingAuth
	uploads     map[string]*uploadTicket
	topupOrders map[string]topupOrderRecord
	mediaTaskMu sync.RWMutex
	mediaTasks  map[string]mediaTaskBinding

	// 媒体提交去重与终态缓存：桌面端超时后会按同一个 task_ref 重发提交或查询，
	// 这里按编号复用第一次的结果，避免重复提交（重复扣费）与查询 404 死路。
	mediaStateMu sync.Mutex
	mediaResults map[string]mediaResultEntry
	mediaFaults  map[string]int
	// mediaUnconfirmed 记录「提交返回 5xx/超时、尚未拿到上游任务号」的 task_ref。
	// 它与 4xx 拒单缓存是两回事：拒单是确定结论，未确认只是不知道上游有没有受理，
	// 查询时必须收敛成 submission_unknown 终态，而不是继续 404 轮询。
	mediaUnconfirmed map[string]mediaResultEntry

	keys    *keyPool
	catalog *catalogCache
	updater *UpdateManager
	points  *pointsManager
	sf      sfGroup

	sessionCookieMu      sync.Mutex
	sessionCookieAt      time.Time
	sessionCooldownUntil time.Time
	session429Backoff    time.Duration
}

type persistedSession struct {
	DesktopToken string `json:"desktop_token"`
	APIKey       string `json:"api_key,omitempty"`
	BridgeAPIKey string `json:"bridge_api_key"`
	UserID       int    `json:"user_id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	Group        string `json:"group"`
}

func listenBridgePort(dataDir string) (net.Listener, error) {
	portPath := ""
	if strings.TrimSpace(dataDir) != "" {
		portPath = filepath.Join(dataDir, bridgePortFileName)
		if raw, err := os.ReadFile(portPath); err == nil {
			if port, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && port > 0 && port <= 65535 {
				if ln, listenErr := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); listenErr == nil {
					return ln, nil
				}
			}
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if portPath != "" {
		if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
			_ = os.MkdirAll(filepath.Dir(portPath), 0o755)
			_ = os.WriteFile(portPath, []byte(strconv.Itoa(tcpAddr.Port)), 0o600)
		}
	}
	return ln, nil
}

// StartBridge starts the in-process 127.0.0.1:<port> utoken protocol bridge when yundashi.Active() is true.
func StartBridge(dataDir string) (*Bridge, error) {
	contract, ok := Contract()
	if !ok {
		return nil, errors.New("yundashi runtime contract is not active")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}
	ln, err := listenBridgePort(dataDir)
	if err != nil {
		return nil, fmt.Errorf("listen 127.0.0.1: %w", err)
	}
	origin := "http://" + ln.Addr().String()
	b := &Bridge{
		contract: contract,
		dataDir:  dataDir,
		listener: ln,
		origin:   origin,
		jar:      jar,
		httpClient: &http.Client{
			Jar:       jar,
			Timeout:   30 * time.Second,
			Transport: nil,
		},
		tokenClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: nil,
		},
		mediaClient: &http.Client{
			Timeout:   mediaUpstreamTimeout,
			Transport: nil,
		},
		uploadClient: &http.Client{
			Jar:       jar,
			Timeout:   mediaUploadTimeout,
			Transport: nil,
		},
		pending: make(map[string]*pendingAuth),
		uploads: make(map[string]*uploadTicket),
	}
	tr := b.upstreamTransport()
	b.httpClient.Transport = tr
	b.tokenClient.Transport = tr
	b.mediaClient.Transport = tr
	b.uploadClient.Transport = tr
	b.keys = newKeyPool(b)
	b.catalog = newCatalogCache(b)
	_ = b.loadSession()
	_ = b.loadMediaTaskBindings()
	_ = b.loadMediaSubmitUnconfirmed()

	mux := http.NewServeMux()
	b.registerRoutes(mux)
	b.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	SetLoopbackOrigin(origin)
	activeBridge.Store(b)
	if strings.TrimSpace(os.Getenv("BEEFTV_SKILLHUB_URL")) == "" {
		_ = os.Setenv("BEEFTV_SKILLHUB_URL", origin+"/api/beeftv/skillhub/v1")
	}
	go func() {
		_ = b.server.Serve(ln)
	}()
	return b, nil
}

func (b *Bridge) Origin() string {
	return b.origin
}

func (b *Bridge) tokenHTTPClient() *http.Client {
	b.mu.RLock()
	tokenClient, httpClient := b.tokenClient, b.httpClient
	b.mu.RUnlock()
	if tokenClient != nil {
		return tokenClient
	}
	if httpClient != nil {
		return httpClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (b *Bridge) mediaHTTPClient() *http.Client {
	b.mu.RLock()
	mediaClient, tokenClient := b.mediaClient, b.tokenClient
	b.mu.RUnlock()
	if mediaClient != nil {
		return mediaClient
	}
	if tokenClient != nil && tokenClient.Timeout >= mediaUpstreamTimeout {
		return tokenClient
	}
	return &http.Client{Timeout: mediaUpstreamTimeout}
}

// uploadHTTPClient 给大文件上传用：带 CookieJar（UserAuth 需要）但超时远长于
// 普通会话请求，避免几十 MB 参考图在 30s 被掐断。
func (b *Bridge) uploadHTTPClient() *http.Client {
	b.mu.RLock()
	uploadClient, httpClient, jar := b.uploadClient, b.httpClient, b.jar
	b.mu.RUnlock()
	if uploadClient != nil {
		return uploadClient
	}
	if httpClient != nil && httpClient.Timeout >= mediaUploadTimeout {
		return httpClient
	}
	client := &http.Client{Timeout: mediaUploadTimeout}
	if jar != nil {
		client.Jar = jar
	}
	return client
}

func (b *Bridge) sessionHTTPClient() *http.Client {
	b.mu.RLock()
	httpClient := b.httpClient
	b.mu.RUnlock()
	if httpClient != nil {
		return httpClient
	}
	return b.tokenHTTPClient()
}

func (b *Bridge) Close() error {
	activeBridge.CompareAndSwap(b, nil)
	SetLoopbackOrigin("")
	if b.server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return b.server.Shutdown(ctx)
}

func (b *Bridge) registerRoutes(mux *http.ServeMux) {
	// Public device/PKCE endpoints (no bridge Bearer key required)
	mux.HandleFunc("POST /api/oauth/device/code", b.handleDeviceCode)
	mux.HandleFunc("POST /api/oauth/device/token", b.handleDeviceToken)
	mux.HandleFunc("POST /api/oauth/device/complete", b.handleDeviceComplete)
	mux.HandleFunc("POST /api/oauth/device/cancel", b.handleDeviceCancel)
	mux.HandleFunc("GET /desktop-auth", b.handleDesktopAuth)
	mux.HandleFunc("GET /desktop-auth/callback", b.handleDesktopCallback)

	// Signed-ticket upload data endpoint
	mux.HandleFunc("PUT /v1/media/uploads/{id}/data", b.handleUploadData)

	// Console & payment redirects to real utoken pages
	mux.HandleFunc("GET /console/topup", b.handleRedirectWallet)
	mux.HandleFunc("GET /console/log", b.handleRedirectUsage)
	mux.HandleFunc("GET /api/payments/enterprise/topup-launch", b.handleTopupLaunch)
	b.registerSkillHubRoutes(mux)

	// Authenticated BeefTV-compatible endpoints
	mux.HandleFunc("GET /v1/beeftv/connection", b.requireBridgeAuth(b.handleGetConnection))
	mux.HandleFunc("DELETE /v1/beeftv/connection", b.requireBridgeAuth(b.handleDeleteConnection))
	mux.HandleFunc("GET /v1/beeftv/topup/info", b.requireBridgeAuth(b.handleTopupInfo))
	mux.HandleFunc("POST /v1/beeftv/topup/checkout", b.requireBridgeAuth(b.handleTopupCheckout))
	mux.HandleFunc("POST /v1/beeftv/topup/reconcile", b.requireBridgeAuth(b.handleTopupReconcile))
	mux.HandleFunc("GET /v1/models", b.requireBridgeAuth(b.handleModels))
	mux.HandleFunc("POST /v1/pricing/estimate", b.requireBridgeAuth(b.handlePricingEstimate))
	mux.HandleFunc("POST /v1/media/uploads", b.requireBridgeAuth(b.handleUploadCreate))
	mux.HandleFunc("POST /v1/media/uploads/complete", b.requireBridgeAuth(b.handleUploadComplete))
	mux.HandleFunc("POST /v1/media/uploads/resume", b.requireBridgeAuth(b.handleUploadResume))
	mux.HandleFunc("POST /v1/media/uploads/abort", b.requireBridgeAuth(b.handleUploadAbort))
	mux.HandleFunc("POST /v1/media/tasks", b.requireBridgeAuth(b.handleMediaTaskSubmit))
	mux.HandleFunc("GET /v1/media/tasks/{task_ref}", b.requireBridgeAuth(b.handleMediaTaskQuery))

	// 上游 utoken 目前没有超分/智能擦除路由。明确回 501 + 中文原因，
	// 避免落进透明代理变成上游 404（用户只看到一句 404 page not found）。
	for _, prefix := range []string{
		"/v1/media-upscale/",
		"/v1/video-smart-erase/",
		"/v1/video-subtitle-erase/",
	} {
		mux.HandleFunc(prefix, b.requireBridgeAuth(b.handleUnsupportedTool))
	}

	// Transparent generation reverse proxy (whitelisted paths only)
	proxyHandler := b.requireBridgeAuth(b.handleProxy)
	for _, prefix := range []string{
		"/v1/chat/completions",
		"/v1/responses",
		"/v1/messages",
		"/v1/images/",
		"/v1/videos",
		"/v1/videos/",
		"/v1/video/generations",
		"/v1/video/generations/",
		"/v1/audio/",
		"/v1/tasks",
		"/v1/tasks/",
	} {
		mux.HandleFunc(prefix, proxyHandler)
	}
}

func (b *Bridge) requireBridgeAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		b.mu.RLock()
		sess := b.session
		b.mu.RUnlock()
		if sess == nil || token == "" || !strings.HasPrefix(auth, "Bearer ") || token != sess.BridgeAPIKey {
			writeAuthExpired(w)
			return
		}
		next(w, r)
	}
}

func (b *Bridge) sessionFilePath() string {
	return filepath.Join(b.dataDir, sessionFileName)
}

func (b *Bridge) migrateLegacyDomainFile(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	target := strings.TrimRight(strings.TrimSpace(b.contract.EffectiveBaseURL()), "/")
	if target == "" {
		target = "https://plavo.yundashi.com"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	text := string(raw)
	replaced := strings.ReplaceAll(text, "https://canvas.yundashi.com", target)
	replaced = strings.ReplaceAll(replaced, "http://canvas.yundashi.com", target)
	if replaced != text {
		_ = atomicWriteFile(path, []byte(replaced), 0o600)
	}
}

func (b *Bridge) loadSession() error {
	if strings.TrimSpace(b.dataDir) == "" {
		return nil
	}
	b.migrateLegacyDomainFile(b.sessionFilePath())
	b.migrateLegacyDomainFile(filepath.Join(b.dataDir, "beeftv-connection.json"))
	raw, err := os.ReadFile(b.sessionFilePath())
	if err != nil {
		return err
	}
	var sess persistedSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return err
	}
	// 旧盘会话平滑失效：若 api_key 为空且存在旧拆分 Key 字段，丢弃旧会话引导重新登录。
	if strings.TrimSpace(sess.APIKey) == "" {
		var legacy struct {
			LanguageAPIKey string            `json:"language_api_key"`
			ImageAPIKey    string            `json:"image_api_key"`
			VideoAPIKey    string            `json:"video_api_key"`
			VideoAPIKeys   []json.RawMessage `json:"video_api_keys"`
		}
		if json.Unmarshal(raw, &legacy) == nil &&
			(strings.TrimSpace(legacy.LanguageAPIKey) != "" ||
				strings.TrimSpace(legacy.ImageAPIKey) != "" ||
				strings.TrimSpace(legacy.VideoAPIKey) != "" ||
				len(legacy.VideoAPIKeys) > 0) {
			return errors.New("legacy multi-key session discarded")
		}
	}
	if sess.DesktopToken == "" || sess.BridgeAPIKey == "" {
		return errors.New("invalid persisted session")
	}
	b.mu.Lock()
	b.session = &sess
	b.mu.Unlock()
	return nil
}

func (b *Bridge) saveSession(sess *persistedSession) error {
	if strings.TrimSpace(b.dataDir) == "" {
		return nil
	}
	raw, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(b.sessionFilePath(), raw, 0o600)
}

// resetCookieJarLocked 用全新的 CookieJar 整体替换会话相关 client，而不是并发修改
// 正在被请求使用的 http.Client.Jar 字段。调用方必须持有 b.mu 写锁。
func (b *Bridge) resetCookieJarLocked() {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return
	}
	sessionTimeout := 30 * time.Second
	if b.httpClient != nil && b.httpClient.Timeout > 0 {
		sessionTimeout = b.httpClient.Timeout
	}
	uploadTimeout := mediaUploadTimeout
	if b.uploadClient != nil && b.uploadClient.Timeout > 0 {
		uploadTimeout = b.uploadClient.Timeout
	}
	b.jar = jar
	b.httpClient = &http.Client{Jar: jar, Timeout: sessionTimeout, Transport: b.upstreamTransport()}
	b.uploadClient = &http.Client{Jar: jar, Timeout: uploadTimeout, Transport: b.upstreamTransport()}
	b.sessionCookieMu.Lock()
	b.sessionCookieAt = time.Time{}
	b.sessionCooldownUntil = time.Time{}
	b.session429Backoff = 0
	b.sessionCookieMu.Unlock()
}

func (b *Bridge) clearSession() {
	b.mu.Lock()
	b.session = nil
	b.resetCookieJarLocked()
	b.mu.Unlock()
	b.clearMediaResults()
	if strings.TrimSpace(b.dataDir) != "" {
		_ = os.Remove(b.sessionFilePath())
	}
}

func (b *Bridge) utokenURL(path string) string {
	return b.contract.EffectiveBaseURL() + path
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// sfGroup is a lightweight singleflight implementation to deduplicate concurrent calls.
type sfCall struct {
	wg  sync.WaitGroup
	val any
	err error
}

type sfGroup struct {
	mu sync.Mutex
	m  map[string]*sfCall
}

func (g *sfGroup) Do(key string, fn func() (any, error)) (any, error) {
	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*sfCall)
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := &sfCall{}
	c.wg.Add(1)
	g.m[key] = c
	g.mu.Unlock()

	// fn panic 时也必须唤醒等待者并清理 map，否则同 key 的后续调用会永久阻塞。
	func() {
		defer func() {
			if r := recover(); r != nil {
				c.err = fmt.Errorf("singleflight panic: %v", r)
			}
			c.wg.Done()
			g.mu.Lock()
			delete(g.m, key)
			g.mu.Unlock()
		}()
		c.val, c.err = fn()
	}()
	return c.val, c.err
}
