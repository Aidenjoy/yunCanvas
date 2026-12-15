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
	"time"
)

func submitMediaTaskReq(t *testing.T, b *Bridge, taskRef string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(
		`{"task_ref":"`+taskRef+`","media_type":"video","model":"kling-v2","input":{"prompt":"test"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(rec, req)
	return rec
}

func queryMediaTaskReq(t *testing.T, b *Bridge, taskRef string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/"+taskRef+"?media_type=video", nil)
	req.SetPathValue("task_ref", taskRef)
	rec := httptest.NewRecorder()
	b.handleMediaTaskQuery(rec, req)
	return rec
}

type queryEnvelope struct {
	TaskRef    string         `json:"task_ref"`
	MediaType  string         `json:"media_type"`
	Status     string         `json:"status"`
	UsageState string         `json:"usage_state"`
	Error      map[string]any `json:"error"`
}

func decodeQueryEnvelope(t *testing.T, rec *httptest.ResponseRecorder) queryEnvelope {
	t.Helper()
	var env queryEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal query body %q: %v", rec.Body.String(), err)
	}
	return env
}

// 提交阶段拿不到上游确认（502、无信封 429、连接中断、2xx 无任务号）时，
// 按同一 task_ref 查询必须收敛成 200 + failed + media_result_unknown：
// 桌面端据此结束 2.5s 轮询，又不会误判成「确定失败、可以重新生成」。
func TestMediaSubmitUnconfirmedMatrixConvergesOnQuery(t *testing.T) {
	var upstreamVideoCalls atomic.Int32

	cases := []struct {
		name             string
		handler          http.HandlerFunc
		wantSubmitStatus int
		wantSubmitCode   string
		wantContentType  string // 期望提交响应 Content-Type 的子串
		wantQueryMessage string // 期望查询 error.message 的子串
	}{
		{
			name: "gateway_502_json",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":{"code":"bad_gateway","message":"upstream connect error"}}`))
			},
			wantSubmitStatus: http.StatusBadGateway,
			wantContentType:  "application/json",
			wantQueryMessage: "HTTP 502",
		},
		{
			name: "gateway_502_html",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte("<html><body>502 Bad Gateway</body></html>"))
			},
			wantSubmitStatus: http.StatusBadGateway,
			wantContentType:  "text/html",
			wantQueryMessage: "HTTP 502",
		},
		{
			name: "rate_limit_without_envelope",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte("too many requests"))
			},
			wantSubmitStatus: http.StatusTooManyRequests,
			wantSubmitCode:   "rate_limited",
			wantContentType:  "application/json",
			wantQueryMessage: "HTTP 429",
		},
		{
			name: "connection_dropped",
			handler: func(w http.ResponseWriter, r *http.Request) {
				hijacker, ok := w.(http.Hijacker)
				if !ok {
					t.Fatalf("response writer is not a hijacker")
				}
				conn, _, err := hijacker.Hijack()
				if err != nil {
					t.Fatalf("hijack: %v", err)
				}
				_ = conn.Close()
			},
			wantSubmitStatus: http.StatusServiceUnavailable,
			wantSubmitCode:   "media_submit_unconfirmed",
			wantContentType:  "application/json",
			wantQueryMessage: "连接中断",
		},
		{
			name: "accepted_without_task_id",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"queued"}`))
			},
			wantSubmitStatus: http.StatusOK,
			wantContentType:  "application/json",
			wantQueryMessage: "未提供任务编号",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			upstreamVideoCalls.Store(0)
			utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
					upstreamVideoCalls.Add(1)
					tc.handler(w, r)
					return
				}
				t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
			}))
			defer utoken.Close()

			b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
			taskRef := "ref-" + tc.name

			subRec := submitMediaTaskReq(t, b, taskRef)
			if subRec.Code != tc.wantSubmitStatus {
				t.Fatalf("submit status = %d, want %d, body = %s", subRec.Code, tc.wantSubmitStatus, subRec.Body.String())
			}
			if tc.wantSubmitCode != "" {
				var sub struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal(subRec.Body.Bytes(), &sub); err != nil {
					t.Fatalf("unmarshal submit body %q: %v", subRec.Body.String(), err)
				}
				if sub.Error.Code != tc.wantSubmitCode {
					t.Fatalf("submit error.code = %q, want %q", sub.Error.Code, tc.wantSubmitCode)
				}
			}
			if ct := subRec.Header().Get("Content-Type"); !strings.Contains(strings.ToLower(ct), tc.wantContentType) {
				t.Fatalf("submit Content-Type = %q, want substring %q（HTML 网关页不能被贴成 JSON）", ct, tc.wantContentType)
			}

			// 查询两次：收敛结果必须稳定，不能第一次 200、第二次又 404。
			for attempt := 0; attempt < 2; attempt++ {
				qRec := queryMediaTaskReq(t, b, taskRef)
				if qRec.Code != http.StatusOK {
					t.Fatalf("query #%d status = %d, want 200, body = %s", attempt+1, qRec.Code, qRec.Body.String())
				}
				env := decodeQueryEnvelope(t, qRec)
				if env.TaskRef != taskRef || env.MediaType != "video" || env.Status != "failed" {
					t.Fatalf("query #%d payload = %+v", attempt+1, env)
				}
				if code, _ := env.Error["code"].(string); code != "media_result_unknown" {
					t.Fatalf("query #%d error.code = %q, want media_result_unknown: %+v", attempt+1, code, env.Error)
				}
				if env.UsageState != "" {
					t.Fatalf("query #%d 结论未知不得写 usage_state: %+v", attempt+1, env)
				}
				message, _ := env.Error["message"].(string)
				if !strings.Contains(message, tc.wantQueryMessage) {
					t.Fatalf("query #%d message = %q, want substring %q", attempt+1, message, tc.wantQueryMessage)
				}
				if userMessage, _ := env.Error["user_message"].(string); !strings.Contains(userMessage, "重复扣费") {
					t.Fatalf("query #%d user_message 应提示避免重复扣费, got %q", attempt+1, userMessage)
				}
			}

			if got := upstreamVideoCalls.Load(); got != 1 {
				t.Fatalf("upstream submit calls = %d, want 1（查询不得重发提交）", got)
			}
		})
	}
}

// 提交侧 401/402/403 是「提交那一刻」的鉴权/余额状态，不能进 30 分钟拒单缓存，
// 否则用户充值或重新登录后，同一个 task_ref 的补交会一直回放旧结论。
func TestMediaSubmitAuthRejectionNotCachedAndResubmits(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden} {
		status := status
		slug := strings.ReplaceAll(http.StatusText(status), " ", "-")
		t.Run(slug, func(t *testing.T) {
			var calls atomic.Int32
			utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/videos" {
					t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
				}
				if calls.Add(1) == 1 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"error":{"code":"session_expired","message":"登录状态已失效"}}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"vid-retry-` + slug + `","status":"queued"}`))
			}))
			defer utoken.Close()

			b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
			taskRef := "ref-auth-" + slug

			subRec := submitMediaTaskReq(t, b, taskRef)
			if subRec.Code != status {
				t.Fatalf("first submit status = %d, want %d, body = %s", subRec.Code, status, subRec.Body.String())
			}
			if _, found := b.lookupMediaResult(taskRef, true); found {
				t.Fatal("401/402/403 不得写入终态拒单缓存")
			}

			// 没有缓存、没有 binding、也没有未确认标记：查询只能回 404，
			// 不能回放刚才的鉴权失败。
			qRec := queryMediaTaskReq(t, b, taskRef)
			if qRec.Code != http.StatusNotFound {
				t.Fatalf("query status = %d, want 404（无缓存回放）, body = %s", qRec.Code, qRec.Body.String())
			}
			if !strings.Contains(qRec.Body.String(), "media_task_not_found") {
				t.Fatalf("query body = %s, want media_task_not_found", qRec.Body.String())
			}

			// 同一个 task_ref 再次提交必须真正打到上游。
			retryRec := submitMediaTaskReq(t, b, taskRef)
			if retryRec.Code != http.StatusOK {
				t.Fatalf("retry submit status = %d, want 200, body = %s", retryRec.Code, retryRec.Body.String())
			}
			if got := calls.Load(); got != 2 {
				t.Fatalf("upstream submit calls = %d, want 2（补交必须重新提交）", got)
			}
			if binding, ok := b.lookupMediaTaskBinding(taskRef); !ok || binding.UpstreamTaskID == "" {
				t.Fatalf("retry submit should bind upstream task id, got %+v ok=%v", binding, ok)
			}
		})
	}
}

