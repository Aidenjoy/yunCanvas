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

func TestInferBridgeCapabilityCoversOnlineModels(t *testing.T) {
	cases := []struct {
		id      string
		rawType string
		want    string
	}{
		// 上游 type 为空时全靠名称兜底，这几条是线上主力模型。
		{"hailuo-02", "", "video"},
		{"hailuo-2.3-fast", "", "video"},
		{"wan3.0-video", "", "video"},
		{"wan2.2-t2v-plus", "", "video"},
		{"doubao-seedance-2.0", "", "video"},
		{"doubao-seedance-2.0-pro", "", "video"},
		{"minimax-h3-max", "", "video"},
		{"kling-video-v3", "", "video"},
		{"doubao-seedream-5-0", "", "image"},
		{"hy-image-v3", "", "image"},
		{"midjourney-v8.2", "", "image"},
		// wanx 是图片系列，不能被 wan 前缀误判成视频。
		{"wanx-v1", "", "image"},
		{"gpt-image-1", "", "image"},
		// 音频/转写不能被 image/video 词汇误伤。
		{"gpt-4o-audio-preview", "", "audio"},
		{"doubao-tts-2.0", "", "audio"},
		{"whisper-1", "", "audio"},
		// 显式 type 优先于名称。
		{"doubao-seedance-2.0", "image", "image"},
		{"some-chat-model", "", "text"},
		{"claude-sonnet-4-5", "", "text"},
		{"", "", "text"},
	}
	for _, tc := range cases {
		if got := inferBridgeCapability(tc.id, tc.rawType); got != tc.want {
			t.Errorf("inferBridgeCapability(%q, %q) = %q, want %q", tc.id, tc.rawType, got, tc.want)
		}
	}
}

func TestBuildBridgeCatalogItemNormalizesModelType(t *testing.T) {
	item := buildBridgeCatalogItem(bridgeCatalogModel{
		ID:      "hailuo-02",
		Object:  "model",
		OwnedBy: "utoken",
	}, nil, nil)

	for _, key := range []string{"modelType", "model_type", "capability"} {
		if got := item[key]; got != "video" {
			t.Fatalf("%s = %v, want video（归一化结果必须写进 camelCase，前端只读 modelType）", key, got)
		}
	}
	endpoints, ok := item["supportedEndpointTypes"].([]string)
	if !ok || len(endpoints) != 1 || endpoints[0] != "openai-video" {
		t.Fatalf("supportedEndpointTypes = %v, want [openai-video]", item["supportedEndpointTypes"])
	}
	if _, ok := item["upstreamType"]; ok {
		t.Fatalf("上游 type 为空时不应写 upstreamType: %v", item["upstreamType"])
	}

	withType := buildBridgeCatalogItem(bridgeCatalogModel{ID: "m1", RawType: "text"}, nil, nil)
	if withType["modelType"] != "text" || withType["upstreamType"] != "text" {
		t.Fatalf("显式 type 应同时写入 modelType 与 upstreamType，got %v / %v", withType["modelType"], withType["upstreamType"])
	}
}

func TestBuildBridgeCatalogItemAppliesCapabilityOverrides(t *testing.T) {
	overrides := map[string]map[string]any{
		"doubao-seedance-2.0*": {
			"videoCapabilitiesVersion": "yuncanvas-catalog-v1",
			"videoCapabilities":        map[string]any{"resolutions": []string{"720p"}},
		},
		"exact-model": {
			"displayName": "精确覆盖",
		},
	}

	wildcard := buildBridgeCatalogItem(bridgeCatalogModel{ID: "doubao-seedance-2.0-pro"}, nil, overrides)
	if wildcard["videoCapabilitiesVersion"] != "yuncanvas-catalog-v1" {
		t.Fatalf("前缀覆盖未生效: %v", wildcard)
	}
	if wildcard["video_capabilities_version"] != "yuncanvas-catalog-v1" {
		t.Fatalf("覆盖表必须同时给出 snake_case 别名（前端直连目录只读 snake）: %v", wildcard)
	}
	if wildcard["video_capabilities"] == nil {
		t.Fatalf("video_capabilities 别名缺失: %v", wildcard)
	}
	if wildcard["modelType"] != "video" {
		t.Fatalf("覆盖表不应改写归一化能力，got %v", wildcard["modelType"])
	}

	exact := buildBridgeCatalogItem(bridgeCatalogModel{ID: "exact-model"}, nil, overrides)
	if exact["displayName"] != "精确覆盖" {
		t.Fatalf("精确覆盖未生效: %v", exact["displayName"])
	}

	// 最长前缀优先，短前缀不能抢走更长规则的覆盖。
	longest := capabilityOverrideFor("doubao-seedance-2.0-pro", map[string]map[string]any{
		"doubao-*":             {"displayName": "短"},
		"doubao-seedance-2.0*": {"displayName": "长"},
	})
	if longest["displayName"] != "长" {
		t.Fatalf("最长前缀规则未生效: %v", longest["displayName"])
	}

	if capabilityOverrideFor("hailuo-02", overrides) != nil {
		t.Fatal("不匹配的模型不应拿到覆盖项")
	}
}

