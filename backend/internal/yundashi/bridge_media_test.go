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

func TestHandleMediaTaskSubmitVideoNormalizesNumericSecondsToString(t *testing.T) {
	var seen struct {
		Model      string `json:"model"`
		Prompt     string `json:"prompt"`
		Seconds    string `json:"seconds"`
		Size       string `json:"size"`
		Resolution string `json:"resolution"`
	}

	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/videos" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"vid_123","status":"queued"}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	payload := `{"task_ref":"ref-1","media_type":"video","model":"kling-v2","input":{"prompt":"test"},"options":{"seconds":5.0,"size":"1:1"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	b.handleMediaTaskSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if seen.Seconds != "5" {
		t.Fatalf("seconds = %q, want %q", seen.Seconds, "5")
	}
}

func TestHandleMediaTaskVideoSubmitPersistReloadAndPollLifecycle(t *testing.T) {
	var pollCount atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			_, _ = w.Write([]byte(`{"id":"utoken_vid_001","task_id":"utoken_vid_001","object":"video","model":"wan3.0-video","status":"queued","progress":0}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/utoken_vid_001":
			n := pollCount.Add(1)
			switch n {
			case 1:
				_, _ = w.Write([]byte(`{"id":"utoken_vid_001","object":"video","status":"queued","progress":0}`))
			case 2:
				_, _ = w.Write([]byte(`{"id":"utoken_vid_001","object":"video","status":"in_progress","progress":45}`))
			default:
				_, _ = w.Write([]byte(`{"id":"utoken_vid_001","object":"video","status":"completed","progress":100,"metadata":{"url":"https://cdn.example.com/out.mp4"}}`))
			}
		default:
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer utoken.Close()

	b1 := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	payload := `{"task_ref":"local-ref-1","media_type":"video","model":"kling-v2","input":{"prompt":"test"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b1.handleMediaTaskSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var submitResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &submitResp); err != nil {
		t.Fatalf("unmarshal submit: %v", err)
	}
	if submitResp["task_ref"] != "local-ref-1" || submitResp["task_id"] != "utoken_vid_001" || submitResp["status"] != "queued" {
		t.Fatalf("unexpected submitResp: %+v", submitResp)
	}

	bindingsPath := filepath.Join(b1.dataDir, mediaTaskBindingsFileName)
	if _, err := os.Stat(bindingsPath); err != nil {
		t.Fatalf("expected bindings file %s: %v", bindingsPath, err)
	}

	// Simulate restart: new Bridge instance loading from the same dataDir.
	b2 := &Bridge{
		contract:    b1.contract,
		dataDir:     b1.dataDir,
		httpClient:  b1.httpClient,
		tokenClient: b1.tokenClient,
	}
	if err := b2.loadMediaTaskBindings(); err != nil {
		t.Fatalf("loadMediaTaskBindings: %v", err)
	}

	wantStatuses := []string{"queued", "in_progress", "completed"}
	for i, wantStatus := range wantStatuses {
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/local-ref-1?media_type=video", nil)
		qReq.SetPathValue("task_ref", "local-ref-1")
		qRec := httptest.NewRecorder()
		b2.handleMediaTaskQuery(qRec, qReq)
		if qRec.Code != http.StatusOK {
			t.Fatalf("poll %d status = %d, body = %s", i+1, qRec.Code, qRec.Body.String())
		}
		var qResp map[string]any
		if err := json.Unmarshal(qRec.Body.Bytes(), &qResp); err != nil {
			t.Fatalf("unmarshal poll %d: %v", i+1, err)
		}
		if qResp["task_ref"] != "local-ref-1" || qResp["task_id"] != "utoken_vid_001" || qResp["media_type"] != "video" || qResp["status"] != wantStatus {
			t.Fatalf("poll %d resp = %+v, want status %s", i+1, qResp, wantStatus)
		}
		if wantStatus == "completed" {
			outputs, ok := qResp["outputs"].([]any)
			if !ok || len(outputs) != 1 {
				t.Fatalf("completed outputs = %+v", qResp["outputs"])
			}
			first, _ := outputs[0].(map[string]any)
			if first["kind"] != "video" || first["url"] != "https://cdn.example.com/out.mp4" {
				t.Fatalf("unexpected output[0]: %+v", first)
			}
		}
	}
}

func TestHandleMediaTaskVideoQueryFailedAndMissing(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			_, _ = w.Write([]byte(`{"id":"utoken_vid_fail","status":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/utoken_vid_fail":
			_, _ = w.Write([]byte(`{"id":"utoken_vid_fail","status":"failed","error":{"code":"content_policy","message":"unsafe prompt"}}`))
		default:
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})

	// Missing task_ref returns 404.
	missReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/unknown-ref?media_type=video", nil)
	missReq.SetPathValue("task_ref", "unknown-ref")
	missRec := httptest.NewRecorder()
	b.handleMediaTaskQuery(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", missRec.Code)
	}

	// Submit then query failed.
	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-fail","media_type":"video","model":"kling-v2","input":{"prompt":"bad"}}`))
	subReq.Header.Set("Content-Type", "application/json")
	subRec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("submit status = %d", subRec.Code)
	}

	qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-fail?media_type=video", nil)
	qReq.SetPathValue("task_ref", "ref-fail")
	qRec := httptest.NewRecorder()
	b.handleMediaTaskQuery(qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("query status = %d, body = %s", qRec.Code, qRec.Body.String())
	}
	var qResp map[string]any
	if err := json.Unmarshal(qRec.Body.Bytes(), &qResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if qResp["status"] != "failed" {
		t.Fatalf("status = %v, want failed", qResp["status"])
	}
	errObj, ok := qResp["error"].(map[string]any)
	if !ok || errObj["code"] != "content_policy" || errObj["category"] != "upstream" || errObj["message"] != "unsafe prompt" {
		t.Fatalf("unexpected error object: %+v", qResp["error"])
	}
}

func TestHandleMediaTaskSubmitSyncImageNoRegression(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/generations" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/img.png"}]}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"img-ref-1","media_type":"image","model":"gpt-image-1","input":{"prompt":"cat"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["task_ref"] != "img-ref-1" || resp["media_type"] != "image" || resp["status"] != "completed" {
		t.Fatalf("unexpected image submit resp: %+v", resp)
	}
	outputs, ok := resp["outputs"].([]any)
	if !ok || len(outputs) != 1 {
		t.Fatalf("expected 1 output, got %+v", resp["outputs"])
	}
	first, _ := outputs[0].(map[string]any)
	if first["kind"] != "image" || first["url"] != "https://cdn.example.com/img.png" {
		t.Fatalf("unexpected output[0]: %+v", first)
	}
}

func TestHandleMediaTaskSubmitSyncImageUsesLongTimeoutClient(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/slow.png"}]}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	// Simulate short 50ms tokenClient (30s in prod) vs longer mediaClient (180s in prod).
	b.tokenClient = &http.Client{Timeout: 50 * time.Millisecond}
	b.mediaClient = &http.Client{Timeout: 2 * time.Second}

	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"img-slow-1","media_type":"image","model":"gpt-image-2.5-sunburst","input":{"prompt":"sunburst"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["status"] != "completed" {
		t.Fatalf("status = %v, want completed", resp["status"])
	}
}

func TestHandleMediaTaskSubmitMapsUpstream503ModelNotFoundTo400(t *testing.T) {
	const upstreamMsg = "分组 default 下模型 doubao-seedream-5-0 无可用渠道（distributor） (request id: 202612071039327925494408268d9d6KU5kjxm0)"
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"model_not_found","message":"` + upstreamMsg + `","type":"new_api_error"}}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-503","media_type":"image","model":"doubao-seedream-5-0","input":{"prompt":"test"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Error struct {
			Code        string `json:"code"`
			Category    string `json:"category"`
			Message     string `json:"message"`
			UserMessage string `json:"user_message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Error.Code != "model_not_found" || resp.Error.Message != upstreamMsg || resp.Error.UserMessage != upstreamMsg {
		t.Fatalf("unexpected error: %+v", resp.Error)
	}
}

func TestHandleMediaTaskSubmitSyncImageEmptyOrErrorReturns400(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		code string
	}{
		{name: "empty_data", body: `{"data":[]}`, code: "empty_image_outputs"},
		{name: "error_object", body: `{"error":{"code":"bad_prompt","message":"prompt rejected"}}`, code: "bad_prompt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer utoken.Close()

			b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
			req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-empty","media_type":"image","model":"doubao-seedream-5-0-flash","input":{"prompt":"test"}}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			b.handleMediaTaskSubmit(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
			}
			var resp struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if resp.Error.Code != tc.code {
				t.Fatalf("error.code = %q, want %q", resp.Error.Code, tc.code)
			}
		})
	}
}

func TestHandleMediaTaskSubmitSyncImageMultiAndB64Json(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/1.png"},{"b64_json":"iVBORw0KGgo="}]}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"img-multi-1","media_type":"image","model":"gpt-image-1","input":{"prompt":"two"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["status"] != "completed" {
		t.Fatalf("status = %v, want completed", resp["status"])
	}
	outputs, ok := resp["outputs"].([]any)
	if !ok || len(outputs) != 2 {
		t.Fatalf("expected 2 outputs, got %+v", resp["outputs"])
	}
	first, _ := outputs[0].(map[string]any)
	second, _ := outputs[1].(map[string]any)
	secondMeta, _ := second["metadata"].(map[string]any)
	secondURL, _ := second["url"].(string)
	if first["url"] != "https://cdn.example.com/1.png" ||
		strings.HasPrefix(strings.ToLower(secondURL), "data:") ||
		secondMeta["b64_json"] != "iVBORw0KGgo=" {
		t.Fatalf("unexpected outputs: %+v", outputs)
	}
	resultMap, _ := resp["result"].(map[string]any)
	dataArr, _ := resultMap["data"].([]any)
	if len(dataArr) != 2 {
		t.Fatalf("expected 2 items in result.data, got %+v", resultMap["data"])
	}
	secondData, _ := dataArr[1].(map[string]any)
	if secondData["b64_json"] != "iVBORw0KGgo=" {
		t.Fatalf("unexpected second result.data b64_json: %+v", secondData)
	}
}

func TestHandleMediaTaskVideoQueryCgtUsesUnifiedGenerationsRoute(t *testing.T) {
	var pollCount atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			_, _ = w.Write([]byte(`{"id":"cgt-20261208140235-w8yux","status":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/contents/generations/tasks/cgt-20261208140235-w8yux":
			if pollCount.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"id":"cgt-20261208140235-w8yux","status":"running"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"cgt-20261208140235-w8yux","status":"succeeded","content":{"video_url":"https://cdn.example.com/seedance.mp4"}}`))
		default:
			t.Fatalf("unexpected upstream path: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-cgt","media_type":"video","model":"doubao-seedance-2.0-fast","input":{"prompt":"test"}}`))
	subReq.Header.Set("Content-Type", "application/json")
	subRec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("submit status = %d", subRec.Code)
	}

	for i, wantStatus := range []string{"in_progress", "completed"} {
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-cgt?media_type=video", nil)
		qReq.SetPathValue("task_ref", "ref-cgt")
		qRec := httptest.NewRecorder()
		b.handleMediaTaskQuery(qRec, qReq)
		if qRec.Code != http.StatusOK {
			t.Fatalf("poll %d status = %d, body = %s", i+1, qRec.Code, qRec.Body.String())
		}
		var qResp map[string]any
		if err := json.Unmarshal(qRec.Body.Bytes(), &qResp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if qResp["status"] != wantStatus {
			t.Fatalf("poll %d status = %v, want %s", i+1, qResp["status"], wantStatus)
		}
		if wantStatus == "completed" {
			outputs := qResp["outputs"].([]any)
			first := outputs[0].(map[string]any)
			if first["url"] != "https://cdn.example.com/seedance.mp4" {
				t.Fatalf("unexpected output: %+v", first)
			}
		}
	}
}

