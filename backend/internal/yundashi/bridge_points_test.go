package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func newPointsTestRouter(t *testing.T, upstreamURL string, openFn func(string) error) (*gin.Engine, *Bridge) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	b := &Bridge{
		dataDir: t.TempDir(),
		contract: RuntimeContract{
			Version:       1,
			CanvasBaseURL: upstreamURL,
			ProductName:   "云大师画布",
		},
		httpClient:  &http.Client{},
		tokenClient: &http.Client{},
		session: &persistedSession{
			DesktopToken: "dt_test_token",
			UserID:       42,
			Username:     "tester",
		},
	}
	pm := b.ensurePointsManager()
	if openFn != nil {
		pm.openURL = openFn
	}
	router := gin.New()
	api := router.Group("/api")
	registerPointsRoutes(api, b)
	return router, b
}

func TestPointsSummaryAntiZeroFallback(t *testing.T) {
	t.Setenv(envPointsMock, "0")
	var failUpstream atomic.Bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop-auth/points/summary" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if failUpstream.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"message":"boom"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"total": 1880,
				"buckets": []map[string]any{
					{"type": "membership", "balance": 1000, "nextExpireAt": "2027-01-20T00:00:00Z"},
					{"type": "recharge", "balance": 780, "nextExpireAt": "2028-12-20T00:00:00Z"},
					{"type": "free", "balance": 100, "expiringSoon": 30, "nextExpireAt": "2027-01-01T00:00:00Z"},
				},
				"membership": map[string]any{
					"tierCode": "pro",
					"tierName": "专业会员",
					"active":   true,
				},
			},
		})
	}))
	defer upstream.Close()

	router, _ := newPointsTestRouter(t, upstream.URL, nil)

	// 1. 首次拉取成功并缓存
	req1 := httptest.NewRequest(http.MethodGet, "/api/yundashi/points/summary?refresh=1", nil)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec1.Code, rec1.Body.String())
	}
	var res1 struct {
		Code int               `json:"code"`
		Data PointsSummaryData `json:"data"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &res1); err != nil {
		t.Fatalf("decode res1: %v", err)
	}
	if res1.Data.Total != 1880 || res1.Data.Stale {
		t.Fatalf("unexpected first summary: %+v", res1.Data)
	}

	// 2. 上游 500 故障时，必须保留 1880 缓存并标 stale=true，绝不归零
	failUpstream.Store(true)
	req2 := httptest.NewRequest(http.MethodGet, "/api/yundashi/points/summary?refresh=1", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected cached 200 on upstream failure, got %d", rec2.Code)
	}
	var res2 struct {
		Code int               `json:"code"`
		Data PointsSummaryData `json:"data"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
		t.Fatalf("decode res2: %v", err)
	}
	if res2.Data.Total != 1880 || !res2.Data.Stale {
		t.Fatalf("expected anti-zero cached total=1880 stale=true, got %+v", res2.Data)
	}
}