func TestCapabilityOverrideCandidatesPrefersExecutableDir(t *testing.T) {
	exeDir := t.TempDir()
	repoDir := t.TempDir()
	exePath := filepath.Join(exeDir, capabilityOverrideFileName)
	repoPath := filepath.Join(repoDir, capabilityOverrideFileName)

	if err := os.WriteFile(exePath, []byte(`{"from-exe":{"displayName":"exe"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repoPath, []byte(`{"from-repo":{"displayName":"repo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// exeDir 优先：即使仓库兜底也在候选里，也只读 exeDir 那份。
	got := loadCapabilityOverridesFrom([]string{exePath, repoPath})
	if _, ok := got["from-exe"]; !ok {
		t.Fatalf("未优先加载 exeDir 覆盖表: %v", got)
	}

	// exeDir 那份是坏 JSON 时必须继续往下找仓库兜底，不能整体失效。
	if err := os.WriteFile(exePath, []byte(`{not-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	got = loadCapabilityOverridesFrom([]string{exePath, repoPath})
	if _, ok := got["from-repo"]; !ok {
		t.Fatalf("exeDir 坏 JSON 时未回退仓库兜底: %v", got)
	}

	if loadCapabilityOverridesFrom([]string{filepath.Join(exeDir, "missing.json")}) != nil {
		t.Fatal("没有任何可读候选时应返回 nil")
	}
}

func TestCapabilityOverrideCandidatesLayout(t *testing.T) {
	paths := capabilityOverrideCandidates()
	if len(paths) == 0 {
		t.Fatal("候选路径为空")
	}
	last := paths[len(paths)-1]
	if last != filepath.Join("yuncanvas-shell", "catalog", capabilityOverrideFileName) {
		t.Fatalf("仓库兜底必须是最后一项，got %q", last)
	}
	for _, p := range paths[:len(paths)-1] {
		if filepath.Base(p) != capabilityOverrideFileName {
			t.Fatalf("候选路径文件名不对: %q", p)
		}
	}
}

func TestCatalogRefreshCanvasEndpointAndFallback(t *testing.T) {
	t.Run("canvas endpoint succeeds", func(t *testing.T) {
		var seenPath, seenQuery, seenAuth string
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/v1/modelsinfo/canvas" {
				seenPath = r.URL.Path
				seenQuery = r.URL.RawQuery
				seenAuth = r.Header.Get("Authorization")
				_, _ = w.Write([]byte(`{"data":[{"id":"wan3.0-video","type":"video"}]}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer utoken.Close()

		b := newTestBridge(t, utoken.URL, &persistedSession{
			DesktopToken: "dt-test",
			UserID:       1,
			Username:     "test",
			APIKey:       "sk-lang-test",
		})
		res, err := (&catalogCache{bridge: b}).refresh(t.Context())
		if err != nil {
			t.Fatalf("refresh err = %v", err)
		}
		if seenPath != "/v1/modelsinfo/canvas" || seenQuery != "type=all" {
			t.Fatalf("unexpected request: %s?%s", seenPath, seenQuery)
		}
		if seenAuth != "Bearer sk-lang-test" {
			t.Fatalf("Authorization = %q, want Bearer sk-lang-test", seenAuth)
		}
		if !strings.Contains(string(res.raw), "wan3.0-video") {
			t.Fatalf("expected wan3.0-video in catalog, got %s", string(res.raw))
		}
	})

	t.Run("falls back to /v1/models on 404", func(t *testing.T) {
		var hitCanvas, hitFallback bool
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/modelsinfo/canvas":
				hitCanvas = true
				w.WriteHeader(http.StatusNotFound)
			case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
				hitFallback = true
				_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedance-2.0","type":"video"}]}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer utoken.Close()

		b := newTestBridge(t, utoken.URL, &persistedSession{
			DesktopToken: "dt-test",
			UserID:       1,
			Username:     "test",
			APIKey:       "sk-lang-test",
		})
		res, err := (&catalogCache{bridge: b}).refresh(t.Context())
		if err != nil {
			t.Fatalf("refresh err = %v", err)
		}
		if !hitCanvas || !hitFallback {
			t.Fatalf("hitCanvas=%v hitFallback=%v, want both true", hitCanvas, hitFallback)
		}
		if !strings.Contains(string(res.raw), "doubao-seedance-2.0") {
			t.Fatalf("expected doubao-seedance-2.0 in catalog, got %s", string(res.raw))
		}
	})
}

func TestCatalogRefreshMultiKeyIsolationMergeAndPartialMissing(t *testing.T) {
	t.Run("merges language image and video keys without duplicates", func(t *testing.T) {
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/v1/modelsinfo/canvas" {
				switch r.Header.Get("Authorization") {
				case "Bearer sk-lang":
					_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o","type":"text"},{"id":"shared-model","type":"text"}]}`))
				case "Bearer sk-img":
					_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedream-4.0","type":"image"},{"id":"shared-model","type":"image"}]}`))
				case "Bearer sk-vid":
					_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedance-2.0","type":"video"}]}`))
				default:
					w.WriteHeader(http.StatusUnauthorized)
				}
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer utoken.Close()

		b := newTestBridge(t, utoken.URL, &persistedSession{
			DesktopToken: "dt-test",
			APIKey:       "sk-lang",
		})
		res, err := (&catalogCache{bridge: b}).refresh(t.Context())
		if err != nil {
			t.Fatalf("refresh err = %v", err)
		}
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(res.raw, &parsed); err != nil {
			t.Fatalf("unmarshal catalog: %v", err)
		}
		counts := make(map[string]int)
		for _, item := range parsed.Data {
			counts[item.ID]++
		}
		for _, wantID := range []string{"gpt-4o", "shared-model"} {
			if counts[wantID] != 1 {
				t.Fatalf("model %s count = %d, want 1 (all=%v)", wantID, counts[wantID], counts)
			}
		}
	})

	t.Run("missing image or video key still returns remaining models", func(t *testing.T) {
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/v1/modelsinfo/canvas" {
				if r.Header.Get("Authorization") == "Bearer sk-lang-only" {
					_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o","type":"text"}]}`))
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer utoken.Close()

		b := newTestBridge(t, utoken.URL, &persistedSession{
			DesktopToken: "dt-test",
			APIKey:       "sk-lang-only",
		})
		res, err := (&catalogCache{bridge: b}).refresh(t.Context())
		if err != nil {
			t.Fatalf("refresh err = %v", err)
		}
		if !strings.Contains(string(res.raw), "gpt-4o") {
			t.Fatalf("expected gpt-4o in catalog, got %s", string(res.raw))
		}
	})
}

func TestCatalogRefreshDoesNotFallbackOn500(t *testing.T) {
	var hitCanvas, hitFallback bool
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/modelsinfo/canvas":
			hitCanvas = true
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			hitFallback = true
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o","type":"text"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-test",
		APIKey:       "sk-lang-test",
	})
	_, err := (&catalogCache{bridge: b}).refresh(t.Context())
	if err == nil {
		t.Fatalf("expected error on 500 without fallback, got nil")
	}
	if !hitCanvas || hitFallback {
		t.Fatalf("hitCanvas=%v hitFallback=%v, want hitCanvas=true hitFallback=false", hitCanvas, hitFallback)
	}
}

func TestBuildBridgeCatalogItemSeedance2NoServerOwnedOverride(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "yuncanvas-shell", "catalog", "model-capabilities.json"))
	if err != nil {
		t.Fatalf("read model-capabilities.json: %v", err)
	}
	var overrides map[string]map[string]any
	if err := json.Unmarshal(raw, &overrides); err != nil {
		t.Fatalf("unmarshal model-capabilities.json: %v", err)
	}
	for _, modelID := range []string{"doubao-seedance-2.5", "doubao-seedance-2.5-flash", "doubao-seedance-2.0"} {
		item := buildBridgeCatalogItem(bridgeCatalogModel{ID: modelID}, nil, overrides)
		if ver, _ := item["videoCapabilitiesVersion"].(string); strings.TrimSpace(ver) != "" {
			t.Fatalf("%s should not emit videoCapabilitiesVersion (would trigger serverOwned), got %q", modelID, ver)
		}
	}
}

func TestFetchCatalogModelsSkipsUnauthenticatedRequestAndRetriesAfter401(t *testing.T) {
	var hits int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/modelsinfo/canvas":
			atomic.AddInt32(&hits, 1)
			if r.Header.Get("Authorization") == "Bearer sk-fresh" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedance-2.5","type":"video"}]}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		case "/api/user/self", "/api/desktop/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":1,"username":"u","token":"sk-fresh","api_key":"sk-fresh"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer utoken.Close()

	// 1. No keys & no desktop token -> must NOT hit /v1/modelsinfo/canvas
	bNoAuth := newTestBridge(t, utoken.URL, &persistedSession{})
	if _, err := (&catalogCache{bridge: bNoAuth}).fetchCatalogModels(context.Background(), bNoAuth.session); err == nil {
		t.Fatalf("expected error when no api key is available")
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("expected 0 upstream hits without keys, got %d", got)
	}

	// 2. Stale key gets 401 -> returns error without falling back to /v1/models
	bStale := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-valid",
		APIKey:       "sk-stale",
	})
	if _, err := (&catalogCache{bridge: bStale}).fetchCatalogModels(context.Background(), bStale.session); err == nil {
		t.Fatalf("expected 401 error for stale key")
	}
	if got := atomic.LoadInt32(&hits); got == 0 {
		t.Fatalf("expected upstream hit for stale key, got 0")
	}
}

