package yundashi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWanVideoProtocolSubmitAndAllStatuses(t *testing.T) {
	var seenAsyncHeader string
	var seenBody map[string]any
	var queryStatus atomic.Value
	queryStatus.Store("PENDING")

	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/token/":
			_, _ = w.Write([]byte(`{"success":true,"data":[{"id":1,"name":"yuncanvas-auto-vid-wan","key":"wan-secret"}]}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/token/1/key"):
			_, _ = w.Write([]byte(`{"success":true,"data":{"key":"sk-wan-key"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
			seenAsyncHeader = r.Header.Get("X-DashScope-Async")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &seenBody)
			_, _ = w.Write([]byte(`{"output":{"task_id":"wan-task-123","task_status":"PENDING"},"request_id":"req-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/wan-task-123":
			st := queryStatus.Load().(string)
			switch st {
			case "PENDING", "RUNNING":
				_, _ = w.Write([]byte(`{"output":{"task_id":"wan-task-123","task_status":"` + st + `"}}`))
			case "SUCCEEDED":
				_, _ = w.Write([]byte(`{"output":{"task_id":"wan-task-123","task_status":"SUCCEEDED","video_url":"https://cdn.example.com/wan.mp4"},"usage":{"duration":5,"video_count":1,"SR":480}}`))
			case "FAILED", "CANCELED", "UNKNOWN":
				_, _ = w.Write([]byte(`{"output":{"task_id":"wan-task-123","task_status":"` + st + `","code":"InvalidParameter","message":"bad wan param"}}`))
			}
		default:
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer utoken.Close()

	bridge := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})

	// 1. 文生视频：无 input.media
	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"wan-t2v-1",
		"media_type":"video",
		"model":"wan3.0-video",
		"input":{"prompt":"orange cat"},
		"options":{"resolution":"480p","ratio":"adaptive","duration":5}
	}`))
	subRec := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body = %s", subRec.Code, subRec.Body.String())
	}
	if seenAsyncHeader != "enable" {
		t.Fatalf("X-DashScope-Async = %q, want enable", seenAsyncHeader)
	}
	inputMap, _ := seenBody["input"].(map[string]any)
	if _, hasMedia := inputMap["media"]; hasMedia {
		t.Fatalf("text-to-video should omit input.media, got %v", inputMap["media"])
	}

	// 2. 状态流转：PENDING -> RUNNING -> SUCCEEDED
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"PENDING", "queued"},
		{"RUNNING", "in_progress"},
		{"SUCCEEDED", "completed"},
	} {
		queryStatus.Store(tc.raw)
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/wan-t2v-1", nil)
		qReq.SetPathValue("task_ref", "wan-t2v-1")
		qRec := httptest.NewRecorder()
		bridge.handleMediaTaskQuery(qRec, qReq)
		if qRec.Code != http.StatusOK {
			t.Fatalf("%s query status = %d", tc.raw, qRec.Code)
		}
		var out map[string]any
		_ = json.Unmarshal(qRec.Body.Bytes(), &out)
		if out["status"] != tc.want {
			t.Fatalf("%s mapped status = %v, want %s", tc.raw, out["status"], tc.want)
		}
		if tc.raw == "SUCCEEDED" {
			outputs, _ := out["outputs"].([]any)
			if len(outputs) != 1 || outputs[0].(map[string]any)["url"] != "https://cdn.example.com/wan.mp4" {
				t.Fatalf("unexpected outputs: %v", out["outputs"])
			}
			if out["usage"] == nil {
				t.Fatalf("expected usage in SUCCEEDED response")
			}
		}
	}

	// 3. 失败态：FAILED / CANCELED / UNKNOWN 均映射为 failed 并透传 code/message
	for i, st := range []string{"FAILED", "CANCELED", "UNKNOWN"} {
		ref := "wan-fail-" + st
		_ = bridge.saveMediaTaskBinding(mediaTaskBinding{
			TaskRef:        ref,
			UpstreamTaskID: "wan-task-123",
			MediaType:      "video",
			QueryPrefix:    "/api/v1/tasks/",
			Model:          "wan3.0-video",
		})
		queryStatus.Store(st)
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/"+ref, nil)
		qReq.SetPathValue("task_ref", ref)
		qRec := httptest.NewRecorder()
		bridge.handleMediaTaskQuery(qRec, qReq)
		var out map[string]any
		_ = json.Unmarshal(qRec.Body.Bytes(), &out)
		if out["status"] != "failed" {
			t.Fatalf("[%d] %s status = %v, want failed", i, st, out["status"])
		}
		errObj, _ := out["error"].(map[string]any)
		if errObj["code"] != "InvalidParameter" || errObj["message"] != "bad wan param" {
			t.Fatalf("[%d] %s error = %v, want code=InvalidParameter message=bad wan param", i, st, errObj)
		}
	}
}

