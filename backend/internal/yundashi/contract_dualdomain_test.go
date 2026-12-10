package yundashi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func writeContract(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, RuntimeFileName)
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(RuntimeConfigEnv, cfg)
	ResetForTest()
	t.Cleanup(ResetForTest)
}

func TestContractDualDomainProd(t *testing.T) {
	writeContract(t, `{
  "version": 1,
  "env": "prod",
  "productName": "友药柜画布",
  "shortName": "友药柜画布",
  "appId": "cn.uyaogui.canvas",
  "protocolScheme": "uyaogui-canvas",
  "artifactPrefix": "UyaoguiCanvas",
  "dataDirName": "UyaoguiCanvas",
  "runtimeDirName": ".uyaogui-canvas",
  "utokenBaseUrl": "https://token.uyaogui.com",
  "authBaseUrl": "https://canvas.uyaogui.com",
  "apiBaseUrl": "https://token.uyaogui.com",
  "insecure": false,
  "utokenOnly": true,
  "hideUpstreamLinks": true
}`)

	if !Active() {
		t.Fatal("expected Active() == true")
	}
	if got := AuthBaseURL(); got != "https://canvas.uyaogui.com" {
		t.Fatalf("AuthBaseURL = %q, want https://canvas.uyaogui.com", got)
	}
	if got := APIBaseURL(); got != "https://token.uyaogui.com" {
		t.Fatalf("APIBaseURL = %q, want https://token.uyaogui.com", got)
	}
	// 业务源跟随业务域名，登录域名不得污染。
	if got := ManagedOrigin(); got != "https://token.uyaogui.com" {
		t.Fatalf("ManagedOrigin = %q, want https://token.uyaogui.com", got)
	}
	if got := WalletURL(); got != "https://token.uyaogui.com/wallet" {
		t.Fatalf("WalletURL = %q, want https://token.uyaogui.com/wallet", got)
	}
}

func TestContractDualDomainDev(t *testing.T) {
	writeContract(t, `{
  "version": 1,
  "env": "dev",
  "productName": "友药柜画布",
  "shortName": "友药柜画布",
  "appId": "cn.uyaogui.canvas",
  "protocolScheme": "uyaogui-canvas",
  "artifactPrefix": "UyaoguiCanvas",
  "dataDirName": "UyaoguiCanvas",
  "runtimeDirName": ".uyaogui-canvas",
  "utokenBaseUrl": "https://token.uyaogui.com",
  "authBaseUrl": "http://192.168.110.152:3000",
  "apiBaseUrl": "https://token.uyaogui.com",
  "insecure": true,
  "utokenOnly": true,
  "hideUpstreamLinks": true
}`)

	if got := AuthBaseURL(); got != "http://192.168.110.152:3000" {
		t.Fatalf("AuthBaseURL = %q, want http://192.168.110.152:3000", got)
	}
	if got := APIBaseURL(); got != "https://token.uyaogui.com" {
		t.Fatalf("APIBaseURL = %q, want https://token.uyaogui.com", got)
	}
}

// 旧契约只有 utokenBaseUrl 时，两个访问器都必须回退到它，行为与拆分前一致。
func TestContractLegacyFallback(t *testing.T) {
	writeContract(t, `{
  "version": 1,
  "env": "dev",
  "productName": "Canvas",
  "shortName": "Canvas",
  "appId": "com.example.canvas",
  "protocolScheme": "example-canvas",
  "artifactPrefix": "Canvas",
  "dataDirName": "Canvas",
  "runtimeDirName": ".canvas",
  "utokenBaseUrl": "http://192.168.110.152:3000/",
  "insecure": true,
  "utokenOnly": true,
  "hideUpstreamLinks": true
}`)

	if got := AuthBaseURL(); got != "http://192.168.110.152:3000" {
		t.Fatalf("AuthBaseURL = %q, want legacy fallback http://192.168.110.152:3000", got)
	}
	if got := APIBaseURL(); got != "http://192.168.110.152:3000" {
		t.Fatalf("APIBaseURL = %q, want legacy fallback http://192.168.110.152:3000", got)
	}
}

