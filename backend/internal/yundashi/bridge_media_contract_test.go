package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
				Model:     "kling-v2",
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
		Model:     "kling-v2",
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

	// 4K 与非 4K 标记必须保持区分。
	if !isVideoRequestPath("/v1/videos") {
		t.Fatalf("expected /v1/videos to be recognized as video path")
	}
}

func TestMediaTaskQueryUsesBindingKeySpec(t *testing.T) {
	binding := mediaTaskBinding{Model: "doubao-seedance-1-0-pro", Resolution: "2160p"}
	model, is4K := binding.queryKeySpec()
	if model != "doubao-seedance-1-0-pro" || !is4K {
		t.Fatalf("queryKeySpec = (%q, %v), want (模型, true)", model, is4K)
	}
	if !isVideoRequestPath("/v1/videos/") {
		t.Fatalf("查询路径未被识别为视频路径")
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
	if resp.Error.Code != "insufficient_points" || resp.Error.Message == "" {
		t.Fatalf("unexpected envelope: %+v", resp.Error)
	}
}

func TestMediaSubmitPointsErrorsFailFastWithoutRetry(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantCode    string
		wantMessage string
	}{
		{
			name:        "402 insufficient_points",
			status:      http.StatusPaymentRequired,
			body:        `{"error":{"code":"insufficient_points","message":"可用积分不足"}}`,
			wantCode:    "insufficient_points",
			wantMessage: "可用积分不足，请先获取积分",
		},
		{
			name:        "422 PRICE_UNAVAILABLE",
			status:      http.StatusUnprocessableEntity,
			body:        `{"error":{"code":"PRICE_UNAVAILABLE","message":"model price unavailable"}}`,
			wantCode:    "price_unavailable",
			wantMessage: "当前模型或规格暂未配置积分定价，请切换其他模型或稍后重试",
		},
		{
			name:        "422 RULE_PENDING",
			status:      http.StatusUnprocessableEntity,
			body:        `{"error":{"code":"RULE_PENDING","message":"rule pending"}}`,
			wantCode:    "rule_pending",
			wantMessage: "当前模型积分规则尚未生效，请稍后重试",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer utoken.Close()

			b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
			req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
				`{"task_ref":"ref-points-err","media_type":"image","model":"m","input":{"prompt":"p"}}`))
			rec := httptest.NewRecorder()
			b.handleMediaTaskSubmit(rec, req)

			if calls != 1 {
				t.Fatalf("upstream calls = %d, want 1 (0 retries)", calls)
			}
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.status, rec.Body.String())
			}
			var resp struct {
				Error struct {
					Code        string `json:"code"`
					Message     string `json:"message"`
					UserMessage string `json:"user_message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response: %v (%s)", err, rec.Body.String())
			}
			if resp.Error.Code != tc.wantCode || resp.Error.Message != tc.wantMessage {
				t.Fatalf("got error=%+v, want code=%q msg=%q", resp.Error, tc.wantCode, tc.wantMessage)
			}
		})
	}
}

// 查询时上游 401/403 只代表鉴权链路暂时失效，不能把已付费的在途任务判死；
// 402（余额不足）仍是可操作的确定结论。
func TestMediaTaskQueryAuthErrorsAreRetryableNotPermanentFailure(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"code":"denied","message":"no"}}`))
		}))
		b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
		_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref", UpstreamTaskID: "vid", MediaType: "video"})

		// 阈值以内：可重试错误，不缓存终态。
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref?media_type=video", nil)
		qReq.SetPathValue("task_ref", "ref")
		qRec := httptest.NewRecorder()
		b.handleMediaTaskQuery(qRec, qReq)
		if qRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%d: 首次查询 status = %d, want 503（可重试）", status, qRec.Code)
		}
		var retry struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(qRec.Body.Bytes(), &retry); err != nil {
			t.Fatalf("%d: unmarshal retry: %v", status, err)
		}
		if retry.Error.Code != "upstream_auth_unavailable" {
			t.Fatalf("%d: error.code = %q, want upstream_auth_unavailable", status, retry.Error.Code)
		}
		if _, found := b.lookupMediaResult("ref", true); found {
			t.Fatalf("%d: 可重试鉴权失败不得写入终态缓存", status)
		}

		// 连续超过阈值：收敛成「结论未知」，而不是「确定失败」。
		for i := 1; i < mediaQueryFaultThreshold; i++ {
			qRec = httptest.NewRecorder()
			qReq = httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref?media_type=video", nil)
			qReq.SetPathValue("task_ref", "ref")
			b.handleMediaTaskQuery(qRec, qReq)
		}
		utoken.Close()
		if qRec.Code != http.StatusOK {
			t.Fatalf("%d: 阈值查询 status = %d, want 200", status, qRec.Code)
		}
		var resp map[string]any
		if err := json.Unmarshal(qRec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%d: unmarshal: %v", status, err)
		}
		if resp["status"] != "failed" {
			t.Fatalf("%d: status = %v, want failed", status, resp["status"])
		}
		errObj, _ := resp["error"].(map[string]any)
		if errObj == nil || errObj["code"] != "media_result_unknown" {
			t.Fatalf("%d: 收敛码必须是 media_result_unknown: %+v", status, resp["error"])
		}
		if _, exists := resp["usage_state"]; exists {
			t.Fatalf("%d: 结论未知不得写 usage_state: %+v", status, resp)
		}
	}

	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":{"code":"insufficient_quota","message":"no"}}`))
	}))
	defer utoken.Close()
	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref-402", UpstreamTaskID: "vid", MediaType: "video"})
	qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-402?media_type=video", nil)
	qReq.SetPathValue("task_ref", "ref-402")
	qRec := httptest.NewRecorder()
	b.handleMediaTaskQuery(qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("402 status = %d, want 200（余额不足是确定结论）", qRec.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(qRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal 402: %v", err)
	}
	if resp["status"] != "failed" || resp["usage_state"] != "failed" {
		t.Fatalf("402 resp = %+v, want failed/failed", resp)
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

// wan3 只接受 480P/720P/1080P：1:1 画幅过去会派生 size=1024x1024，
// utoken 在提交前就 400「wan3.0 仅支持 480P/720P/1080P 分辨率: 1024x1024」。
func TestBuildMediaUpstreamBodyDropsWan3PixelSize(t *testing.T) {
	for _, ratio := range []string{"1:1", "16:9", "9:16"} {
		_, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
			MediaType: "video",
			Model:     "wan3.0-video",
			Options:   map[string]any{"aspect_ratio": ratio, "resolution": "720p"},
			Input: struct {
				Prompt     string                 `json:"prompt"`
				References []mediaSubmitReference `json:"references"`
			}{Prompt: "p"},
		})
		if _, exists := body["size"]; exists {
			t.Fatalf("%s: wan3 不能带像素尺寸，got size=%v", ratio, body["size"])
		}
		params, _ := body["parameters"].(map[string]any)
		if params == nil || params["resolution"] != "720P" {
			t.Fatalf("%s: wan3 分辨率必须落在 parameters.resolution，got %v", ratio, body["parameters"])
		}
		if params["ratio"] != ratio {
			t.Fatalf("%s: parameters.ratio = %v", ratio, params["ratio"])
		}
	}
}

func TestBuildMediaUpstreamBodyNormalizesWan3Resolution(t *testing.T) {
	cases := []struct {
		name       string
		options    map[string]any
		wantTier   string
		wantTopRes string
	}{
		{"缺省兜底", map[string]any{"aspect_ratio": "16:9"}, "720P", "720P"},
		{"显式 1080p", map[string]any{"resolution": "1080p"}, "1080P", "1080P"},
		{"大写带 P", map[string]any{"resolution": "480P"}, "480P", "480P"},
		{"数字档", map[string]any{"resolution": "1080"}, "1080P", "1080P"},
		{"像素尺寸", map[string]any{"size": "1024x1024"}, "720P", "720P"},
		{"4K 降档", map[string]any{"resolution": "4k"}, "1080P", "1080P"},
	}
	for _, tc := range cases {
		_, body, is4K := buildMediaUpstreamBody(mediaSubmitRequest{
			MediaType: "video",
			Model:     "wan3.0-video",
			Options:   tc.options,
			Input: struct {
				Prompt     string                 `json:"prompt"`
				References []mediaSubmitReference `json:"references"`
			}{Prompt: "p"},
		})
		if is4K {
			t.Fatalf("%s: wan3 不应走 4K Key 规格", tc.name)
		}
		if _, exists := body["size"]; exists {
			t.Fatalf("%s: wan3 不能带 size, got %v", tc.name, body["size"])
		}
		params, _ := body["parameters"].(map[string]any)
		if params == nil || params["resolution"] != tc.wantTier {
			t.Fatalf("%s: parameters.resolution = %v, want %v", tc.name, body["parameters"], tc.wantTier)
		}
	}
}

// 非 wan3 渠道保持原口径：kling/hailuo 等仍按画幅反推像素尺寸。
func TestBuildMediaUpstreamBodyKeepsDerivedSizeForNonWan3(t *testing.T) {
	_, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		MediaType: "video",
		Model:     "kling-video-v3",
		Options:   map[string]any{"aspect_ratio": "1:1"},
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "p"},
	})
	if body["size"] != "1024x1024" {
		t.Fatalf("kling 仍需要 size 反推画幅，got %v", body["size"])
	}
}

