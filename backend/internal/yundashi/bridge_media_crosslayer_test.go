package yundashi_test

import (
	"context"
	"encoding/json"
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
	t.Setenv("YUNCANVAS_RUNTIME_CONFIG", contractPath)
	sessBytes, _ := json.Marshal(map[string]any{
		"desktop_token":    "dt-test",
		"bridge_api_key":   "test-bridge-key",
		"language_api_key": "test-lang-key",
		"video_api_key":    "test-video-key",
		"video_model":      "doubao-seedance-2.0-fast",
		"user_id":          1,
		"username":         "test",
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
