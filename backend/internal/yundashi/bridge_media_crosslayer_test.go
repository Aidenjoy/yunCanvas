package yundashi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"infinite-canvas/backend/internal/beeftv"
	"infinite-canvas/backend/internal/generation"
	"infinite-canvas/backend/internal/mediaattempt"
	"infinite-canvas/backend/internal/model"
	localtask "infinite-canvas/backend/internal/task"
	"infinite-canvas/backend/internal/yundashi"
)

func TestBridgeFailedVideoUserMessageAndRecoveryStopCrossLayer(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		// 桥现在要求先拿到真实的上游 Key 才会提交（拿不到时回 503 而不是发空
		// Authorization），所以这里必须提供最小的换票/建 Key 链路。
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", Path: "/"})
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/token/":
			_, _ = w.Write([]byte(`{"success":true,"data":{"items":[]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/token/":
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":7}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/token/7/key":
			_, _ = w.Write([]byte(`{"success":true,"data":{"key":"sk-test"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			_, _ = w.Write([]byte(`{"id":"cgt-audit-fail-1","status":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/contents/generations/tasks/cgt-audit-fail-1":
			_, _ = w.Write([]byte(`{"id":"cgt-audit-fail-1","status":"failed","error":{"code":"DataInspectionFailed","message":"Green net check rejected"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer utoken.Close()

	dataDir := t.TempDir()
	contractPath := filepath.Join(dataDir, yundashi.RuntimeFileName)
	cfgBytes, _ := json.Marshal(map[string]any{
		"version":           1,
		"env":               "dev",
		"productName":       "云大师画布",
		"shortName":         "云大师画布",
		"appId":             "com.yundashi.canvas",
		"protocolScheme":    "yundashi-canvas",
		"artifactPrefix":    "YundashiCanvas",
		"dataDirName":       "YundashiCanvas",
		"runtimeDirName":    ".yundashi-canvas",
		"canvasBaseUrl":     utoken.URL,
		"insecure":          true,
		"utokenOnly":        true,
		"hideUpstreamLinks": true,
	})
	if err := os.WriteFile(contractPath, cfgBytes, 0o600); err != nil {
		t.Fatalf("write contract: %v", err)
	}
	yundashi.ResetForTest()
	t.Cleanup(yundashi.ResetForTest)
	t.Setenv("YUNCANVAS_RUNTIME_CONFIG", contractPath)
	sessBytes, _ := json.Marshal(map[string]any{
		"desktop_token":  "dt-test",
		"bridge_api_key": "test-bridge-key",
		"api_key":        "test-api-key",
		"video_model":    "doubao-seedance-2.0-fast",
		"user_id":        1,
		"username":       "test",
	})
	if err := os.WriteFile(filepath.Join(dataDir, "yundashi-session.json"), sessBytes, 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}

	b, err := yundashi.StartBridge(dataDir)
	if err != nil {
		t.Fatalf("StartBridge: %v", err)
	}
	defer b.Close()

	client := &beeftv.MediaClient{
		BaseURL:       b.Origin(),
		APIKey:        "test-bridge-key",
		AllowHTTPTest: true,
	}
	var projected beeftv.MediaTask
	client.Project = func(_ context.Context, task beeftv.MediaTask) {
		projected = task
	}

	submitBody := `{"task_ref":"ref-cross-1","media_type":"video","model":"doubao-seedance-2.0-fast","input":{"prompt":"test"}}`
	postReq, _ := http.NewRequest(http.MethodPost, b.Origin()+"/v1/media/tasks", strings.NewReader(submitBody))
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set("Authorization", "Bearer test-bridge-key")
	postResp, err := http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatalf("POST /v1/media/tasks: %v", err)
	}
	_ = postResp.Body.Close()

	task, err := client.Query(context.Background(), "ref-cross-1", "video")
	if err != nil {
		t.Fatalf("client.Query: %v", err)
	}
	if task.Status != "failed" {
		t.Fatalf("task.Status = %q, want failed", task.Status)
	}
	if projected.UsageState == nil || *projected.UsageState != "failed" {
		t.Fatalf("projected.UsageState = %v, want failed", projected.UsageState)
	}
	if task.Error == nil || task.Error.UserMessage != "生成结果未通过内容安全审核，请调整提示词或参考图后重试" {
		t.Fatalf("unexpected task.Error: %+v", task.Error)
	}

	failure := generation.ClassifyError(task.Error)
	if failure.ServerMessage != "生成结果未通过内容安全审核，请调整提示词或参考图后重试" {
		t.Fatalf("ClassifyError ServerMessage = %q, want content safety Chinese message", failure.ServerMessage)
	}

	storedTask := model.Task{
		ID:             "local-task-1",
		Type:           "canvas_video",
		CreatedAt:      time.Now(),
		BeefUsageState: projected.UsageState,
	}
	outcome := mediaattempt.ClassifyFailedVideoQueryOutcome(storedTask, "failed", task.Error, time.Now())
	if outcome != localtask.RecoveryNoResult {
		t.Fatalf("ClassifyFailedVideoQueryOutcome = %q, want %q", outcome, localtask.RecoveryNoResult)
	}
}

func makeTestPNGBase64(t *testing.T, extraPaddingBytes int) string {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if extraPaddingBytes > 0 {
		buf.Write(make([]byte, extraPaddingBytes))
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestBridgeBase64AndGeminiInlineDataCrossLayerImageResult(t *testing.T) {
	smallB64 := makeTestPNGBase64(t, 0)
	largeB64 := makeTestPNGBase64(t, 6_500_000) // > 8.6MB base64 payload (> old 8MB LimitReader)

	var currentBody string
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/v1/modelsinfo/canvas" {
			_, _ = w.Write([]byte(`{"data":[{"id":"gemini-2.5-flash-image","type":"image","name":"Gemini Image"}]}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/images/generations" {
			_, _ = w.Write([]byte(currentBody))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer utoken.Close()

	dataDir := t.TempDir()
	contractPath := filepath.Join(dataDir, yundashi.RuntimeFileName)
	cfgBytes, _ := json.Marshal(map[string]any{
		"version":           1,
		"env":               "dev",
		"productName":       "PLAVO",
		"shortName":         "PLAVO",
		"appId":             "com.yundashi.canvas",
		"protocolScheme":    "yundashi-canvas",
		"artifactPrefix":    "YundashiCanvas",
		"dataDirName":       "YundashiCanvas",
		"runtimeDirName":    ".yundashi-canvas",
		"canvasBaseUrl":     utoken.URL,
		"insecure":          true,
		"utokenOnly":        true,
		"hideUpstreamLinks": true,
	})
	if err := os.WriteFile(contractPath, cfgBytes, 0o600); err != nil {
		t.Fatalf("write contract: %v", err)
	}
	yundashi.ResetForTest()
	t.Cleanup(yundashi.ResetForTest)
	t.Setenv("YUNCANVAS_RUNTIME_CONFIG", contractPath)
	sessBytes, _ := json.Marshal(map[string]any{
		"desktop_token":  "dt-test",
		"bridge_api_key": "test-bridge-key",
		"api_key":        "test-api-key",
		"user_id":        1,
		"username":       "test",
	})
	if err := os.WriteFile(filepath.Join(dataDir, "yundashi-session.json"), sessBytes, 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}

	b, err := yundashi.StartBridge(dataDir)
	if err != nil {
		t.Fatalf("StartBridge: %v", err)
	}
	defer b.Close()

	// Production-like MediaClient: AllowHTTPTest=false so validURLContext strictly rejects data: and 127.0.0.1!
	strictClient := &beeftv.MediaClient{
		BaseURL:       "https://plavo.yundashi.com",
		APIKey:        "test-bridge-key",
		AllowHTTPTest: false,
	}

	b64WithNewlines := smallB64[:12] + "\n" + smallB64[12:24] + "\r\n" + smallB64[24:]
	cases := []struct {
		name         string
		taskRef      string
		upstreamBody string
		wantOutputs  int
	}{
		{
			name:         "pure b64_json",
			taskRef:      "ref-b64-pure",
			upstreamBody: `{"data":[{"b64_json":"` + smallB64 + `"}]}`,
		},
		{
			name:         "prefixed b64_json",
			taskRef:      "ref-b64-prefixed",
			upstreamBody: `{"data":[{"b64_json":"data:image/png;base64,` + smallB64 + `"}]}`,
		},
		{
			name:         "multiline b64_json",
			taskRef:      "ref-b64-multiline",
			upstreamBody: `{"data":[{"b64_json":` + func() string { s, _ := json.Marshal(b64WithNewlines); return string(s) }() + `}]}`,
		},
		{
			name:         "url data URI",
			taskRef:      "ref-url-datauri",
			upstreamBody: `{"data":[{"url":"data:image/png;base64,` + smallB64 + `"}]}`,
		},
		{
			name:         "gemini inlineData",
			taskRef:      "ref-gemini-camel",
			upstreamBody: `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + smallB64 + `"}}]}}]}`,
		},
		{
			name:         "gemini inline_data",
			taskRef:      "ref-gemini-snake",
			upstreamBody: `{"candidates":[{"content":{"parts":[{"inline_data":{"mime_type":"image/png","data":"` + smallB64 + `"}}]}}]}`,
		},
		{
			name:         "large >8MB base64 PNG",
			taskRef:      "ref-b64-large",
			upstreamBody: `{"data":[{"b64_json":"` + largeB64 + `"}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			currentBody = tc.upstreamBody
			submitBody := `{"task_ref":"` + tc.taskRef + `","media_type":"image","model":"gemini-2.5-flash-image","input":{"prompt":"test"}}`
			postReq, _ := http.NewRequest(http.MethodPost, b.Origin()+"/v1/media/tasks", strings.NewReader(submitBody))
			postReq.Header.Set("Content-Type", "application/json")
			postReq.Header.Set("Authorization", "Bearer test-bridge-key")
			postResp, err := http.DefaultClient.Do(postReq)
			if err != nil {
				t.Fatalf("POST /v1/media/tasks: %v", err)
			}
			defer postResp.Body.Close()
			if postResp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", postResp.StatusCode)
			}
			var task beeftv.MediaTask
			if err := json.NewDecoder(postResp.Body).Decode(&task); err != nil {
				t.Fatalf("decode MediaTask: %v", err)
			}
			if len(task.Outputs) != 1 {
				t.Fatalf("task.Outputs len = %d, want 1", len(task.Outputs))
			}
			if task.Outputs[0].URL != "" {
				t.Fatalf("task.Outputs[0].URL must be empty for b64_json output (no DNS/hosts dependency), got %q", task.Outputs[0].URL)
			}
			if b64Meta, _ := task.Outputs[0].Metadata["b64_json"].(string); b64Meta == "" {
				t.Fatalf("task.Outputs[0].Metadata[b64_json] must be populated")
			}
			res, err := strictClient.Result(context.Background(), task, false)
			if err != nil {
				t.Fatalf("strictClient.ImageResult failed: %v", err)
			}
			imgs, _ := res["images"].([]map[string]string)
			if len(imgs) != 1 || !strings.HasPrefix(imgs[0]["dataUrl"], "data:image/png;base64,") {
				t.Fatalf("unexpected ImageResult images: %+v", res["images"])
			}
		})
	}

	t.Run("standard https url preserved", func(t *testing.T) {
		currentBody = `{"data":[{"url":"https://cdn.example.com/ok.png"}]}`
		submitBody := `{"task_ref":"ref-https-ok","media_type":"image","model":"doubao-seedream-4.0","input":{"prompt":"test"}}`
		postReq, _ := http.NewRequest(http.MethodPost, b.Origin()+"/v1/media/tasks", strings.NewReader(submitBody))
		postReq.Header.Set("Content-Type", "application/json")
		postReq.Header.Set("Authorization", "Bearer test-bridge-key")
		postResp, err := http.DefaultClient.Do(postReq)
		if err != nil {
			t.Fatalf("POST /v1/media/tasks: %v", err)
		}
		defer postResp.Body.Close()
		var task beeftv.MediaTask
		if err := json.NewDecoder(postResp.Body).Decode(&task); err != nil {
			t.Fatalf("decode MediaTask: %v", err)
		}
		if len(task.Outputs) != 1 || task.Outputs[0].URL != "https://cdn.example.com/ok.png" {
			t.Fatalf("expected https URL in task.Outputs, got %+v", task.Outputs)
		}
	})

	t.Run("full HTTP beeftv.MediaClient Submit + Get + Result for >8MB base64 PNG and Gemini inlineData", func(t *testing.T) {
		httpClient := &beeftv.MediaClient{
			BaseURL:       b.Origin(),
			APIKey:        "test-bridge-key",
			AllowHTTPTest: false,
			State:         noopMediaState{},
		}
		for _, sub := range []struct {
			name    string
			taskRef string
			body    string
		}{
			{
				name:    "large >8MB base64 PNG over HTTP",
				taskRef: "ref-http-large-b64",
				body:    `{"data":[{"b64_json":"` + largeB64 + `"}]}`,
			},
			{
				name:    "gemini inlineData over HTTP",
				taskRef: "ref-http-gemini-inline",
				body:    `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + smallB64 + `"}}]}}]}`,
			},
		} {
			t.Run(sub.name, func(t *testing.T) {
				currentBody = sub.body
				reqPayload := beeftv.MediaRequest{
					TaskRef:   sub.taskRef,
					MediaType: "image",
					Model:     "gemini-2.5-flash-image",
				}
				reqPayload.Input.Prompt = "test"
				res, err := httpClient.Execute(context.Background(), reqPayload, nil)
				if err != nil {
					t.Fatalf("httpClient.Execute failed: %v", err)
				}
				imgs, _ := res["images"].([]map[string]string)
				if len(imgs) != 1 || !strings.HasPrefix(imgs[0]["dataUrl"], "data:image/png;base64,") {
					t.Fatalf("unexpected Execute images: %+v", res["images"])
				}
				// Also verify Query + Result over real HTTP with >8MB payload
				task, err := httpClient.Query(context.Background(), sub.taskRef, "image")
				if err != nil {
					t.Fatalf("httpClient.Query failed: %v", err)
				}
				if len(task.Outputs) != 1 || task.Outputs[0].URL != "" {
					t.Fatalf("expected 1 output with empty URL, got %+v", task.Outputs)
				}
				res2, err := httpClient.Result(context.Background(), task, false)
				if err != nil {
					t.Fatalf("httpClient.Result failed: %v", err)
				}
				imgs2, _ := res2["images"].([]map[string]string)
				if len(imgs2) != 1 || !strings.HasPrefix(imgs2[0]["dataUrl"], "data:image/png;base64,") {
					t.Fatalf("unexpected Query->Result images: %+v", res2["images"])
				}
			})
		}
	})
}

type noopMediaState struct{}

func (noopMediaState) Sent(context.Context) (bool, error) { return false, nil }
func (noopMediaState) Begin(*http.Request) (bool, error)  { return false, nil }