// 本地 Key 解析失败时绝不能发一个没有 Authorization 的提交：既会白跑一次上游，
// 也可能被上游当成匿名请求。这里断言返回 400 local_key_unavailable 且上游零调用。
func TestMediaSubmitKeyUnavailableReturns400WithoutUpstreamCall(t *testing.T) {
	var (
		tokenCalls atomic.Int32
		videoCalls atomic.Int32
	)
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/token/":
			tokenCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"message":"token service down"}`))
		case r.URL.Path == "/v1/videos":
			videoCalls.Add(1)
			t.Fatalf("Key 不可用时不得提交上游")
		default:
			t.Fatalf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer utoken.Close()

	b := newUploadTestBridge(t, utoken.URL)
	b.keys = newKeyPool(b)

	rec := submitMediaTaskReq(t, b, "ref-key-down")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("submit status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Error struct {
			Code        string `json:"code"`
			Category    string `json:"category"`
			UserMessage string `json:"user_message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal submit: %v", err)
	}
	if resp.Error.Code != "local_key_unavailable" || resp.Error.Category != "auth" {
		t.Fatalf("unexpected error envelope: %+v", resp.Error)
	}
	if !strings.Contains(resp.Error.UserMessage, "视频密钥") {
		t.Fatalf("user_message 应说明缺少视频密钥, got %q", resp.Error.UserMessage)
	}
	if tokenCalls.Load() != 0 {
		t.Fatalf("不应再调用 /api/token/*, got %d", tokenCalls.Load())
	}
	if videoCalls.Load() != 0 {
		t.Fatalf("上游提交调用 = %d, want 0", videoCalls.Load())
	}
}

