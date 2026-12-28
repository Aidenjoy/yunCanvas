package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func setupPointsTestRouter(t *testing.T, baseURL string) (*gin.Engine, *Bridge) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	b := &Bridge{
		dataDir: t.TempDir(),
		contract: RuntimeContract{
			CanvasBaseURL: baseURL,
		},
		httpClient: &http.Client{},
	}
	r := gin.New()
	api := r.Group("/api")
	registerPointsRoutes(api, b)
	return r, b
}

func TestPointsV12MockPanelOrderDetailsAndExport(t *testing.T) {
	t.Setenv(envPointsMock, "1")
	t.Setenv(envPointsMockScenario, "normal")

	r, _ := setupPointsTestRouter(t, "https://canvas.yundashi.com")

	// 1. Panel
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/panel", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("panel expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var panelResp struct {
		Success bool            `json:"success"`
		Data    PointsPanelData `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &panelResp); err != nil || !panelResp.Success {
		t.Fatalf("invalid panel response: %v / %s", err, w.Body.String())
	}
	if panelResp.Data.Balance.Total != "1980" || panelResp.Data.Balance.Free != "100" || panelResp.Data.Balance.Member != "1200" || panelResp.Data.Balance.Recharge != "680" {
		t.Fatalf("unexpected string balances: %+v", panelResp.Data.Balance)
	}
	if panelResp.Data.Zone != "Asia/Shanghai" || panelResp.Data.ServerTime <= 0 {
		t.Fatalf("unexpected zone/server_time: %+v", panelResp.Data)
	}
	if strings.Join(panelResp.Data.Order, ",") != "free,member,recharge" {
		t.Fatalf("unexpected default order: %v", panelResp.Data.Order)
	}

	// 2. PUT order (with member bucket, rejecting legacy membership)
	badOrder := bytes.NewBufferString(`{"order":["free","membership","recharge"]}`)
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/yundashi/points/order", badOrder)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for legacy membership bucket, got %d", w.Code)
	}

	goodOrder := bytes.NewBufferString(`{"order":["recharge","member","free"]}`)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/yundashi/points/order", goodOrder)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for PUT order, got %d: %s", w.Code, w.Body.String())
	}

	// 3. Spent details (debit & refund with original_id)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/details?tab=spent&task_type=video&page=1&page_size=20", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("spent details expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var detailsResp struct {
		Success bool              `json:"success"`
		Data    PointsDetailsData `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detailsResp); err != nil || !detailsResp.Success {
		t.Fatalf("invalid details response: %v", err)
	}
	if len(detailsResp.Data.Items) < 2 {
		t.Fatalf("expected debit and refund items, got %d", len(detailsResp.Data.Items))
	}
	var sawDebit, sawRefund bool
	for _, item := range detailsResp.Data.Items {
		if item.Action == "debit" {
			sawDebit = true
		}
		if item.Action == "refund" && item.OriginalID != "" {
			sawRefund = true
		}
	}
	if !sawDebit || !sawRefund {
		t.Fatalf("expected both debit and refund with original_id, got %+v", detailsResp.Data.Items)
	}

	// 4. Mock CSV export with UTF-8 BOM
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/export?tab=earned", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("export expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("expected text/csv content-type, got %q", w.Header().Get("Content-Type"))
	}
	if !bytes.HasPrefix(w.Body.Bytes(), []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("expected UTF-8 BOM in mock CSV")
	}
	if !strings.Contains(w.Body.String(), "获取时间,获取来源,获取详情,积分生效时间,积分到期时间,积分值") {
		t.Fatalf("unexpected earned CSV header: %s", w.Body.String())
	}
}