// 登录服务回包即使带 base_url（指向登录域名），业务请求也必须落在 apiBaseUrl。
func TestLoginResponseBaseURLCannotOverrideAPIBase(t *testing.T) {
	var (
		authAuthorize atomic.Int32
		authToken     atomic.Int32
		authOther     atomic.Int32
		apiSession    atomic.Int32
		apiBalance    atomic.Int32
	)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/session":
			apiSession.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", Path: "/"})
			writeJSON(w, http.StatusOK, map[string]any{"success": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/desktop-auth/balance":
			apiBalance.Add(1)
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    map[string]any{"wallet_balance": 1.5, "wallet_quota": 750000},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/modelsinfo":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    []map[string]any{{"id": "model-a", "object": "model"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/pricing":
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "group_ratio": map[string]float64{"default": 1}})
		default:
			http.Error(w, "api: unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/desktop-auth/authorize":
			authAuthorize.Add(1)
			q := r.URL.Query()
			redir := q.Get("redirect_uri") + "?code=auth-code-1&state=" + url.QueryEscape(q.Get("state"))
			http.Redirect(w, r, redir, http.StatusFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/token":
			authToken.Add(1)
			// 故意回一个指向登录域名的 base_url，验证桥接层不采信。
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token":     "dt-token",
				"language_api_key": "sk-lang",
				"base_url":         authSrvURLPlaceholder,
				"user":             map[string]any{"id": 7, "username": "u", "display_name": "U", "group": "default"},
			})
		default:
			authOther.Add(1)
			http.Error(w, "auth: unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer authSrv.Close()

	dir := t.TempDir()
	cfg := filepath.Join(dir, RuntimeFileName)
	body := `{"version":1,"env":"dev","productName":"友药柜画布","shortName":"友药柜画布","appId":"cn.uyaogui.canvas","protocolScheme":"uyaogui-canvas","artifactPrefix":"UyaoguiCanvas","dataDirName":"UyaoguiCanvas","runtimeDirName":".uyaogui-canvas","utokenBaseUrl":"` + apiSrv.URL + `","authBaseUrl":"` + authSrv.URL + `","apiBaseUrl":"` + apiSrv.URL + `","insecure":true,"utokenOnly":true,"hideUpstreamLinks":true}`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(RuntimeConfigEnv, cfg)
	ResetForTest()
	t.Cleanup(ResetForTest)

	b, err := StartBridge(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	// 1. 设备码：拿到 32 位 state
	resp, err := http.Post(b.Origin()+"/api/oauth/device/code", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var device struct {
		VerificationURIComplete string `json:"verification_uri_complete"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&device)
	_ = resp.Body.Close()
	state := ""
	if parsed, err := url.Parse(device.VerificationURIComplete); err == nil {
		state = parsed.Query().Get("state")
	}
	if state == "" {
		t.Fatalf("device code missing state: %q", device.VerificationURIComplete)
	}

	// 2. 浏览器授权页必须跳登录域名
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	authResp, err := noRedirect.Get(b.Origin() + "/desktop-auth?state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	location := authResp.Header.Get("Location")
	_ = authResp.Body.Close()
	if !strings.HasPrefix(location, authSrv.URL+"/api/desktop-auth/authorize") {
		t.Fatalf("authorize redirect = %q, want prefix %q", location, authSrv.URL)
	}

	// 3. 回调换票（登录域名），随后换会话与余额必须打到业务域名
	callback := b.Origin() + "/desktop-auth/callback?code=auth-code-1&state=" + url.QueryEscape(state)
	cbResp, err := http.Get(callback)
	if err != nil {
		t.Fatal(err)
	}
	_ = cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d, want 200", cbResp.StatusCode)
	}

	// 浏览器授权页由浏览器打开，桥接只负责换票：这里断言换票走登录域名。
	if authAuthorize.Load() != 0 {
		t.Fatalf("bridge must not fetch the authorize page itself, got %d call(s)", authAuthorize.Load())
	}
	if authToken.Load() != 1 {
		t.Fatalf("auth token exchange calls = %d, want 1", authToken.Load())
	}
	if authOther.Load() != 0 {
		t.Fatalf("login domain received %d business call(s), want 0", authOther.Load())
	}
	if apiSession.Load() == 0 {
		t.Fatal("session exchange did not hit apiBaseUrl")
	}
	if apiBalance.Load() == 0 {
		t.Fatal("balance did not hit apiBaseUrl")
	}

	// 4. 模型目录同样锁定业务域名
	if _, err := b.catalog.refresh(context.Background()); err != nil {
		t.Fatalf("catalog refresh: %v", err)
	}
	if got := b.apiURL("/v1/modelsinfo"); !strings.HasPrefix(got, apiSrv.URL) {
		t.Fatalf("apiURL = %q, want prefix %q", got, apiSrv.URL)
	}
	if got := b.authURL("/api/desktop-auth/token"); !strings.HasPrefix(got, authSrv.URL) {
		t.Fatalf("authURL = %q, want prefix %q", got, authSrv.URL)
	}
}

// authSrvURLPlaceholder 在 handler 里无法直接引用 authSrv（先有鸡还是先有蛋），
// 回包里的 base_url 只要是个非业务域名即可，这里用一个固定的登录域名形态。
const authSrvURLPlaceholder = "https://canvas.uyaogui.com/v1"