// 查询阶段 200 但响应不是 JSON（WAF 拦截页/登录页）必须计入连续故障阈值，
// 否则每次只回 502/503 而不收敛，桌面端会永远 2.5s 轮询。
func TestMediaTaskQueryNonJSON200ConvergesAfterThreshold(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html><body>login</body></html>"))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref-html", UpstreamTaskID: "vid", MediaType: "video"})

	for i := 1; i <= mediaQueryFaultThreshold; i++ {
		qRec := queryMediaTaskReq(t, b, "ref-html")
		if i < mediaQueryFaultThreshold {
			if qRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("poll %d status = %d, want 503（阈值内继续轮询）, body = %s", i, qRec.Code, qRec.Body.String())
			}
			var retry struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(qRec.Body.Bytes(), &retry); err != nil {
				t.Fatalf("poll %d unmarshal: %v", i, err)
			}
			if retry.Error.Code != "invalid_upstream_response" {
				t.Fatalf("poll %d error.code = %q", i, retry.Error.Code)
			}
			continue
		}
		if qRec.Code != http.StatusOK {
			t.Fatalf("threshold poll status = %d, want 200, body = %s", qRec.Code, qRec.Body.String())
		}
		env := decodeQueryEnvelope(t, qRec)
		if env.Status != "failed" {
			t.Fatalf("threshold status = %q, want failed", env.Status)
		}
		if code, _ := env.Error["code"].(string); code != "media_result_unknown" {
			t.Fatalf("threshold error.code = %q, want media_result_unknown", code)
		}
		if env.UsageState != "" {
			t.Fatalf("结论未知不得写 usage_state: %+v", env)
		}
	}
	if _, found := b.lookupMediaResult("ref-html", true); found {
		t.Fatal("结论未知不得写入终态缓存")
	}
}