func TestPointsV12UpstreamProxyHeadersFiltering422AndCSVStream(t *testing.T) {
	t.Setenv(envPointsMock, "0")

	var gotWriteOpHeader, gotOrigin, gotReferer string
	var gotDetailsQuery, gotExportQuery string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/canvas/points":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"message":"","data":{"balance":{"total":"9007199254740993","free":"100","member":"0","recharge":"9007199254740893"},"membership":{"status":"none","plan_id":"","name":"","cycle":"none","expires_at":0,"auto_renew":false,"concurrency":0,"storage_gb":3,"models":[]},"support":{"qr_url":"","email":""},"order":["free","member","recharge"],"zone":"Asia/Shanghai","server_time":1797901200}}`))
		case "/api/canvas/points/order":
			gotWriteOpHeader = r.Header.Get("X-Operation")
			gotOrigin = r.Header.Get("Origin")
			gotReferer = r.Header.Get("Referer")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"message":"","data":{"order":["member","free","recharge"]}}`))
		case "/api/canvas/points/details":
			gotDetailsQuery = r.URL.RawQuery
			if r.URL.Query().Get("tab") == "expired" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"success":false,"message":"过期明细暂未开放","code":"RULE_PENDING"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"message":"","data":{"page":1,"page_size":20,"total":0,"items":[]}}`))
		case "/api/canvas/points/export":
			gotExportQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="points-spent.csv"`)
			_, _ = w.Write([]byte("\xEF\xBB\xBF消耗时间,任务类型\n2026-12-22 09:00:00,video\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	r, _ := setupPointsTestRouter(t, upstream.URL)

	// 1. Panel preserves large string points without precision loss
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/panel", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"9007199254740993"`) {
		t.Fatalf("expected large string balance preserved, got %d: %s", w.Code, w.Body.String())
	}

	// 2. PUT order attaches X-Operation: 1 and same-origin Origin/Referer
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/yundashi/points/order", bytes.NewBufferString(`{"order":["member","free","recharge"]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT order failed: %d %s", w.Code, w.Body.String())
	}
	if gotWriteOpHeader != "1" || gotOrigin != upstream.URL || gotReferer != upstream.URL+"/" {
		t.Fatalf("missing write headers: X-Operation=%q Origin=%q Referer=%q", gotWriteOpHeader, gotOrigin, gotReferer)
	}

	// 3. Expired tab 422 RULE_PENDING passthrough & query filtering (strips task_type/model on expired)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/details?tab=expired&source=login&task_type=video&model=foo", nil))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 passthrough, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"RULE_PENDING"`) {
		t.Fatalf("expected RULE_PENDING code, got %s", w.Body.String())
	}
	if strings.Contains(gotDetailsQuery, "task_type") || strings.Contains(gotDetailsQuery, "model") || !strings.Contains(gotDetailsQuery, "source=login") {
		t.Fatalf("query sanitization failed for expired tab: %s", gotDetailsQuery)
	}

	// 4. Export streams upstream text/csv and strips page/page_size
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/export?tab=spent&task_type=video&page=2&page_size=50", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("export expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(gotExportQuery, "page") || !strings.Contains(gotExportQuery, "task_type=video") {
		t.Fatalf("export query should strip page/page_size and keep task_type: %s", gotExportQuery)
	}
	if !strings.Contains(w.Header().Get("Content-Disposition"), "points-spent.csv") {
		t.Fatalf("expected Content-Disposition passthrough, got %q", w.Header().Get("Content-Disposition"))
	}
	if !strings.Contains(w.Body.String(), "2026-12-22 09:00:00,video") {
		t.Fatalf("expected CSV stream body, got %q", w.Body.String())
	}
}