func TestBridgeCatalog401ReturnsAuthExpiredAndInvalidatesSession(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/modelsinfo/canvas":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-expired",
		APIKey:       "sk-expired",
		UserID:       1,
		Username:     "u",
	})
	b.catalog = newCatalogCache(b)

	// handleModels must return HTTP 401 with auth_expired (never 502)
	rec := httptest.NewRecorder()
	b.handleModels(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("handleModels status = %d, want 401 (body=%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal 401 body: %v", err)
	}
	if body.Error.Code != "auth_expired" || body.Error.Type != "authentication_error" {
		t.Fatalf("unexpected error body: %+v", body)
	}

	// Session must be invalidated so handleGetConnection returns 401 auth_expired
	if b.isAuthenticated() {
		t.Fatalf("expected session to be invalidated after upstream 401")
	}
	connRec := httptest.NewRecorder()
	b.handleGetConnection(connRec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil))
	if connRec.Code != http.StatusUnauthorized {
		t.Fatalf("handleGetConnection status = %d, want 401", connRec.Code)
	}
}

func TestStale401DoesNotInvalidateReloggedSession(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/modelsinfo/canvas":
			if r.Header.Get("Authorization") == "Bearer sk-new" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o","object":"model","type":"text"}]}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		case "/api/desktop-auth/balance":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":{"wallet_balance":10.0,"wallet_quota":5000000}}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer utoken.Close()

	oldSess := &persistedSession{
		DesktopToken: "dt-old",
		APIKey:       "sk-old",
		BridgeAPIKey: "sk-yundashi-old",
		UserID:       1,
		Username:     "u",
	}
	newSess := &persistedSession{
		DesktopToken: "dt-new",
		APIKey:       "sk-new",
		BridgeAPIKey: "sk-yundashi-new",
		UserID:       1,
		Username:     "u",
	}

	b := newTestBridge(t, utoken.URL, newSess)
	b.catalog = newCatalogCache(b)

	// Simulate an in-flight 401 from oldSess arriving after newSess was saved.
	b.invalidateExpiredSession(oldSess)

	if !b.isAuthenticated() {
		t.Fatalf("expected newSess to remain authenticated after stale oldSess invalidation")
	}
	connRec := httptest.NewRecorder()
	b.handleGetConnection(connRec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil))
	if connRec.Code != http.StatusOK {
		t.Fatalf("handleGetConnection status = %d, want 200 (body=%s)", connRec.Code, connRec.Body.String())
	}
}

