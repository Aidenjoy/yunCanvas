package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 这些测试锁的是「桌面端 media-v1 信封 ↔ utoken 统一视频协议」的跨层契约：
// 任何一侧字段改名/漏写都会让用户选的参数静默失效，而不是报错。

func decodeUpstreamBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	return body
}

func mediaRef(kind, role, url string) mediaSubmitReference {
	return mediaSubmitReference{Kind: kind, Role: role, URL: url}
}

func TestBuildMediaUpstreamBodyMapsFrameRolesToMode(t *testing.T) {
	cases := []struct {
		name       string
		refs       []mediaSubmitReference
		wantMode   any
		wantImages []any
	}{
		{
			name: "first_and_last",
			refs: []mediaSubmitReference{
				mediaRef("image", "reference", "https://cdn/ref.png"),
				mediaRef("image", "first_frame", "https://cdn/first.png"),
				mediaRef("image", "last_frame", "https://cdn/last.png"),
			},
			wantMode:   "first_last_frame",
			wantImages: []any{"https://cdn/first.png", "https://cdn/last.png", "https://cdn/ref.png"},
		},
		{
			name:       "first_only",
			refs:       []mediaSubmitReference{mediaRef("image", "first_frame", "https://cdn/first.png")},
			wantMode:   "first_frame",
			wantImages: []any{"https://cdn/first.png"},
		},
		{
			name:       "reference_only_keeps_reference_semantics",
			refs:       []mediaSubmitReference{mediaRef("image", "reference", "https://cdn/ref.png")},
			wantMode:   nil,
			wantImages: []any{"https://cdn/ref.png"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
				TaskRef:   "ref",
				MediaType: "video",
				Model:     "doubao-seedance-1-0-pro",
				Input: struct {
					Prompt     string                 `json:"prompt"`
					References []mediaSubmitReference `json:"references"`
				}{Prompt: "p", References: tc.refs},
			})
			if path != "/v1/videos" {
				t.Fatalf("path = %q, want /v1/videos", path)
			}
			metadata, _ := body["metadata"].(map[string]any)
			if metadata == nil {
				t.Fatalf("video body 必须带 metadata: %v", body)
			}
			if got := metadata["mode"]; got != tc.wantMode {
				t.Fatalf("metadata.mode = %v, want %v", got, tc.wantMode)
			}
			images, _ := body["images"].([]string)
			if len(images) != len(tc.wantImages) {
				t.Fatalf("images = %v, want %v", images, tc.wantImages)
			}
			for i, want := range tc.wantImages {
				if images[i] != want {
					t.Fatalf("images[%d] = %q, want %q", i, images[i], want)
				}
			}
			if body["image"] != images[0] {
				t.Fatalf("image = %v, want images[0] %q", body["image"], images[0])
			}
		})
	}
}

func TestBuildMediaUpstreamBodyRoutesMaskToImageEdits(t *testing.T) {
	path, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		TaskRef:   "ref",
		MediaType: "image",
		Model:     "doubao-seedream-5-0",
		Operation: "edit",
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "p", References: []mediaSubmitReference{
			mediaRef("image", "reference", "https://cdn/base.png"),
			mediaRef("image", "mask", "https://cdn/mask.png"),
		}},
	})
	if path != "/v1/images/edits" {
		t.Fatalf("path = %q, want /v1/images/edits", path)
	}
	if body["mask"] != "https://cdn/mask.png" {
		t.Fatalf("mask = %v, want 蒙版地址", body["mask"])
	}
	if body["image"] != "https://cdn/base.png" {
		t.Fatalf("image = %v, want 参考图地址", body["image"])
	}
	if _, ok := body["images"]; ok {
		t.Fatalf("单张参考图不应额外写 images: %v", body["images"])
	}

	// 没有蒙版时保持原链路，不把普通图生图改成 edits。
	plainPath, _, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		MediaType: "image",
		Model:     "doubao-seedream-5-0",
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "p", References: []mediaSubmitReference{mediaRef("image", "reference", "https://cdn/base.png")}},
	})
	if plainPath != "/v1/images/generations" {
		t.Fatalf("plain path = %q, want /v1/images/generations", plainPath)
	}
}