// 提交阶段被 4xx 拒掉后，补查必须回放原始原因，而不是「查不到这个编号的提交记录」。
func TestMediaSubmitRejectionIsReplayableOnQuery(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"unsupported_resolution","message":"wan3.0 仅支持 480P/720P/1080P 分辨率: 1024x1024"}}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	submit := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"ref-400","media_type":"video","model":"wan3.0-video","options":{"aspect_ratio":"1:1"},"input":{"prompt":"p"}}`))
	submit.Header.Set("Content-Type", "application/json")
	submitRec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(submitRec, submit)
	utoken.Close()

	if submitRec.Code != http.StatusBadRequest {
		t.Fatalf("submit status = %d, want 400", submitRec.Code)
	}

	query := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-400?media_type=video", nil)
	query.SetPathValue("task_ref", "ref-400")
	queryRec := httptest.NewRecorder()
	b.handleMediaTaskQuery(queryRec, query)

	if queryRec.Code != http.StatusBadRequest {
		t.Fatalf("query status = %d, want 400（回放提交时的确定性拒绝）", queryRec.Code)
	}
	if !strings.Contains(queryRec.Body.String(), "仅支持 480P/720P/1080P") {
		t.Fatalf("查询未回放真实原因: %s", queryRec.Body.String())
	}
}

// 5xx 不代表上游拒单，不能进终态缓存，否则同 task_ref 重发会被永久短路。
func TestMediaSubmitServerErrorIsNotCached(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"internal"}}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	submit := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"ref-500","media_type":"video","model":"wan3.0-video","input":{"prompt":"p"}}`))
	submit.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, submit)

	if _, ok := b.lookupMediaResult("ref-500", true); ok {
		t.Fatalf("5xx 不应写入 task_ref 终态缓存")
	}
}

