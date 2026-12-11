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

// 提交 504 之后按同一个 task_ref 二次 POST：必须命中「未确认」短路，回
// 200 + failed + media_result_unknown，且绝不能再打一次上游（否则就是重复生成）。
func TestMediaSubmitReplaysUnconfirmedWithoutSecondUpstreamCall(t *testing.T) {
	var calls atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" {
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = w.Write([]byte("<html><body>504 Gateway Timeout</body></html>"))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	const body = `{"task_ref":"img-unconfirmed-1","media_type":"image","model":"doubao-seedream-5-0","input":{"prompt":"p"}}`

	first := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	b.handleMediaTaskSubmit(first, req)
	if first.Code != http.StatusGatewayTimeout {
		t.Fatalf("first submit status = %d, want 504, body = %s", first.Code, first.Body.String())
	}

	second := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(body))
	req2.Header.Set("Content-Type", "application/json")
	b.handleMediaTaskSubmit(second, req2)
	if second.Code != http.StatusOK {
		t.Fatalf("second submit status = %d, want 200, body = %s", second.Code, second.Body.String())
	}
	var resp struct {
		TaskRef    string `json:"task_ref"`
		Status     string `json:"status"`
		UsageState string `json:"usage_state"`
		Error      struct {
			Code     string `json:"code"`
			Category string `json:"category"`
		} `json:"error"`
	}
	if err := json.Unmarshal(second.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal second submit: %v", err)
	}
	if resp.TaskRef != "img-unconfirmed-1" || resp.Status != "failed" {
		t.Fatalf("unexpected terminal payload: %+v", resp)
	}
	if resp.Error.Code != "media_result_unknown" || resp.Error.Category != "upstream" {
		t.Fatalf("unexpected error object: %+v", resp.Error)
	}
	if resp.UsageState != "" {
		t.Fatalf("未确认终态不能写 usage_state，got %q", resp.UsageState)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1（二次提交必须被未确认记录短路）", got)
	}
}

// 未确认记录必须落盘：桥重启后同一个 task_ref 的 GET/POST 仍收敛，且不重投上游。
func TestMediaUnconfirmedSurvivesBridgeRestart(t *testing.T) {
	var calls atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" {
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = w.Write([]byte("<html>504</html>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn/out.png"}]}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	const oldRef = "img-restart-1"
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"`+oldRef+`","media_type":"image","model":"doubao-seedream-5-0","input":{"prompt":"p"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("submit status = %d, want 504, body = %s", rec.Code, rec.Body.String())
	}

	// 模拟重启：同一 dataDir 上的新 Bridge 只做启动加载。
	restarted := &Bridge{
		contract: b.contract,
		dataDir:  b.dataDir,
		jar:      b.jar,
		session:  b.session,
		pending:  make(map[string]*pendingAuth),
		uploads:  make(map[string]*uploadTicket),
	}
	if err := restarted.loadMediaSubmitUnconfirmed(); err != nil {
		t.Fatalf("loadMediaSubmitUnconfirmed: %v", err)
	}

	qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/"+oldRef+"?media_type=image", nil)
	qReq.SetPathValue("task_ref", oldRef)
	qRec := httptest.NewRecorder()
	restarted.handleMediaTaskQuery(qRec, qReq)
	if qRec.Code != http.StatusOK || !strings.Contains(qRec.Body.String(), "media_result_unknown") {
		t.Fatalf("restart query = %d %s, want 200 + media_result_unknown", qRec.Code, qRec.Body.String())
	}

	again := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"`+oldRef+`","media_type":"image","model":"doubao-seedream-5-0","input":{"prompt":"p"}}`))
	req2.Header.Set("Content-Type", "application/json")
	restarted.handleMediaTaskSubmit(again, req2)
	if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), "media_result_unknown") {
		t.Fatalf("restart submit = %d %s, want 200 + media_result_unknown", again.Code, again.Body.String())
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1（重启后不得重投）", got)
	}

	// 新的 task_ref 不受影响，正常提交。
	fresh := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"img-restart-2","media_type":"image","model":"doubao-seedream-5-0","input":{"prompt":"p"}}`))
	req3.Header.Set("Content-Type", "application/json")
	restarted.handleMediaTaskSubmit(fresh, req3)
	if fresh.Code != http.StatusOK {
		t.Fatalf("fresh submit status = %d, body = %s", fresh.Code, fresh.Body.String())
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2（新编号必须真正提交）", got)
	}
}

// 三类上传失败必须能从文案区分：连接层断连、上游非 200、200 但缺素材地址。
func TestUploadFailureMessagesDistinguishCause(t *testing.T) {
	newTicket := func(b *Bridge, id string) {
		b.mu.Lock()
		b.uploads[id] = &uploadTicket{ID: id, Token: "tok-" + id, Kind: "image", Mime: "image/png", Bytes: 8}
		b.mu.Unlock()
	}
	errorOf := func(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
		t.Helper()
		var parsed struct {
			Error struct {
				Code        string `json:"code"`
				UserMessage string `json:"user_message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("unmarshal upload error: %v (body=%s)", err, rec.Body.String())
		}
		return parsed.Error.Code, parsed.Error.UserMessage
	}

	t.Run("connection_dropped", func(t *testing.T) {
		var calls atomic.Int32
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Fatalf("hijack unsupported")
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
			}
			_ = conn.Close()
		}))
		defer utoken.Close()

		b := newUploadTestBridge(t, utoken.URL)
		newTicket(b, "tk-conn")
		rec := putUploadData(b, "tk-conn", "tok-tk-conn")
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502, body = %s", rec.Code, rec.Body.String())
		}
		code, message := errorOf(t, rec)
		if code != "storage_put_failed" || !strings.Contains(message, "连接上游超时或中断") {
			t.Fatalf("unexpected error: %s %s", code, message)
		}
		if got := calls.Load(); got != uploadForwardAttempts {
			t.Fatalf("attempts = %d, want %d", got, uploadForwardAttempts)
		}
	})

	t.Run("upstream_status", func(t *testing.T) {
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"bad gateway"}`))
		}))
		defer utoken.Close()

		b := newUploadTestBridge(t, utoken.URL)
		newTicket(b, "tk-status")
		rec := putUploadData(b, "tk-status", "tok-tk-status")
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502, body = %s", rec.Code, rec.Body.String())
		}
		_, message := errorOf(t, rec)
		if !strings.Contains(message, "HTTP 502") || !strings.Contains(message, "已尝试") {
			t.Fatalf("状态码类失败文案不可区分: %s", message)
		}
	})

	t.Run("missing_content_url", func(t *testing.T) {
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"file-1"}`))
		}))
		defer utoken.Close()

		b := newUploadTestBridge(t, utoken.URL)
		newTicket(b, "tk-nourl")
		rec := putUploadData(b, "tk-nourl", "tok-tk-nourl")
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502, body = %s", rec.Code, rec.Body.String())
		}
		_, message := errorOf(t, rec)
		if !strings.Contains(message, "未返回素材地址") {
			t.Fatalf("缺地址类失败文案不可区分: %s", message)
		}
	})

	// 4xx 是确定性拒绝：只发一次，不再用重试把等待拖长。
	t.Run("4xx_not_retried", func(t *testing.T) {
		var calls atomic.Int32
		utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid file"}}`))
		}))
		defer utoken.Close()

		b := newUploadTestBridge(t, utoken.URL)
		newTicket(b, "tk-4xx")
		rec := putUploadData(b, "tk-4xx", "tok-tk-4xx")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("attempts = %d, want 1（4xx 不重试）", got)
		}
	})
}