func TestBuildMediaUpstreamBodyMirrorsOptionsIntoMetadata(t *testing.T) {
	_, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		MediaType: "video",
		Model:     "doubao-seedance-1-0-pro",
		Options: map[string]any{
			"resolution":        "1080P",
			"aspect_ratio":      "16:9",
			"generate_audio":    true,
			"return_last_frame": true,
			"seed":              float64(42),
			"draft":             true,
			"seconds":           float64(8),
		},
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "p"},
	})

	// 顶层字段：utoken 选路 / 4K 校验 / 计费读这里。
	if body["resolution"] != "1080p" {
		t.Fatalf("top-level resolution = %v, want 1080p（归一化小写）", body["resolution"])
	}
	if body["aspect_ratio"] != "16:9" {
		t.Fatalf("top-level aspect_ratio = %v", body["aspect_ratio"])
	}
	if body["size"] != "1280x720" {
		t.Fatalf("size = %v, want 由 aspect_ratio 推导的 1280x720（kling 只认 size）", body["size"])
	}

	metadata, _ := body["metadata"].(map[string]any)
	if metadata == nil {
		t.Fatalf("缺少 metadata")
	}
	for _, key := range []string{"resolution", "aspect_ratio", "ratio", "generate_audio", "return_last_frame", "seed", "draft"} {
		if _, ok := metadata[key]; !ok {
			t.Fatalf("metadata 缺少 %s（上游请求体只从 metadata 取参数）: %v", key, metadata)
		}
	}
	if metadata["resolution"] != "1080p" || metadata["ratio"] != "16:9" {
		t.Fatalf("metadata 分辨率/画幅不对: %v", metadata)
	}
	params, _ := metadata["parameters"].(map[string]any)
	if params == nil || params["ratio"] != "16:9" {
		t.Fatalf("ali wan3 只读 parameters.ratio，got %v", metadata["parameters"])
	}
}

func TestBuildMediaUpstreamBodySendsBothSecondsAndDuration(t *testing.T) {
	_, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		MediaType: "video",
		Model:     "kling-video-v3",
		Options:   map[string]any{"seconds": float64(10)},
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "p"},
	})
	if body["seconds"] != "10" {
		t.Fatalf("seconds = %v, want 字符串 \"10\"（doubao 读 seconds）", body["seconds"])
	}
	if body["duration"] != 10 {
		t.Fatalf("duration = %v, want 10（kling/vidu/hailuo/jimeng/ali 读 duration）", body["duration"])
	}
	metadata, _ := body["metadata"].(map[string]any)
	if metadata["duration"] != 10 {
		t.Fatalf("metadata.duration = %v, want 10", metadata["duration"])
	}
}

func TestBuildMediaUpstreamBodyDetects4K(t *testing.T) {
	cases := []struct {
		resolution string
		wantValue  string
		want4K     bool
	}{
		{"4K", "4k", true},
		{"2160p", "4k", true},
		{"3840x2160", "4k", true},
		{"1080p", "1080p", false},
	}
	for _, tc := range cases {
		_, body, is4K := buildMediaUpstreamBody(mediaSubmitRequest{
			MediaType: "video",
			Model:     "doubao-seedance-1-0-pro",
			Options:   map[string]any{"resolution": tc.resolution},
			Input: struct {
				Prompt     string                 `json:"prompt"`
				References []mediaSubmitReference `json:"references"`
			}{Prompt: "p"},
		})
		if body["resolution"] != tc.wantValue {
			t.Fatalf("%s: resolution = %v, want %v", tc.resolution, body["resolution"], tc.wantValue)
		}
		if is4K != tc.want4K {
			t.Fatalf("%s: is4K = %v, want %v", tc.resolution, is4K, tc.want4K)
		}
	}

	// 4K 与非 4K 必须解析成两把不同的视频 Key，否则会拿非 4K 令牌打 4K 请求被拒。
	_, _, normal4K, normalName := classifyKeySpec("/v1/videos", "doubao-seedance-1-0-pro", false)
	_, _, ultra4K, ultraName := classifyKeySpec("/v1/videos", "doubao-seedance-1-0-pro", true)
	if normal4K || !ultra4K {
		t.Fatalf("Key 规格未按 4K 区分: normal=%v ultra=%v", normal4K, ultra4K)
	}
	if normalName == ultraName {
		t.Fatalf("4K 与非 4K 复用了同一个 Key 名: %s", normalName)
	}
}