func TestPointsMockModeDeductionOrderLedgerAndCSVExport(t *testing.T) {
	t.Setenv(envPointsMock, "1")
	t.Setenv(envPointsMockScenario, "normal")

	router, _ := newPointsTestRouter(t, "https://canvas.yundashi.com", nil)

	// 1. 默认明细 Tab 必须为 earned，且返回 effectiveAt / expireAt
	reqLedger := httptest.NewRequest(http.MethodGet, "/api/yundashi/points/ledger", nil)
	recLedger := httptest.NewRecorder()
	router.ServeHTTP(recLedger, reqLedger)
	if recLedger.Code != http.StatusOK {
		t.Fatalf("expected 200 for default ledger, got %d", recLedger.Code)
	}
	var ledgerRes struct {
		Code int              `json:"code"`
		Data PointsLedgerData `json:"data"`
	}
	if err := json.Unmarshal(recLedger.Body.Bytes(), &ledgerRes); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}
	if ledgerRes.Data.Tab != pointsLedgerTabEarned {
		t.Fatalf("expected default tab=earned, got %q", ledgerRes.Data.Tab)
	}
	if len(ledgerRes.Data.Items) == 0 || ledgerRes.Data.Items[0].EffectiveAt == "" || ledgerRes.Data.Items[0].ExpireAt == "" {
		t.Fatalf("expected earned items with effectiveAt/expireAt, got %+v", ledgerRes.Data.Items)
	}

	// 2. consumed Tab 返回 projectName 且支持按模型筛选
	reqConsumed := httptest.NewRequest(http.MethodGet, "/api/yundashi/points/ledger?tab=consumed&model=seedance", nil)
	recConsumed := httptest.NewRecorder()
	router.ServeHTTP(recConsumed, reqConsumed)
	var consumedRes struct {
		Data PointsLedgerData `json:"data"`
	}
	_ = json.Unmarshal(recConsumed.Body.Bytes(), &consumedRes)
	if len(consumedRes.Data.Items) == 0 || consumedRes.Data.Items[0].ProjectName == "" {
		t.Fatalf("expected consumed items with projectName, got %+v", consumedRes.Data.Items)
	}

	// 3. 消耗顺序校验（非法重复返回 400）、保存与重置
	badBody := bytes.NewBufferString(`{"order":["free","free","recharge"]}`)
	recBad := httptest.NewRecorder()
	router.ServeHTTP(recBad, httptest.NewRequest(http.MethodPut, "/api/yundashi/points/deduction-order", badBody))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate order, got %d", recBad.Code)
	}

	goodBody := bytes.NewBufferString(`{"order":["recharge","membership","free"]}`)
	recGood := httptest.NewRecorder()
	router.ServeHTTP(recGood, httptest.NewRequest(http.MethodPut, "/api/yundashi/points/deduction-order", goodBody))
	if recGood.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid order save, got %d", recGood.Code)
	}
	var orderRes struct {
		Data DeductionOrderData `json:"data"`
	}
	_ = json.Unmarshal(recGood.Body.Bytes(), &orderRes)
	if strings.Join(orderRes.Data.Order, ",") != "recharge,membership,free" {
		t.Fatalf("unexpected saved order: %v", orderRes.Data.Order)
	}

	recReset := httptest.NewRecorder()
	router.ServeHTTP(recReset, httptest.NewRequest(http.MethodPost, "/api/yundashi/points/deduction-order/reset", nil))
	_ = json.Unmarshal(recReset.Body.Bytes(), &orderRes)
	if strings.Join(orderRes.Data.Order, ",") != "free,membership,recharge" {
		t.Fatalf("unexpected reset order: %v", orderRes.Data.Order)
	}

	// 4. CSV 导出含 UTF-8 BOM 与正确表头
	recCSV := httptest.NewRecorder()
	router.ServeHTTP(recCSV, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/ledger/export?tab=earned", nil))
	if recCSV.Code != http.StatusOK {
		t.Fatalf("expected 200 for csv export, got %d", recCSV.Code)
	}
	rawCSV := recCSV.Body.Bytes()
	if len(rawCSV) < 3 || rawCSV[0] != 0xEF || rawCSV[1] != 0xBB || rawCSV[2] != 0xBF {
		t.Fatalf("expected UTF-8 BOM in CSV output")
	}
	csvText := string(rawCSV[3:])
	if !strings.Contains(csvText, "生效时间,到期时间") {
		t.Fatalf("expected earned CSV header with 生效时间/到期时间, got: %s", csvText)
	}
}

func TestPointsCashierLaunchSameOriginValidation(t *testing.T) {
	t.Setenv(envPointsMock, "0")
	var openedURL string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	router, _ := newPointsTestRouter(t, upstream.URL, func(target string) error {
		openedURL = target
		return nil
	})
	body := bytes.NewBufferString(`{"scene":"membership","source":"topbar"}`)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/yundashi/points/cashier-launch", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(openedURL, upstream.URL+"/h5/membership") {
		t.Fatalf("expected openedURL under upstream origin, got %q", openedURL)
	}

	if _, err := validateCashierURL("https://canvas.yundashi.com", "https://evil.example.com/h5/points-mall"); err == nil {
		t.Fatalf("expected cross-origin cashier URL to be rejected")
	}
	if got := sanitizeCSVCell("=SUM(A1:A2)"); got != "'=SUM(A1:A2)" {
		t.Fatalf("expected formula cell to be escaped, got %q", got)
	}
}