// 查询连接被重置同样计入阈值：前 7 次可重试，第 8 次收敛为结论未知。
func TestMediaTaskQueryTransportFailureConvergesAfterThreshold(t *testing.T) {
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Fatalf("response writer is not a hijacker")
		}
		conn, _, err := hijacker.Hijack()
		if err != nil {
			t.Fatalf("hijack: %v", err)
		}
		_ = conn.Close()
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref-drop", UpstreamTaskID: "vid", MediaType: "video"})

	for i := 1; i <= mediaQueryFaultThreshold; i++ {
		qRec := queryMediaTaskReq(t, b, "ref-drop")
		if i < mediaQueryFaultThreshold {
			if qRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("poll %d status = %d, want 503, body = %s", i, qRec.Code, qRec.Body.String())
			}
			continue
		}
		if qRec.Code != http.StatusOK {
			t.Fatalf("threshold poll status = %d, want 200, body = %s", qRec.Code, qRec.Body.String())
		}
		env := decodeQueryEnvelope(t, qRec)
		if env.Status != "failed" {
			t.Fatalf("threshold status = %q, want failed", env.Status)
		}
		if code, _ := env.Error["code"].(string); code != "media_result_unknown" {
			t.Fatalf("threshold error.code = %q, want media_result_unknown", code)
		}
	}
}