func TestPointsV12BillingRatesQuoteChargesAndMediaBilling(t *testing.T) {
	t.Setenv(envPointsMock, "0")

	var gotQuoteOpHeader string
	var gotMediaIdemKey string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/canvas/points/rates":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"message":"","data":{"revision":3,"items":[{"model":"wan3.0-video","spec":"720p","multiplier":"1.5"}]}}`))
		case "/api/canvas/points/quote":
			gotQuoteOpHeader = r.Header.Get("X-Operation")
			var req PointsQuoteRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Model == "unpriced-model" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"success":false,"message":"模型暂未定价","code":"PRICE_UNAVAILABLE"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"message":"","data":{"revision":3,"model":"wan3.0-video","spec":"720p","usage":{"input":0,"output":5,"cache_read":0,"cache_write":0,"video_with_input":0,"video_without_input":0},"multiplier":"1.5","amount":"3.00000000","points":"94","sufficient":true}}`))
		case "/api/canvas/points/charges/yh_701":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"message":"","data":{"task_id":"yh_701","status":"settled","charged_points":"94","returned_points":"0","estimate":{"revision":3,"model":"wan3.0-video","spec":"720p","usage":{"input":0,"output":5,"cache_read":0,"cache_write":0,"video_with_input":0,"video_without_input":0},"multiplier":"1.5","amount":"3.00000000","points":"94","sufficient":true}}}`))
		case "/v1/images/generations":
			gotMediaIdemKey = r.Header.Get("Idempotency-Key")
			if gotMediaIdemKey == "ref-402" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusPaymentRequired)
				_, _ = w.Write([]byte(`{"error":{"code":"insufficient_points","type":"invalid_request_error","message":"可用积分不足"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Task-Id", "yh_808")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"yh_808","status":"running","status_url":"/v1/tasks/yh_808"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	r, b := setupPointsTestRouter(t, upstream.URL)

	// 1. GET /yundashi/points/rates
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/rates", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"multiplier":"1.5"`) {
		t.Fatalf("rates failed: %d %s", w.Code, w.Body.String())
	}

	// 2. POST /yundashi/points/quote (200 + X-Operation: 1)
	w = httptest.NewRecorder()
	qReq := httptest.NewRequest(http.MethodPost, "/api/yundashi/points/quote", bytes.NewBufferString(`{"model":"wan3.0-video","spec":"720p","usage":{"input":0,"output":5,"cache_read":0,"cache_write":0,"video_with_input":0,"video_without_input":0}}`))
	qReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, qReq)
	if w.Code != http.StatusOK || gotQuoteOpHeader != "1" || !strings.Contains(w.Body.String(), `"points":"94"`) {
		t.Fatalf("quote 200 failed: status=%d op=%q body=%s", w.Code, gotQuoteOpHeader, w.Body.String())
	}

	// 3. POST /yundashi/points/quote (422 PRICE_UNAVAILABLE)
	w = httptest.NewRecorder()
	qReq = httptest.NewRequest(http.MethodPost, "/api/yundashi/points/quote", bytes.NewBufferString(`{"model":"unpriced-model","spec":"","usage":{"input":0,"output":1,"cache_read":0,"cache_write":0,"video_with_input":0,"video_without_input":0}}`))
	qReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, qReq)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"PRICE_UNAVAILABLE"`) {
		t.Fatalf("quote 422 failed: %d %s", w.Code, w.Body.String())
	}

	// 4. GET /yundashi/points/charges/:id (invalid id -> 400, valid yh_701 -> 200)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/charges/invalid_123", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid charge id, got %d", w.Code)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/charges/yh_701", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"charged_points":"94"`) {
		t.Fatalf("charge 200 failed: %d %s", w.Code, w.Body.String())
	}

	// 5. Media submit: 402 insufficient_points passthrough & 202 async X-Task-Id binding
	w = httptest.NewRecorder()
	b.handleMediaTaskSubmit(w, httptest.NewRequest(http.MethodPost, "/api/beeftv/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-402","media_type":"image","model":"doubao-seedream-4.0","options":{"prompt":"test"}}`)))
	if w.Code != http.StatusPaymentRequired || !strings.Contains(w.Body.String(), "insufficient_points") {
		t.Fatalf("expected 402 insufficient_points passthrough, got status=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	b.handleMediaTaskSubmit(w, httptest.NewRequest(http.MethodPost, "/api/beeftv/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-202","media_type":"image","model":"doubao-seedream-4.0","options":{"prompt":"test"}}`)))
	if w.Code != http.StatusOK || gotMediaIdemKey != "ref-202" || !strings.Contains(w.Body.String(), `"yh_808"`) {
		t.Fatalf("expected 202 async image handling with yh_808, got status=%d key=%q body=%s", w.Code, gotMediaIdemKey, w.Body.String())
	}
}