// 升级后保留的旧画布节点会把图片尺寸当画幅带过来，wan3 必须归一成比例写法。
func TestBuildMediaUpstreamBodyNormalizesWan3PixelRatio(t *testing.T) {
	cases := []struct{ ratio, want string }{
		{"1024x1024", "1:1"},
		{"1792x1024", "16:9"},
		{"1024x1792", "9:16"},
		{"1360x1024", "4:3"},
		{"1024x768", "4:3"},
		{"1024x1360", "3:4"},
		{"1344x576", "21:9"},
		{"16:9", "16:9"},
		{"4:3", "4:3"},
		{"adaptive", "adaptive"},
	}
	for _, tc := range cases {
		_, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
			MediaType: "video",
			Model:     "wan3.0-video",
			Options:   map[string]any{"aspect_ratio": tc.ratio},
			Input: struct {
				Prompt     string                 `json:"prompt"`
				References []mediaSubmitReference `json:"references"`
			}{Prompt: "p"},
		})
		params, _ := body["parameters"].(map[string]any)
		if params == nil || params["ratio"] != tc.want {
			t.Fatalf("%s: parameters.ratio = %v, want %s", tc.ratio, body["parameters"], tc.want)
		}
	}
}

// 旧节点可能只带 ratio 键（桥接层把它当 aspect_ratio 的兜底），像素写法也要归一。
func TestBuildMediaUpstreamBodyNormalizesWan3LegacyRatioKey(t *testing.T) {
	_, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		MediaType: "video",
		Model:     "wan3.0-video",
		Options:   map[string]any{"ratio": "1024x1024"},
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "p"},
	})
	params, _ := body["parameters"].(map[string]any)
	if params == nil || params["ratio"] != "1:1" {
		t.Fatalf("parameters.ratio = %v, want 1:1", body["parameters"])
	}
}