func TestWanPayloadModesAndMutualExclusion(t *testing.T) {
	var upstreamCalled atomic.Bool
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer utoken.Close()

	bridge := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})

	// 混用首尾帧与参考素材：直接 400 拒绝，不发上游
	badReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"wan-mix-1",
		"media_type":"video",
		"model":"wan3.0-video",
		"input":{
			"prompt":"mix",
			"references":[
				{"kind":"image","role":"first_frame","url":"https://example.com/f.jpg"},
				{"kind":"video","role":"reference_video","url":"https://example.com/v.mp4"}
			]
		}
	}`))
	badRec := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("mixed media status = %d, want 400", badRec.Code)
	}
	if upstreamCalled.Load() {
		t.Fatalf("mixed media should not call upstream")
	}

	// 首帧 / 首尾帧 / 参考生成载荷验证
	specFirst, err := buildMediaUpstreamSpec(mediaSubmitRequest{
		MediaType: "video",
		Model:     "wan3.0-video",
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{
			Prompt:     "animate",
			References: []mediaSubmitReference{{Kind: "image", Role: "first_frame", URL: "https://example.com/1.jpg"}},
		},
	})
	if err != nil {
		t.Fatalf("first_frame err = %v", err)
	}
	mediaList := specFirst.Body["input"].(map[string]any)["media"].([]map[string]any)
	if len(mediaList) != 1 || mediaList[0]["type"] != "first_frame" {
		t.Fatalf("unexpected first_frame media: %v", mediaList)
	}

	specRef, err := buildMediaUpstreamSpec(mediaSubmitRequest{
		MediaType: "video",
		Model:     "wan3.0-video",
		Input: struct {
			Prompt     string                 `json:"prompt"`
			References []mediaSubmitReference `json:"references"`
		}{
			Prompt: "ref",
			References: []mediaSubmitReference{
				{Kind: "image", Role: "reference_image", URL: "https://example.com/r.jpg"},
				{Kind: "video", Role: "reference_video", URL: "https://example.com/r.mp4"},
				{Kind: "audio", Role: "reference_audio", URL: "https://example.com/r.mp3"},
			},
		},
	})
	if err != nil {
		t.Fatalf("reference err = %v", err)
	}
	refList := specRef.Body["input"].(map[string]any)["media"].([]map[string]any)
	if len(refList) != 3 || refList[0]["type"] != "reference_image" || refList[1]["type"] != "reference_video" || refList[2]["type"] != "reference_audio" {
		t.Fatalf("unexpected reference media: %v", refList)
	}
}

func TestSeedanceProtocolSubmitAndAllStatuses(t *testing.T) {
	var seenBody map[string]any
	var queryStatus atomic.Value
	queryStatus.Store("queued")

	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &seenBody)
			_, _ = w.Write([]byte(`{"id":"cgt-seedance-001"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/contents/generations/tasks/cgt-seedance-001":
			st := queryStatus.Load().(string)
			switch st {
			case "queued", "running":
				_, _ = w.Write([]byte(`{"id":"cgt-seedance-001","status":"` + st + `"}`))
			case "succeeded":
				_, _ = w.Write([]byte(`{"id":"cgt-seedance-001","status":"succeeded","content":{"video_url":"https://cdn.example.com/seedance.mp4"},"usage":{"completion_tokens":100,"total_tokens":100}}`))
			case "failed", "cancelled", "expired":
				_, _ = w.Write([]byte(`{"id":"cgt-seedance-001","status":"` + st + `","error":{"code":"UpstreamError","message":"seedance failed"}}`))
			}
		default:
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer utoken.Close()

	bridge := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})

	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"sd-ref-1",
		"media_type":"video",
		"model":"doubao-seedance-2.0",
		"input":{
			"prompt":"combine",
			"references":[
				{"kind":"image","role":"reference_image","url":"asset://asset-123"},
				{"kind":"video","role":"reference_video","url":"https://example.com/v.mp4"},
				{"kind":"audio","role":"reference_audio","url":"https://example.com/a.mp3"}
			]
		},
		"options":{"resolution":"480p","duration":4,"generate_audio":true}
	}`))
	subRec := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body = %s", subRec.Code, subRec.Body.String())
	}
	content, _ := seenBody["content"].([]any)
	if len(content) != 4 {
		t.Fatalf("content len = %d, want 4", len(content))
	}
	if _, hasRatio := seenBody["ratio"]; hasRatio {
		t.Fatalf("ratio should be omitted when reference_video is present")
	}

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"queued", "queued"},
		{"running", "in_progress"},
		{"succeeded", "completed"},
	} {
		queryStatus.Store(tc.raw)
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/sd-ref-1", nil)
		qReq.SetPathValue("task_ref", "sd-ref-1")
		qRec := httptest.NewRecorder()
		bridge.handleMediaTaskQuery(qRec, qReq)
		var out map[string]any
		_ = json.Unmarshal(qRec.Body.Bytes(), &out)
		if out["status"] != tc.want {
			t.Fatalf("%s status = %v, want %s", tc.raw, out["status"], tc.want)
		}
		if tc.raw == "succeeded" {
			outputs, _ := out["outputs"].([]any)
			if len(outputs) != 1 || outputs[0].(map[string]any)["url"] != "https://cdn.example.com/seedance.mp4" {
				t.Fatalf("unexpected outputs: %v", out["outputs"])
			}
			if out["usage"] == nil {
				t.Fatalf("expected usage in succeeded response")
			}
		}
	}

	for _, st := range []string{"failed", "cancelled", "expired"} {
		ref := "sd-fail-" + st
		_ = bridge.saveMediaTaskBinding(mediaTaskBinding{
			TaskRef:        ref,
			UpstreamTaskID: "cgt-seedance-001",
			MediaType:      "video",
			QueryPrefix:    "/api/v3/contents/generations/tasks/",
			Model:          "doubao-seedance-2.0",
		})
		queryStatus.Store(st)
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/"+ref, nil)
		qReq.SetPathValue("task_ref", ref)
		qRec := httptest.NewRecorder()
		bridge.handleMediaTaskQuery(qRec, qReq)
		var out map[string]any
		_ = json.Unmarshal(qRec.Body.Bytes(), &out)
		if out["status"] != "failed" {
			t.Fatalf("%s status = %v, want failed", st, out["status"])
		}
	}
}

func TestGetChannelFailedAndUnconfirmedProviderCodeAndRestartRouting(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"get_channel_failed","message":"无可用渠道"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"upstream_gateway_timeout","message":"gateway 502"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/wan-restarted-1":
			_, _ = w.Write([]byte(`{"output":{"task_id":"wan-restarted-1","task_status":"RUNNING"}}`))
		default:
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer utoken.Close()

	bridge := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})

	// 1. get_channel_failed 500 走确定性失败（400）且不进未确认缓存
	chReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"ref-get-channel",
		"media_type":"video",
		"model":"wan3.0-video",
		"input":{"prompt":"test"}
	}`))
	chRec := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(chRec, chReq)
	if chRec.Code != http.StatusBadRequest {
		t.Fatalf("get_channel_failed status = %d, want 400, body = %s", chRec.Code, chRec.Body.String())
	}
	if _, found := bridge.lookupMediaSubmitUnconfirmed("ref-get-channel"); found {
		t.Fatalf("get_channel_failed should not be stored in unconfirmed cache")
	}

	// 2. 502 进未确认缓存时保留 provider_code 与简短原因
	uncReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"ref-502-code",
		"media_type":"video",
		"model":"doubao-seedance-2.0",
		"input":{"prompt":"test"}
	}`))
	uncRec := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(uncRec, uncReq)
	qUncReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-502-code", nil)
	qUncReq.SetPathValue("task_ref", "ref-502-code")
	qUncRec := httptest.NewRecorder()
	bridge.handleMediaTaskQuery(qUncRec, qUncReq)
	var uncOut map[string]any
	_ = json.Unmarshal(qUncRec.Body.Bytes(), &uncOut)
	uncErr, _ := uncOut["error"].(map[string]any)
	if uncErr["provider_code"] != "upstream_gateway_timeout" {
		t.Fatalf("provider_code = %v, want upstream_gateway_timeout", uncErr["provider_code"])
	}
	if !strings.Contains(uncErr["message"].(string), "gateway 502") {
		t.Fatalf("message = %v, want contains gateway 502", uncErr["message"])
	}

	// 3. 无 QueryPrefix 时仅凭 model + taskId 仍能命中正确查询端点
	_ = bridge.saveMediaTaskBinding(mediaTaskBinding{
		TaskRef:        "ref-no-prefix",
		UpstreamTaskID: "wan-restarted-1",
		MediaType:      "video",
		Model:          "wan3.0-video",
	})
	qWanReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-no-prefix", nil)
	qWanReq.SetPathValue("task_ref", "ref-no-prefix")
	qWanRec := httptest.NewRecorder()
	bridge.handleMediaTaskQuery(qWanRec, qWanReq)
	if qWanRec.Code != http.StatusOK {
		t.Fatalf("restart query status = %d, body = %s", qWanRec.Code, qWanRec.Body.String())
	}
}

func TestSessionKeyDispatchAndCallbackPersistence(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/token") {
			t.Fatalf("must not call /api/token/*: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/token":
			_, _ = w.Write([]byte(`{
				"access_token":"dt-new",
				"language_api_key":"sk-lang-new",
				"image_api_key":"sk-img-new",
				"video_api_key":"sk-vid-new",
				"video_model":"doubao-seedance-2.0",
				"video_4k":false,
				"user":{"id":7,"username":"bob","display_name":"Bob","group":"vip"}
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			if got := r.Header.Get("Authorization"); got != "Bearer sk-vid-new" {
				t.Fatalf("Authorization = %q, want Bearer sk-vid-new", got)
			}
			_, _ = w.Write([]byte(`{"id":"cgt-sess-1"}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer utoken.Close()

	bridge := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-old", UserID: 1})
	bridge.keys = newKeyPool(bridge)

	bridge.mu.Lock()
	bridge.pending["auth-1"] = &pendingAuth{State: "state-1", CodeVerifier: "ver-1"}
	bridge.mu.Unlock()

	cbReq := httptest.NewRequest(http.MethodGet, "/desktop-auth/callback?code=c1&state=state-1", nil)
	cbRec := httptest.NewRecorder()
	bridge.handleDesktopCallback(cbRec, cbReq)
	if cbRec.Code != http.StatusOK {
		t.Fatalf("callback status = %d, body = %s", cbRec.Code, cbRec.Body.String())
	}

	bridge.mu.RLock()
	sess := bridge.session
	bridge.mu.RUnlock()
	if sess.ImageAPIKey != "sk-img-new" || sess.VideoAPIKey != "sk-vid-new" || sess.VideoModel != "doubao-seedance-2.0" || sess.Video4K {
		t.Fatalf("unexpected persisted session: %+v", sess)
	}

	// 1. doubao-seedance-2.0 非 4K 命中 video_api_key
	okReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"ref-sd-ok",
		"media_type":"video",
		"model":"doubao-seedance-2.0",
		"input":{"prompt":"ok"},
		"options":{"resolution":"720p"}
	}`))
	okRec := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("seedance-2.0 submit status = %d, body = %s", okRec.Code, okRec.Body.String())
	}

	// 2. 非 2.0 模型（doubao-seedance-2.5 / wan3.0-video）与 4K 请求直接返回 400 且写拒单缓存
	for _, tc := range []struct {
		ref     string
		model   string
		options string
	}{
		{"ref-sd-25", "doubao-seedance-2.5", `{"resolution":"720p"}`},
		{"ref-wan3", "wan3.0-video", `{"resolution":"720p"}`},
		{"ref-sd-4k", "doubao-seedance-2.0", `{"resolution":"4k"}`},
	} {
		badReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
			"task_ref":"`+tc.ref+`",
			"media_type":"video",
			"model":"`+tc.model+`",
			"input":{"prompt":"bad"},
			"options":`+tc.options+`
		}`))
		badRec := httptest.NewRecorder()
		bridge.handleMediaTaskSubmit(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("%s submit status = %d, want 400, body = %s", tc.ref, badRec.Code, badRec.Body.String())
		}
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/"+tc.ref, nil)
		qReq.SetPathValue("task_ref", tc.ref)
		qRec := httptest.NewRecorder()
		bridge.handleMediaTaskQuery(qRec, qReq)
		if qRec.Code != http.StatusBadRequest {
			t.Fatalf("%s query status = %d, want cached 400 (not 404), body = %s", tc.ref, qRec.Code, qRec.Body.String())
		}
	}

	// 3. 图片缺 image_api_key 返回 400 且不发 /api/token/ 请求
	bridge.mu.Lock()
	bridge.session.ImageAPIKey = ""
	bridge.mu.Unlock()
	imgReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"ref-img-nokey",
		"media_type":"image",
		"model":"doubao-seedream-4.0",
		"input":{"prompt":"cat"}
	}`))
	imgRec := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(imgRec, imgReq)
	if imgRec.Code != http.StatusBadRequest {
		t.Fatalf("missing image_api_key status = %d, want 400, body = %s", imgRec.Code, imgRec.Body.String())
	}
}

