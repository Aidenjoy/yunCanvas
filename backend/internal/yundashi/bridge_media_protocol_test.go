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