func TestMediaTaskQueryUsesBindingKeySpec(t *testing.T) {
	binding := mediaTaskBinding{Model: "doubao-seedance-1-0-pro", Resolution: "2160p"}
	model, is4K := binding.queryKeySpec()
	if model != "doubao-seedance-1-0-pro" || !is4K {
		t.Fatalf("queryKeySpec = (%q, %v), want (模型, true)", model, is4K)
	}
	if specModel, _, spec4K, _ := classifyKeySpec("/v1/videos/", model, is4K); specModel != "video" || !spec4K {
		t.Fatalf("查询未落到视频 Key 规格: keyType=%q is4K=%v", specModel, spec4K)
	}
}

func TestMediaSubmitExplicitRateLimitBecomesDefiniteRejection(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"insufficient_quota","message":"账户额度不足，请充值"}}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"ref-429","media_type":"image","model":"doubao-seedream-5-0","input":{"prompt":"p"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)

	// 4xx 里只有 429 会被桌面端当成"可能已受理"，所以桥必须收敛成 400。
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Error.Code != "insufficient_quota" || resp.Error.Message != "账户额度不足，请充值" {
		t.Fatalf("上游原因未透传: %+v", resp.Error)
	}
}

func TestMediaSubmitAuthFailureKeepsStatusWithEnvelope(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte("insufficient quota"))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"ref-402","media_type":"image","model":"m","input":{"prompt":"p"}}`))
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)

	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("status = %d, want 402", rec.Code)
	}
	var resp struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("纯文本上游错误必须被包成 JSON 信封: %s", rec.Body.String())
	}
	if resp.Error.Code != "insufficient_quota" || resp.Error.Message == "" {
		t.Fatalf("unexpected envelope: %+v", resp.Error)
	}
}

func TestMediaTaskQueryAuthErrorsBecomeTerminalFailure(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden} {
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"code":"denied","message":"no"}}`))
		}))
		b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
		_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref", UpstreamTaskID: "vid", MediaType: "video"})

		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref?media_type=video", nil)
		qReq.SetPathValue("task_ref", "ref")
		qRec := httptest.NewRecorder()
		b.handleMediaTaskQuery(qRec, qReq)
		utoken.Close()

		if qRec.Code != http.StatusOK {
			t.Fatalf("%d: status = %d, want 200", status, qRec.Code)
		}
		var resp map[string]any
		if err := json.Unmarshal(qRec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%d: unmarshal: %v", status, err)
		}
		if resp["status"] != "failed" {
			t.Fatalf("%d: status = %v, want failed", status, resp["status"])
		}
		errObj, _ := resp["error"].(map[string]any)
		if errObj == nil || errObj["message"] != "no" {
			t.Fatalf("%d: 上游原因未透传: %+v", status, resp["error"])
		}
	}
}