func TestSessionWithNoModelKeysDoesNotTriggerAuthExpired(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/balance":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":{"wallet_balance":0.0,"wallet_quota":0}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "",
		BridgeAPIKey: "sk-yundashi-nokey",
		UserID:       2,
		Username:     "nokey-user",
	})
	b.catalog = newCatalogCache(b)

	connRec := httptest.NewRecorder()
	b.handleGetConnection(connRec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil))
	if connRec.Code != http.StatusOK {
		t.Fatalf("handleGetConnection status = %d, want 200 (body=%s)", connRec.Code, connRec.Body.String())
	}
	if !b.isAuthenticated() {
		t.Fatalf("expected session with no model keys to stay authenticated")
	}
}

func TestReloginAfter401ClearsCatalogAndRecovers(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"dt-fresh","api_key":"sk-fresh","user":{"id":7,"username":"tester","display_name":"Tester"}}`))
		case "/api/desktop-auth/session":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/api/desktop-auth/balance":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":{"wallet_balance":99.5,"wallet_quota":1000000}}`))
		case "/v1/modelsinfo/canvas":
			if r.Header.Get("Authorization") == "Bearer sk-fresh" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o","object":"model","type":"text"}]}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-expired",
		APIKey:       "sk-expired",
		BridgeAPIKey: "sk-yundashi-expired",
		UserID:       7,
		Username:     "tester",
	})
	b.catalog = newCatalogCache(b)
	b.pending = map[string]*pendingAuth{
		"dev-1": {DeviceCode: "dev-1", State: "st-relogin", CodeVerifier: "ver-1"},
	}

	// 1. Trigger 401 expiry
	mRec := httptest.NewRecorder()
	b.handleModels(mRec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if mRec.Code != http.StatusUnauthorized || b.isAuthenticated() {
		t.Fatalf("expected 401 and invalidated session, got status=%d auth=%v", mRec.Code, b.isAuthenticated())
	}

	// 2. Relogin via handleDesktopCallback
	cbRec := httptest.NewRecorder()
	b.handleDesktopCallback(cbRec, httptest.NewRequest(http.MethodGet, "/auth/callback?code=c1&state=st-relogin", nil))
	if cbRec.Code != http.StatusOK || !b.isAuthenticated() {
		t.Fatalf("relogin callback failed: status=%d auth=%v body=%s", cbRec.Code, b.isAuthenticated(), cbRec.Body.String())
	}

	// 3. Both handleGetConnection and handleModels must immediately return 200
	connRec := httptest.NewRecorder()
	b.handleGetConnection(connRec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil))
	if connRec.Code != http.StatusOK {
		t.Fatalf("handleGetConnection after relogin status = %d, want 200 (body=%s)", connRec.Code, connRec.Body.String())
	}
	mRec2 := httptest.NewRecorder()
	b.handleModels(mRec2, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if mRec2.Code != http.StatusOK {
		t.Fatalf("handleModels after relogin status = %d, want 200 (body=%s)", mRec2.Code, mRec2.Body.String())
	}
}

func TestCatalogRefreshDoesNotCallDeprecatedPricing(t *testing.T) {
	var pricingHits int
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/modelsinfo/canvas":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedream-5-5","object":"model","type":"image"}]}`))
		case "/api/pricing":
			pricingHits++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-pricing",
		APIKey:       "sk-pricing",
		BridgeAPIKey: "sk-yundashi-pricing",
		UserID:       8,
		Username:     "u8",
	})
	b.catalog = newCatalogCache(b)

	mRec := httptest.NewRecorder()
	b.handleModels(mRec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if mRec.Code != http.StatusOK {
		t.Fatalf("handleModels status = %d, want 200 (body=%s)", mRec.Code, mRec.Body.String())
	}
	if pricingHits != 0 {
		t.Fatalf("expected 0 hits to deprecated /api/pricing, got %d", pricingHits)
	}
}