func TestLocalKeyUnavailableReloginResubmitAndWhitelistChecks(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/token":
			_, _ = w.Write([]byte(`{
				"access_token":"dt-relogin",
				"language_api_key":"sk-lang-relogin",
				"image_api_key":"sk-img-relogin",
				"video_api_key":"sk-vid-relogin",
				"video_model":"doubao-seedance-2.0",
				"video_4k":true,
				"user":{"id":9,"username":"carol","display_name":"Carol","group":"vip"}
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			_, _ = w.Write([]byte(`{"id":"cgt-relogin-ok"}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer utoken.Close()

	bridge := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken:   "dt-old",
		LanguageAPIKey: "sk-lang-1",
		ImageAPIKey:    "sk-img-1",
		UserID:         9,
	})
	bridge.keys = newKeyPool(bridge)

	// 1. ResolveKeyForRequest 路由校验：语言、图片、空模型视频拦截
	if k, err := bridge.keys.ResolveKeyForRequest(t.Context(), "/v1/chat/completions", "gpt-4o", false); err != nil || k != "sk-lang-1" {
		t.Fatalf("text route key = (%q, %v), want sk-lang-1", k, err)
	}
	if k, err := bridge.keys.ResolveKeyForRequest(t.Context(), "/v1/images/generations", "doubao-seedream-4.0", false); err != nil || k != "sk-img-1" {
		t.Fatalf("image route key = (%q, %v), want sk-img-1", k, err)
	}
	bridge.mu.Lock()
	bridge.session.VideoAPIKey = "sk-vid-tmp"
	bridge.session.VideoModel = "doubao-seedance-2.0"
	bridge.mu.Unlock()
	if _, err := bridge.keys.ResolveKeyForRequest(t.Context(), "/v1/videos", "", false); err == nil {
		t.Fatalf("expected error when video modelName is empty")
	}

	// 2. 缺 video_api_key 提交 -> 400 拒单缓存；查询仍可回放 400；重登录后同一 task_ref 可成功重发
	bridge.mu.Lock()
	bridge.session.VideoAPIKey = ""
	bridge.mu.Unlock()

	subBody := `{"task_ref":"ref-relogin-1","media_type":"video","model":"doubao-seedance-2.0","input":{"prompt":"hi"},"options":{"resolution":"4k"}}`
	rec1 := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(rec1, httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(subBody)))
	if rec1.Code != http.StatusBadRequest {
		t.Fatalf("first submit status = %d, want 400", rec1.Code)
	}
	qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-relogin-1", nil)
	qReq.SetPathValue("task_ref", "ref-relogin-1")
	qRec := httptest.NewRecorder()
	bridge.handleMediaTaskQuery(qRec, qReq)
	if qRec.Code != http.StatusBadRequest {
		t.Fatalf("query after local_key_unavailable = %d, want 400", qRec.Code)
	}

	// 重新登录（带 video_api_key + video_4k: true）
	bridge.mu.Lock()
	bridge.pending["auth-re"] = &pendingAuth{State: "state-re", CodeVerifier: "ver-re"}
	bridge.mu.Unlock()
	cbRec := httptest.NewRecorder()
	bridge.handleDesktopCallback(cbRec, httptest.NewRequest(http.MethodGet, "/desktop-auth/callback?code=c2&state=state-re", nil))
	if cbRec.Code != http.StatusOK {
		t.Fatalf("relogin callback status = %d", cbRec.Code)
	}

	// 同一 task_ref 重发 4K 视频请求应放行并成功
	rec2 := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(rec2, httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(subBody)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("resubmit after relogin status = %d, want 200, body = %s", rec2.Code, rec2.Body.String())
	}
}