func TestHandleMediaTaskVideoQueryFallbackOn501AndPersists(t *testing.T) {
	var v1VideosHits atomic.Int32
	var unifiedHits atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			_, _ = w.Write([]byte(`{"id":"vid_ark_001","status":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/vid_ark_001":
			v1VideosHits.Add(1)
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(`{"code":"not_implemented","data":null,"message":"not_implemented"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/video/generations/vid_ark_001":
			n := unifiedHits.Add(1)
			if n == 1 {
				_, _ = w.Write([]byte(`{"id":"vid_ark_001","status":"running"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"vid_ark_001","status":"succeeded","content":{"video_url":"https://cdn.example.com/fb.mp4"}}`))
		default:
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-fb","media_type":"video","model":"kling-v2","input":{"prompt":"test"}}`))
	subReq.Header.Set("Content-Type", "application/json")
	subRec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(subRec, subReq)

	// Poll 1: hits /v1/videos/ (501), falls back to /v1/video/generations/ and persists.
	qReq1 := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-fb?media_type=video", nil)
	qReq1.SetPathValue("task_ref", "ref-fb")
	qRec1 := httptest.NewRecorder()
	b.handleMediaTaskQuery(qRec1, qReq1)
	if qRec1.Code != http.StatusOK {
		t.Fatalf("poll 1 status = %d", qRec1.Code)
	}

	// Poll 2: should reuse /v1/video/generations/ directly without hitting /v1/videos/.
	qReq2 := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-fb?media_type=video", nil)
	qReq2.SetPathValue("task_ref", "ref-fb")
	qRec2 := httptest.NewRecorder()
	b.handleMediaTaskQuery(qRec2, qReq2)
	if qRec2.Code != http.StatusOK {
		t.Fatalf("poll 2 status = %d", qRec2.Code)
	}
	if v1VideosHits.Load() != 1 {
		t.Fatalf("v1VideosHits = %d, want 1", v1VideosHits.Load())
	}
	if unifiedHits.Load() != 2 {
		t.Fatalf("unifiedHits = %d, want 2", unifiedHits.Load())
	}
}

func TestHandleMediaTaskVideoQueryCancelledAndPersistent501ReturnFailed(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			_, _ = w.Write([]byte(`{"id":"cgt-cancel","status":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/contents/generations/tasks/cgt-cancel":
			_, _ = w.Write([]byte(`{"id":"cgt-cancel","status":"cancelled"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/vid_501":
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(`{"code":"not_implemented","message":"not_implemented"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/video/generations/vid_501":
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(`{"code":"not_implemented","message":"not_implemented"}`))
		}
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref-cancel", UpstreamTaskID: "cgt-cancel", MediaType: "video"})
	_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref-501", UpstreamTaskID: "vid_501", MediaType: "video"})

	for _, ref := range []string{"ref-cancel", "ref-501"} {
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/"+ref+"?media_type=video", nil)
		qReq.SetPathValue("task_ref", ref)
		qRec := httptest.NewRecorder()
		b.handleMediaTaskQuery(qRec, qReq)
		if qRec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", ref, qRec.Code)
		}
		var resp map[string]any
		if err := json.Unmarshal(qRec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp["status"] != "failed" {
			t.Fatalf("%s resp.status = %v, want failed", ref, resp["status"])
		}
		if resp["error"] == nil {
			t.Fatalf("%s expected error object", ref)
		}
	}
}

func TestHandleMediaTaskSubmitMapsUpstream500ValidationErrorTo400(t *testing.T) {
	const upstreamMsg = "convert_to_ali_request_failed: wan3.0 duration must be -1 (smart duration) or between 2 and 30"
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"code":"convert_to_ali_request_failed","message":"` + upstreamMsg + `"}}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-500-val","media_type":"video","model":"kling-v2","input":{"prompt":"test"},"options":{"seconds":1}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Error struct {
			Code        string `json:"code"`
			Category    string `json:"category"`
			Message     string `json:"message"`
			UserMessage string `json:"user_message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Error.Message != upstreamMsg || resp.Error.UserMessage != upstreamMsg {
		t.Fatalf("unexpected error message: %+v", resp.Error)
	}
	if resp.Error.Category != "upstream" {
		t.Fatalf("category = %q, want upstream", resp.Error.Category)
	}
}
