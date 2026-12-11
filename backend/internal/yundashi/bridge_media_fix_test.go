package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// 提交时上游 504（可能是 HTML 网关页）：查询必须收敛成 200 + 未确认终态，
// 不能继续 404，否则桌面端会每 2.5s 无限轮询。
func TestMediaSubmit504QueryConvergesToSubmissionUnknown(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = w.Write([]byte("<html><body>504 Gateway Timeout</body></html>"))
			return
		}
		t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})

	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-504","media_type":"video","model":"wan3.0-video","input":{"prompt":"test"}}`))
	subReq.Header.Set("Content-Type", "application/json")
	subRec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(subRec, subReq)
	if subRec.Code != http.StatusGatewayTimeout {
		t.Fatalf("submit status = %d, want 504, body = %s", subRec.Code, subRec.Body.String())
	}

	for attempt := 0; attempt < 2; attempt++ {
		qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-504?media_type=video", nil)
		qReq.SetPathValue("task_ref", "ref-504")
		qRec := httptest.NewRecorder()
		b.handleMediaTaskQuery(qRec, qReq)
		if qRec.Code != http.StatusOK {
			t.Fatalf("query status = %d, want 200, body = %s", qRec.Code, qRec.Body.String())
		}
		var resp struct {
			TaskRef   string `json:"task_ref"`
			MediaType string `json:"media_type"`
			Status    string `json:"status"`
			Error     struct {
				Code        string `json:"code"`
				Category    string `json:"category"`
				Message     string `json:"message"`
				UserMessage string `json:"user_message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(qRec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal query: %v", err)
		}
		if resp.TaskRef != "ref-504" || resp.MediaType != "video" || resp.Status != "failed" {
			t.Fatalf("unexpected terminal payload: %+v", resp)
		}
		// media_result_unknown 会被桌面端识别为 Pending → submission_unknown，不自动重提。
		if resp.Error.Code != "media_result_unknown" || resp.Error.Category != "upstream" {
			t.Fatalf("unexpected error object: %+v", resp.Error)
		}
		if !strings.Contains(resp.Error.Message, "504") {
			t.Fatalf("message should mention 504, got %q", resp.Error.Message)
		}
		if !strings.Contains(resp.Error.UserMessage, "核对") || !strings.Contains(resp.Error.UserMessage, "重复扣费") {
			t.Fatalf("user_message should ask to verify records, got %q", resp.Error.UserMessage)
		}
	}
}

// 4xx 拒单缓存不得回归：查询仍回放原始 400，而不是未确认终态。
func TestMediaSubmit4xxRejectionCacheReplaysOriginalError(t *testing.T) {
	const upstreamCode = "invalid_request"
	const upstreamMessage = "duration must be between 2 and 30"
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"` + upstreamCode + `","message":"` + upstreamMessage + `"}}`))
			return
		}
		t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-400","media_type":"video","model":"wan3.0-video","input":{"prompt":"test"},"options":{"seconds":1}}`))
	subReq.Header.Set("Content-Type", "application/json")
	subRec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(subRec, subReq)
	if subRec.Code != http.StatusBadRequest {
		t.Fatalf("submit status = %d, want 400, body = %s", subRec.Code, subRec.Body.String())
	}

	qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-400?media_type=video", nil)
	qReq.SetPathValue("task_ref", "ref-400")
	qRec := httptest.NewRecorder()
	b.handleMediaTaskQuery(qRec, qReq)
	if qRec.Code != http.StatusBadRequest {
		t.Fatalf("query status = %d, want 400（拒单缓存回放）, body = %s", qRec.Code, qRec.Body.String())
	}
	if !strings.Contains(qRec.Body.String(), upstreamCode) || !strings.Contains(qRec.Body.String(), upstreamMessage) {
		t.Fatalf("query body should replay upstream rejection, got %s", qRec.Body.String())
	}
}

func newUploadTestBridge(t *testing.T, utokenURL string) *Bridge {
	t.Helper()
	b := newTestBridge(t, utokenURL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	u, err := url.Parse(utokenURL)
	if err != nil {
		t.Fatalf("parse utoken url: %v", err)
	}
	// 预置会话 Cookie，避免 401 刷新逻辑把请求导向 /api/desktop-auth/session。
	b.jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "ok", Path: "/"}})
	return b
}

func putUploadData(b *Bridge, id, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/v1/media/uploads/"+id+"/data?token="+token, bytes.NewBufferString("png-data"))
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	b.handleUploadData(rec, req)
	return rec
}

// 首次转发 502、第二次 200：短退避重试后直传应成功。
func TestUploadDataRetriesTransient502(t *testing.T) {
	var calls atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/pg/files/upload" {
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"bad gateway"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"file-1","content_url":"https://cdn.example.com/a.png"}`))
	}))
	defer utoken.Close()

	b := newUploadTestBridge(t, utoken.URL)
	ticket := &uploadTicket{ID: "tk-1", Token: "tok-1", Kind: "image", Mime: "image/png", Bytes: 8}
	b.mu.Lock()
	b.uploads[ticket.ID] = ticket
	b.mu.Unlock()

	rec := putUploadData(b, "tk-1", "tok-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2（502 后重试一次成功）", got)
	}
	b.mu.RLock()
	url := ticket.ContentURL
	b.mu.RUnlock()
	if url != "https://cdn.example.com/a.png" {
		t.Fatalf("ContentURL = %q", url)
	}
}

// 连续 502：真实失败要透出 storage_put_failed（不是 400 invalid_params），
// 且票据不能被一次失败的 complete 消耗掉，补传后仍可继续。
func TestUploadDataExhaustedRetriesSurfaceStoragePutFailed(t *testing.T) {
	var calls atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/pg/files/upload" {
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"bad gateway"}`))
	}))
	defer utoken.Close()

	b := newUploadTestBridge(t, utoken.URL)
	ticket := &uploadTicket{ID: "tk-2", Token: "tok-2", Kind: "image", Mime: "image/png", Bytes: 8}
	b.mu.Lock()
	b.uploads[ticket.ID] = ticket
	b.mu.Unlock()

	rec := putUploadData(b, "tk-2", "tok-2")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("PUT status = %d, want 502, body = %s", rec.Code, rec.Body.String())
	}
	if got := calls.Load(); got != uploadForwardAttempts {
		t.Fatalf("upstream calls = %d, want %d", got, uploadForwardAttempts)
	}
	var putResp struct {
		Error struct {
			Code        string `json:"code"`
			UserMessage string `json:"user_message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &putResp); err != nil {
		t.Fatalf("unmarshal PUT: %v", err)
	}
	if putResp.Error.Code != "storage_put_failed" || !strings.Contains(putResp.Error.UserMessage, "存储直传失败") {
		t.Fatalf("unexpected PUT error: %+v", putResp.Error)
	}

	complete := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/uploads/complete", bytes.NewBufferString(`{"ticket":"tk-2.tok-2"}`))
		rec := httptest.NewRecorder()
		b.handleUploadComplete(rec, req)
		return rec
	}
	for attempt := 0; attempt < 2; attempt++ {
		rec := complete()
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("complete status = %d, want 400, body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "media_upload_incomplete") {
			t.Fatalf("complete should return media_upload_incomplete, got %s", rec.Body.String())
		}
	}
	b.mu.RLock()
	_, kept := b.uploads["tk-2"]
	b.mu.RUnlock()
	if !kept {
		t.Fatal("直传未成功时票据必须保留，否则补传无法完成")
	}
}