func TestProxyBodylessVideoAndLargePayloadAndSelectiveCacheClear(t *testing.T) {
	var seenLargeBodyLen int
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if got := r.Header.Get("Authorization"); got != "Bearer sk-vid-proxy" {
			t.Fatalf("Authorization = %q, want Bearer sk-vid-proxy", got)
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			raw, _ := io.ReadAll(r.Body)
			seenLargeBodyLen = len(raw)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"ok"}`))
	}))
	defer utoken.Close()

	bridge := newTestBridge(t, utoken.URL, &persistedSession{
		DesktopToken: "dt-test",
		VideoAPIKey:  "sk-vid-proxy",
		VideoModel:   "doubao-seedance-2.0",
		UserID:       1,
	})
	bridge.keys = newKeyPool(bridge)

	// 1. GET / DELETE 无 model 放行
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		rec := httptest.NewRecorder()
		bridge.handleProxy(rec, httptest.NewRequest(method, "/v1/videos/vid-123", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s /v1/videos/vid-123 status = %d, body = %s", method, rec.Code, rec.Body.String())
		}
	}

	// 2. >64KB JSON 请求体正常解析 model 并完整转发
	longPrompt := strings.Repeat("a", 70*1024)
	largePayload := `{"prompt":"` + longPrompt + `","model":"doubao-seedance-2.0"}`
	postRec := httptest.NewRecorder()
	bridge.handleProxy(postRec, httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(largePayload)))
	if postRec.Code != http.StatusOK {
		t.Fatalf("large POST /v1/videos status = %d, body = %s", postRec.Code, postRec.Body.String())
	}
	if seenLargeBodyLen != len(largePayload) {
		t.Fatalf("forwarded body len = %d, want %d", seenLargeBodyLen, len(largePayload))
	}

	// 3. clearLocalKeyUnavailableResults 保留已完成图片终态，仅清理 local_key_unavailable
	bridge.storeMediaResult("img-done", mediaOKResult(map[string]any{"status": "completed"}), true)
	bridge.storeMediaResult("vid-key-err", mediaErrorResult(http.StatusBadRequest, "local_key_unavailable", "auth", "no key", "no key"), true)
	bridge.clearLocalKeyUnavailableResults()
	if _, ok := bridge.lookupMediaResult("img-done", true); !ok {
		t.Fatalf("expected completed image result preserved")
	}
	if _, ok := bridge.lookupMediaResult("vid-key-err", true); ok {
		t.Fatalf("expected local_key_unavailable result cleared")
	}
}

func TestUploadCookieJarSyncAfterClearSessionAndRelogin(t *testing.T) {
	var currentCookie atomic.Value
	currentCookie.Store("sess-old")
	var return401 atomic.Bool

	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"access_token":"dt-new",
				"language_api_key":"sk-lang",
				"user":{"id":2,"username":"alice","display_name":"Alice","group":"vip"}
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{
				Name:     "session",
				Value:    currentCookie.Load().(string),
				Path:     "/",
				HttpOnly: true,
			})
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/pg/files/upload":
			if return401.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			c, err := r.Cookie("session")
			if err != nil || c.Value != currentCookie.Load().(string) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"file-1","content_url":"https://cdn.example.com/ref.png"}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer utoken.Close()

	b, err := StartBridge(t.TempDir())
	if err != nil {
		// StartBridge requires runtime config; use newTestBridge with uploadClient sharing jar
		b = newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-old", UserID: 1})
		b.uploadClient = &http.Client{Jar: b.jar}
	} else {
		defer b.Close()
	}

	// 1. clearSession + 重新登录 -> uploadClient 必须同步拿到新 Cookie
	b.clearSession()
	currentCookie.Store("sess-relogin-1")
	b.mu.Lock()
	b.pending["a1"] = &pendingAuth{State: "s1", CodeVerifier: "v1"}
	b.mu.Unlock()
	cb1 := httptest.NewRecorder()
	b.handleDesktopCallback(cb1, httptest.NewRequest(http.MethodGet, "/desktop-auth/callback?code=c1&state=s1", nil))
	if cb1.Code != http.StatusOK {
		t.Fatalf("callback1 status = %d", cb1.Code)
	}

	createRec := httptest.NewRecorder()
	b.handleUploadCreate(createRec, httptest.NewRequest(http.MethodPost, "/v1/media/uploads", bytes.NewBufferString(`{"kind":"image","mime":"image/png","bytes":4}`)))
	if createRec.Code != http.StatusOK {
		t.Fatalf("upload create status = %d, body = %s", createRec.Code, createRec.Body.String())
	}
	var createOut struct {
		Ticket string `json:"ticket"`
		URL    string `json:"url"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &createOut)
	id, token, _ := strings.Cut(createOut.Ticket, ".")

	dataReq := httptest.NewRequest(http.MethodPut, "/v1/media/uploads/"+id+"/data?token="+token, bytes.NewBufferString("png!"))
	dataReq.SetPathValue("id", id)
	dataRec := httptest.NewRecorder()
	b.handleUploadData(dataRec, dataReq)
	if dataRec.Code != http.StatusOK {
		t.Fatalf("upload data after relogin status = %d, body = %s", dataRec.Code, dataRec.Body.String())
	}

	// 2. 直接切号重登 -> 旧 Cookie 清除、新 Cookie 生效
	currentCookie.Store("sess-relogin-2")
	b.mu.Lock()
	b.pending["a2"] = &pendingAuth{State: "s2", CodeVerifier: "v2"}
	b.mu.Unlock()
	cb2 := httptest.NewRecorder()
	b.handleDesktopCallback(cb2, httptest.NewRequest(http.MethodGet, "/desktop-auth/callback?code=c2&state=s2", nil))
	if cb2.Code != http.StatusOK {
		t.Fatalf("callback2 status = %d", cb2.Code)
	}
	dataReq2 := httptest.NewRequest(http.MethodPut, "/v1/media/uploads/"+id+"/data?token="+token, bytes.NewBufferString("png!"))
	dataReq2.SetPathValue("id", id)
	dataRec2 := httptest.NewRecorder()
	b.handleUploadData(dataRec2, dataReq2)
	if dataRec2.Code != http.StatusOK {
		t.Fatalf("upload data after account switch status = %d, body = %s", dataRec2.Code, dataRec2.Body.String())
	}

	// 3. 上传返回 401 -> 返回明确登录态失效提示
	return401.Store(true)
	dataReq3 := httptest.NewRequest(http.MethodPut, "/v1/media/uploads/"+id+"/data?token="+token, bytes.NewBufferString("png!"))
	dataReq3.SetPathValue("id", id)
	dataRec3 := httptest.NewRecorder()
	b.handleUploadData(dataRec3, dataReq3)
	if dataRec3.Code != http.StatusUnauthorized {
		t.Fatalf("401 upload status = %d, want 401", dataRec3.Code)
	}
	if !strings.Contains(dataRec3.Body.String(), "托管服务登录状态已失效，请重新登录后再上传参考素材") {
		t.Fatalf("unexpected 401 body: %s", dataRec3.Body.String())
	}
}