// 「上游已完成但没给结果地址」既不能当成功（不能写 usage_state=completed），
// 也不能缓存 30 分钟，否则桌面端会在同一个空结果上打转。
func TestMediaTaskCompletedWithoutURLIsNeitherCachedNorBillable(t *testing.T) {
	var calls atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"vid","status":"completed"}`))
	}))
	defer utoken.Close()

	b := newTestBridge(t, utoken.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	_ = b.saveMediaTaskBinding(mediaTaskBinding{TaskRef: "ref-empty", UpstreamTaskID: "vid", MediaType: "video"})

	for i := 1; i <= mediaQueryFaultThreshold; i++ {
		qRec := queryMediaTaskReq(t, b, "ref-empty")
		if _, found := b.lookupMediaResult("ref-empty", true); found {
			t.Fatalf("poll %d: 空结果不得写入终态缓存", i)
		}
		if i < mediaQueryFaultThreshold {
			if qRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("poll %d status = %d, want 503, body = %s", i, qRec.Code, qRec.Body.String())
			}
			var retry struct {
				Status     string `json:"status"`
				UsageState string `json:"usage_state"`
				Error      struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(qRec.Body.Bytes(), &retry); err != nil {
				t.Fatalf("poll %d unmarshal: %v", i, err)
			}
			if retry.Error.Code != "media_result_incomplete" {
				t.Fatalf("poll %d error.code = %q, want media_result_incomplete", i, retry.Error.Code)
			}
			if retry.UsageState == "completed" || retry.Status == "completed" {
				t.Fatalf("poll %d 不得把空结果报成 completed: %s", i, qRec.Body.String())
			}
			continue
		}
		if qRec.Code != http.StatusOK {
			t.Fatalf("threshold poll status = %d, want 200, body = %s", qRec.Code, qRec.Body.String())
		}
		env := decodeQueryEnvelope(t, qRec)
		if code, _ := env.Error["code"].(string); code != "media_result_unknown" {
			t.Fatalf("threshold error.code = %q, want media_result_unknown", code)
		}
		if env.UsageState != "" {
			t.Fatalf("结论未知不得写 usage_state: %+v", env)
		}
	}
	if got := calls.Load(); got != int32(mediaQueryFaultThreshold) {
		t.Fatalf("upstream query calls = %d, want %d", got, mediaQueryFaultThreshold)
	}
}

// zeroReader 用于构造超限上传，避免在测试里真的分配 100MB 内存。
type zeroReader struct {
	remaining int64
}

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > z.remaining {
		n = int(z.remaining)
	}
	for i := 0; i < n; i++ {
		p[i] = 0
	}
	z.remaining -= int64(n)
	return n, nil
}

func putUploadDataRaw(b *Bridge, id, token string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/v1/media/uploads/"+id+"/data?token="+token, body)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	b.handleUploadData(rec, req)
	return rec
}

func uploadErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal upload error %q: %v", rec.Body.String(), err)
	}
	return resp.Error.Code
}

// 上传前置校验：超限、空内容、字节数不符、摘要不符都必须显式拒绝，
// 不能把半张图当成完整素材转发给上游。
func TestUploadDataRejectsInvalidPayload(t *testing.T) {
	cases := []struct {
		name     string
		ticket   *uploadTicket
		body     func() io.Reader
		wantCode int
		wantMsg  string
	}{
		{
			name:     "oversize",
			ticket:   &uploadTicket{ID: "tk-big", Token: "tok", Kind: "image", Mime: "image/png"},
			body:     func() io.Reader { return &zeroReader{remaining: maxUploadTicketBytes + 1} },
			wantCode: http.StatusRequestEntityTooLarge,
			wantMsg:  "上限",
		},
		{
			name:     "empty_body",
			ticket:   &uploadTicket{ID: "tk-empty", Token: "tok", Kind: "image", Mime: "image/png"},
			body:     func() io.Reader { return bytes.NewReader(nil) },
			wantCode: http.StatusBadRequest,
			wantMsg:  "为空",
		},
		{
			name:     "declared_bytes_mismatch",
			ticket:   &uploadTicket{ID: "tk-bytes", Token: "tok", Kind: "image", Mime: "image/png", Bytes: 9},
			body:     func() io.Reader { return bytes.NewReader([]byte("png-data")) },
			wantCode: http.StatusBadRequest,
			wantMsg:  "字节数",
		},
		{
			name: "sha256_mismatch",
			ticket: &uploadTicket{ID: "tk-sha", Token: "tok", Kind: "image", Mime: "image/png",
				SHA256: "0000000000000000000000000000000000000000000000000000000000000000"},
			body:     func() io.Reader { return bytes.NewReader([]byte("png-data")) },
			wantCode: http.StatusBadRequest,
			wantMsg:  "摘要",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer utoken.Close()

			b := newUploadTestBridge(t, utoken.URL)
			tc.ticket.CreatedAt = time.Now()
			b.mu.Lock()
			b.uploads[tc.ticket.ID] = tc.ticket
			b.mu.Unlock()

			rec := putUploadDataRaw(b, tc.ticket.ID, tc.ticket.Token, tc.body())
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d, body = %s", rec.Code, tc.wantCode, rec.Body.String())
			}
			if code := uploadErrorCode(t, rec); code != "media_upload_incomplete" {
				t.Fatalf("error.code = %q, want media_upload_incomplete", code)
			}
			if !strings.Contains(rec.Body.String(), tc.wantMsg) {
				t.Fatalf("body = %s, want message containing %q", rec.Body.String(), tc.wantMsg)
			}
			if upstreamCalls.Load() != 0 {
				t.Fatalf("upstream calls = %d, want 0", upstreamCalls.Load())
			}
		})
	}
}

// resume/abort 必须校验 token：否则任何客户端都能删掉别人的上传票据。
func TestUploadResumeAndAbortRequireValidToken(t *testing.T) {
	var upstreamCalls atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer utoken.Close()

	b := newUploadTestBridge(t, utoken.URL)
	ticket := &uploadTicket{ID: "tk-keep", Token: "tok-good", Kind: "image", Mime: "image/png", CreatedAt: time.Now()}
	b.mu.Lock()
	b.uploads[ticket.ID] = ticket
	b.mu.Unlock()

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		switch path {
		case "/v1/media/uploads/resume":
			b.handleUploadResume(rec, req)
		case "/v1/media/uploads/abort":
			b.handleUploadAbort(rec, req)
		default:
			t.Fatalf("unexpected path %s", path)
		}
		return rec
	}

	resumeRec := post("/v1/media/uploads/resume", `{"ticket":"tk-keep.tok-wrong"}`)
	if resumeRec.Code != http.StatusNotFound {
		t.Fatalf("resume status = %d, want 404, body = %s", resumeRec.Code, resumeRec.Body.String())
	}
	abortRec := post("/v1/media/uploads/abort", `{"ticket":"tk-keep.tok-wrong"}`)
	if abortRec.Code != http.StatusNotFound {
		t.Fatalf("abort status = %d, want 404, body = %s", abortRec.Code, abortRec.Body.String())
	}
	b.mu.RLock()
	_, kept := b.uploads["tk-keep"]
	b.mu.RUnlock()
	if !kept {
		t.Fatal("错误 token 不得删除票据")
	}

	okResume := post("/v1/media/uploads/resume", `{"ticket":"tk-keep.tok-good"}`)
	if okResume.Code != http.StatusOK {
		t.Fatalf("resume status = %d, want 200, body = %s", okResume.Code, okResume.Body.String())
	}
	okAbort := post("/v1/media/uploads/abort", `{"ticket":"tk-keep.tok-good"}`)
	if okAbort.Code != http.StatusOK {
		t.Fatalf("abort status = %d, want 200, body = %s", okAbort.Code, okAbort.Body.String())
	}
	b.mu.RLock()
	_, stillThere := b.uploads["tk-keep"]
	b.mu.RUnlock()
	if stillThere {
		t.Fatal("合法 abort 必须删除票据")
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("upstream calls = %d, want 0（仅票据操作）", upstreamCalls.Load())
	}
}

// 过期票据必须按「上传未完成」拒绝并顺手清理，避免 uploads 只增不减。
func TestUploadTicketExpiresAndIsPruned(t *testing.T) {
	var upstreamCalls atomic.Int32
	utoken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer utoken.Close()

	b := newUploadTestBridge(t, utoken.URL)
	ticket := &uploadTicket{ID: "tk-old", Token: "tok-old", Kind: "image", Mime: "image/png",
		CreatedAt: time.Now().Add(-uploadTicketTTL - time.Minute)}
	b.mu.Lock()
	b.uploads[ticket.ID] = ticket
	b.mu.Unlock()

	rec := putUploadDataRaw(b, "tk-old", "tok-old", bytes.NewReader([]byte("png-data")))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401, body = %s", rec.Code, rec.Body.String())
	}
	if code := uploadErrorCode(t, rec); code != "media_upload_incomplete" {
		t.Fatalf("error.code = %q, want media_upload_incomplete", code)
	}
	b.mu.RLock()
	_, kept := b.uploads["tk-old"]
	b.mu.RUnlock()
	if kept {
		t.Fatal("过期票据应被清理")
	}

	complete := httptest.NewRequest(http.MethodPost, "/v1/media/uploads/complete", bytes.NewBufferString(`{"ticket":"tk-old.tok-old"}`))
	completeRec := httptest.NewRecorder()
	b.handleUploadComplete(completeRec, complete)
	if completeRec.Code != http.StatusBadRequest {
		t.Fatalf("complete status = %d, want 400, body = %s", completeRec.Code, completeRec.Body.String())
	}
	if code := uploadErrorCode(t, completeRec); code != "media_upload_incomplete" {
		t.Fatalf("complete error.code = %q, want media_upload_incomplete", code)
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("upstream calls = %d, want 0（过期票据直接拒绝）", upstreamCalls.Load())
	}
}