// 绑定必须存提交时实际使用的档位：wan3 的 4K 会被降到 1080P，查询不能再去选 4K Key。
func TestMediaTaskBindingStoresNormalizedWan3Resolution(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"task-4k","status":"queued"}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	submit := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"ref-4k","media_type":"video","model":"wan3.0-video","options":{"resolution":"4k","aspect_ratio":"16:9"},"input":{"prompt":"p"}}`))
	submit.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, submit)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body = %s", rec.Code, rec.Body.String())
	}

	binding, ok := b.lookupMediaTaskBinding("ref-4k")
	if !ok {
		t.Fatalf("未保存任务绑定")
	}
	if binding.Resolution != "1080P" {
		t.Fatalf("binding.Resolution = %q, want 1080P（与提交时一致）", binding.Resolution)
	}
	if _, is4K := binding.queryKeySpec(); is4K {
		t.Fatalf("查询不应再按 4K Key 规格选路")
	}
}

// Ark 的图片参考图契约是 image 数组：单图保留字符串形态（向后兼容），多图必须整体
// 放进 image；另发一个 images 是无效字段，上游只读第一张。
func TestBuildMediaUpstreamBodySendsImageReferencesAsArkArray(t *testing.T) {
	input := func(refs []mediaSubmitReference) struct {
		Prompt     string                 `json:"prompt"`
		References []mediaSubmitReference `json:"references"`
	} {
		return struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "p", References: refs}
	}

	path, body, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		TaskRef:   "img-one",
		MediaType: "image",
		Model:     "doubao-seedream-5-0",
		Input:     input([]mediaSubmitReference{mediaRef("image", "reference", "https://cdn/a.png")}),
	})
	if path != "/v1/images/generations" {
		t.Fatalf("path = %q", path)
	}
	if body["image"] != "https://cdn/a.png" {
		t.Fatalf("单图必须保持字符串形态，got %#v", body["image"])
	}
	if _, exists := body["images"]; exists {
		t.Fatalf("单图不应额外写 images: %#v", body["images"])
	}
	if body["response_format"] != "url" {
		t.Fatalf("Ark 图片模型应显式要求 url 出图，got %#v", body["response_format"])
	}

	refs := make([]mediaSubmitReference, 0, 5)
	for _, u := range []string{"1", "2", "3", "4", "5"} {
		refs = append(refs, mediaRef("image", "reference", "https://cdn/"+u+".png"))
	}
	_, multi, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		TaskRef:   "img-five",
		MediaType: "image",
		Model:     "doubao-seedream-5-0",
		Input:     input(refs),
	})
	arr, ok := multi["image"].([]string)
	if !ok {
		t.Fatalf("多图时 image 必须是数组，got %#v", multi["image"])
	}
	if len(arr) != 5 {
		t.Fatalf("image 数组长度 = %d, want 5", len(arr))
	}
	if _, exists := multi["images"]; exists {
		t.Fatalf("多图不应再写无效的 images 字段: %#v", multi["images"])
	}
}

// response_format 只对确认支持它的火山 Ark 图片家族注入；gpt-image-* 走 OpenAI
// generations 端点，未知参数会被判成 400，edits 链路也不能带。
func TestBuildMediaUpstreamBodyScopesResponseFormatToArkImageModels(t *testing.T) {
	input := struct {
		Prompt     string                 `json:"prompt"`
		References []mediaSubmitReference `json:"references"`
	}{Prompt: "p", References: []mediaSubmitReference{mediaRef("image", "reference", "https://cdn/a.png")}}

	_, openai, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		MediaType: "image",
		Model:     "gpt-image-1",
		Input:     input,
	})
	if _, exists := openai["response_format"]; exists {
		t.Fatalf("gpt-image-* 不能带 response_format: %#v", openai["response_format"])
	}

	editPath, edit, _ := buildMediaUpstreamBody(mediaSubmitRequest{
		MediaType: "image",
		Model:     "doubao-seedream-5-0",
		Operation: "edit",
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "p", References: []mediaSubmitReference{
			mediaRef("image", "reference", "https://cdn/a.png"),
			mediaRef("image", "mask", "https://cdn/mask.png"),
		}},
	})
	if editPath != "/v1/images/edits" {
		t.Fatalf("edit path = %q", editPath)
	}
	if _, exists := edit["response_format"]; exists {
		t.Fatalf("edits 链路不能带 response_format: %#v", edit["response_format"])
	}
}

// task_ref 必须作为 Idempotency-Key 透传，utoken 侧才能识别「同一次提交的重发」。
func TestMediaSubmitForwardsTaskRefAsIdempotencyKey(t *testing.T) {
	var gotKey atomic.Value
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" {
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
		gotKey.Store(r.Header.Get("Idempotency-Key"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn/out.png"}]}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"ref-idem-1","media_type":"image","model":"doubao-seedream-5-0","input":{"prompt":"p"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if key, _ := gotKey.Load().(string); key != "ref-idem-1" {
		t.Fatalf("Idempotency-Key = %q, want ref-idem-1", key)
	}
}

func TestBuildSeedanceUpstreamSpecPassThrough(t *testing.T) {
	options := map[string]any{
		"resolution":        "720p",
		"aspect_ratio":      "16:9",
		"seconds":           float64(5),
		"generate_audio":    true,
		"watermark":         true,
		"return_last_frame": true,
		"draft":             true,
		"draft_task_id":     "cgt-draft-123",
		"service_tier":      "default",
		"seed":              float64(42),
	}
	spec, err := buildSeedanceUpstreamSpec(mediaSubmitRequest{
		MediaType: "video",
		Model:     "doubao-seedance-2.5",
		Options:   options,
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{Prompt: "test"},
	}, options)
	if err != nil {
		t.Fatalf("buildSeedanceUpstreamSpec error: %v", err)
	}
	for _, key := range []string{"generate_audio", "watermark", "return_last_frame", "draft", "draft_task_id", "service_tier", "seed"} {
		if _, ok := spec.Body[key]; !ok {
			t.Fatalf("seedance upstream body missing %q: %+v", key, spec.Body)
		}
	}
}

func TestExtractLastFrameURL(t *testing.T) {
	if got := extractLastFrameURL(map[string]any{
		"content": map[string]any{"last_frame_url": "https://cdn/content-last.png"},
	}); got != "https://cdn/content-last.png" {
		t.Fatalf("content.last_frame_url = %q", got)
	}
	if got := extractLastFrameURL(map[string]any{
		"last_frame_url": "https://cdn/top-last.png",
	}); got != "https://cdn/top-last.png" {
		t.Fatalf("top-level last_frame_url = %q", got)
	}
}

func TestHandleMediaTaskQueryIncludesLastFrameURLForManagedEnvelope(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "cgt-lastframe-1",
			"status": "succeeded",
			"content": {
				"video_url": "https://cdn/video.mp4",
				"last_frame_url": "https://cdn/last-frame.png"
			}
		}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	b.saveMediaTaskBinding(mediaTaskBinding{
		TaskRef:        "ref-lastframe-1",
		UpstreamTaskID: "cgt-lastframe-1",
		MediaType:      "video",
		Model:          "doubao-seedance-2.5",
		QueryPrefix:    "/api/v3/contents/generations/tasks/",
	})

	req := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-lastframe-1", nil)
	req.SetPathValue("task_ref", "ref-lastframe-1")
	rec := httptest.NewRecorder()
	b.handleMediaTaskQuery(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("query status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var parsed struct {
		LastFrameURL string         `json:"last_frame_url"`
		Metadata     map[string]any `json:"metadata"`
		Outputs      []struct {
			Kind     string         `json:"kind"`
			URL      string         `json:"url"`
			Metadata map[string]any `json:"metadata"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal query response: %v", err)
	}
	if parsed.LastFrameURL != "https://cdn/last-frame.png" {
		t.Fatalf("top-level last_frame_url = %q", parsed.LastFrameURL)
	}
	if got, _ := parsed.Metadata["last_frame_url"].(string); got != "https://cdn/last-frame.png" {
		t.Fatalf("metadata.last_frame_url = %q", got)
	}
	if len(parsed.Outputs) != 1 || parsed.Outputs[0].URL != "https://cdn/video.mp4" {
		t.Fatalf("outputs = %+v", parsed.Outputs)
	}
	if got, _ := parsed.Outputs[0].Metadata["last_frame_url"].(string); got != "https://cdn/last-frame.png" {
		t.Fatalf("outputs[0].metadata.last_frame_url = %q", got)
	}
}