func TestMediaTaskQueryTransientFaultsNeedConsecutiveThreshold(t *testing.T) {
	var calls int
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls <= mediaQueryFaultThreshold-1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"upstream_error","message":"bad gateway"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"vid","status":"completed","metadata":{"url":"https://cdn/out.mp4"}}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref", UpstreamTaskID: "vid", MediaType: "video"})

	// 前 7 次 502 不能误杀：偶发抖动必须继续轮询。
	for i := 0; i < mediaQueryFaultThreshold-1; i++ {
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref?media_type=video", nil)
		qReq.SetPathValue("task_ref", "ref")
		qRec := httptest.NewRecorder()
		b.handleMediaTaskQuery(qRec, qReq)
		if qRec.Code != http.StatusBadGateway {
			t.Fatalf("poll %d status = %d, want 502 透传（继续轮询）", i+1, qRec.Code)
		}
	}

	// 成功一次后计数清零。
	qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref?media_type=video", nil)
	qReq.SetPathValue("task_ref", "ref")
	qRec := httptest.NewRecorder()
	b.handleMediaTaskQuery(qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("recovery status = %d, body = %s", qRec.Code, qRec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(qRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["status"] != "completed" {
		t.Fatalf("status = %v, want completed", resp["status"])
	}
}

func TestMediaTaskQueryConvergesAfterPersistentFaults(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = w.Write([]byte(`{"error":{"code":"timeout","message":"upstream timeout"}}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref", UpstreamTaskID: "vid", MediaType: "video"})

	for i := 0; i < mediaQueryFaultThreshold; i++ {
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref?media_type=video", nil)
		qReq.SetPathValue("task_ref", "ref")
		qRec := httptest.NewRecorder()
		b.handleMediaTaskQuery(qRec, qReq)
		if i < mediaQueryFaultThreshold-1 {
			if qRec.Code != http.StatusGatewayTimeout {
				t.Fatalf("poll %d status = %d, want 504", i+1, qRec.Code)
			}
			continue
		}
		if qRec.Code != http.StatusOK {
			t.Fatalf("threshold poll status = %d, want 200 failed", qRec.Code)
		}
		var resp map[string]any
		if err := json.Unmarshal(qRec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp["status"] != "failed" {
			t.Fatalf("status = %v, want failed", resp["status"])
		}
	}
}

func TestUploadHTTPClientUsesLongTimeout(t *testing.T) {
	b := newTestBridge(t, "http://127.0.0.1:1", nil)
	if got := b.uploadHTTPClient().Timeout; got < mediaUploadTimeout {
		t.Fatalf("upload timeout = %v, want >= %v（大文件上传不能按 30s 会话超时算）", got, mediaUploadTimeout)
	}
	if got := b.mediaHTTPClient().Timeout; got < 240*time.Second {
		t.Fatalf("media timeout = %v, want >= 240s（需小于桌面端 5 分钟总超时）", got)
	}
}

// bridgeCatalogFixturePath 是跨层契约样本：桥接层产出的 /v1/models 响应，
// 由 beeftv 包的测试消费，确保「桥写出去的字段」与「目录侧读进来的字段」一致。
const bridgeCatalogFixturePath = "testdata/models-wan3-video.json"

func buildBridgeCatalogFixturePayload(t *testing.T) []byte {
	t.Helper()
	overrides := map[string]map[string]any{
		"wan3.0-video": {
			"videoCapabilitiesVersion": "yuncanvas-catalog-v1",
			"videoCapabilities": map[string]any{
				"references": map[string]any{
					"promptMaxChars": 0, "minImages": 0, "maxImages": 2, "maxImageBytes": 10485760,
					"maxVideos": 0, "maxVideoBytes": 0, "maxVideoDurationSeconds": 0,
					"maxAudios": 0, "maxAudioBytes": 0, "maxAudioDurationSeconds": 0,
				},
				"duration":          map[string]any{"selection": "range", "min": 2, "max": 30, "step": 1, "default": 5},
				"ratios":            []string{"16:9", "9:16", "1:1"},
				"defaultRatio":      "16:9",
				"resolutions":       []string{"480p", "720p", "1080p"},
				"defaultResolution": "720p",
				"generateAudio":     map[string]any{"supported": false, "default": false},
				"watermark":         map[string]any{"supported": true, "default": false},
				"operations":        []string{"text_to_video", "image_to_video"},
				"defaultOperation":  "text_to_video",
			},
		},
	}
	item := buildBridgeCatalogItem(bridgeCatalogModel{ID: "wan3.0-video", Object: "model"}, nil, overrides)
	payload, err := json.MarshalIndent(map[string]any{"object": "list", "data": []any{item}}, "", "  ")
	if err != nil {
		t.Fatalf("marshal catalog fixture: %v", err)
	}
	return append(payload, '\n')
}

func TestBridgeCatalogPayloadMatchesCrossLayerFixture(t *testing.T) {
	payload := buildBridgeCatalogFixturePayload(t)
	if os.Getenv("YUNCANVAS_UPDATE_CATALOG_FIXTURE") == "1" {
		if err := os.MkdirAll(filepath.Dir(bridgeCatalogFixturePath), 0o755); err != nil {
			t.Fatalf("mkdir fixture dir: %v", err)
		}
		if err := os.WriteFile(bridgeCatalogFixturePath, payload, 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		t.Logf("updated %s", bridgeCatalogFixturePath)
	}
	want, err := os.ReadFile(bridgeCatalogFixturePath)
	if err != nil {
		t.Fatalf("read fixture (首次生成请设置 YUNCANVAS_UPDATE_CATALOG_FIXTURE=1): %v", err)
	}
	var gotObj, wantObj any
	if err := json.Unmarshal(payload, &gotObj); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if err := json.Unmarshal(want, &wantObj); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	gotJSON, _ := json.Marshal(gotObj)
	wantJSON, _ := json.Marshal(wantObj)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("桥接层产出的目录条目与跨层样本不一致（消费方契约已变，确认后设置 YUNCANVAS_UPDATE_CATALOG_FIXTURE=1 更新）:\n got: %s\nwant: %s", gotJSON, wantJSON)
	}
}
