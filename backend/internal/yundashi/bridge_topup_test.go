package yundashi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTopupFlowWithUTokenDesktopAuth(t *testing.T) {
	utokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer desktop-tok-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/desktop-auth/balance":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"points":             120,
					"frozen_points":      10,
					"utoken_balance":     nil,
					"wallet_balance":     120,
					"wallet_quota":       120,
					"quota_display_type": "TOKENS",
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer utokenSrv.Close()

	b := &Bridge{
		origin:     "http://127.0.0.1:43210",
		contract:   RuntimeContract{CanvasBaseURL: utokenSrv.URL},
		httpClient: utokenSrv.Client(),
		session:    &persistedSession{DesktopToken: "desktop-tok-123", UserID: 7, Username: "alice"},
	}
	b.catalog = newCatalogCache(b)

	// 1. Connection returns integer points without balance_cny, ¥, or 500000
	connRec := httptest.NewRecorder()
	b.handleGetConnection(connRec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil))
	if connRec.Code != http.StatusOK {
		t.Fatalf("connection status = %d, body = %s", connRec.Code, connRec.Body.String())
	}
	connBody := connRec.Body.String()
	for _, forbidden := range []string{"balance_cny", "500000", "¥"} {
		if strings.Contains(connBody, forbidden) {
			t.Fatalf("connection body must not contain %q: %s", forbidden, connBody)
		}
	}
	var connRes map[string]any
	if err := json.Unmarshal(connRec.Body.Bytes(), &connRes); err != nil {
		t.Fatalf("unmarshal connection: %v", err)
	}
	if connRes["points"] != float64(120) || connRes["frozen_points"] != float64(10) || connRes["quota_display_type"] != "POINTS" {
		t.Fatalf("unexpected points payload: %+v", connRes)
	}

	// 2. Legacy topup/info reports POINTS mode with online RMB topup disabled
	infoRec := httptest.NewRecorder()
	b.handleTopupInfo(infoRec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/topup/info", nil))
	if infoRec.Code != http.StatusOK {
		t.Fatalf("info status = %d, body = %s", infoRec.Code, infoRec.Body.String())
	}
	infoBody := infoRec.Body.String()
	if strings.Contains(infoBody, "balance_cny") || strings.Contains(infoBody, "¥") {
		t.Fatalf("topup/info must not leak RMB fields: %s", infoBody)
	}
	var infoRes struct {
		Success bool `json:"success"`
		Data    struct {
			Currency          string `json:"currency"`
			EnableOnlineTopup bool   `json:"enable_online_topup"`
			Points            int64  `json:"points"`
			FrozenPoints      int64  `json:"frozen_points"`
			ShopEndpoint      string `json:"shop_endpoint"`
		} `json:"data"`
	}
	if err := json.Unmarshal(infoRec.Body.Bytes(), &infoRes); err != nil {
		t.Fatalf("unmarshal info: %v", err)
	}
	if !infoRes.Success || infoRes.Data.Currency != "POINTS" || infoRes.Data.EnableOnlineTopup || infoRes.Data.Points != 120 || infoRes.Data.FrozenPoints != 10 || infoRes.Data.ShopEndpoint == "" {
		t.Fatalf("unexpected points topup/info: %+v", infoRes)
	}

	// 3. Legacy RMB checkout & reconcile return 410 Gone directing to points shop/orders
	checkoutRec := httptest.NewRecorder()
	b.handleTopupCheckout(checkoutRec, httptest.NewRequest(http.MethodPost, "/v1/beeftv/topup/checkout", strings.NewReader(`{"payment_method":"wxpay","amount":50}`)))
	if checkoutRec.Code != http.StatusGone {
		t.Fatalf("checkout status = %d, want 410 (body=%s)", checkoutRec.Code, checkoutRec.Body.String())
	}
	reconcileRec := httptest.NewRecorder()
	b.handleTopupReconcile(reconcileRec, httptest.NewRequest(http.MethodPost, "/v1/beeftv/topup/reconcile", strings.NewReader(`{"trade_no":"USR1NOabc123"}`)))
	if reconcileRec.Code != http.StatusGone {
		t.Fatalf("reconcile status = %d, want 410 (body=%s)", reconcileRec.Code, reconcileRec.Body.String())
	}

	// 4. Legacy pricing/estimate never emits ¥
	estRec := httptest.NewRecorder()
	b.handlePricingEstimate(estRec, httptest.NewRequest(http.MethodPost, "/v1/pricing/estimate", strings.NewReader(`{"targets":[{"model":"gpt-4o","kind":"image","count":1}]}`)))
	if estRec.Code != http.StatusOK {
		t.Fatalf("estimate status = %d, body = %s", estRec.Code, estRec.Body.String())
	}
	if strings.Contains(estRec.Body.String(), "¥") {
		t.Fatalf("pricing/estimate must not contain ¥: %s", estRec.Body.String())
	}
}

// 收银台参数缺失时必须就地提示，不能把用户重定向到钱包页：
// 外跳会让系统浏览器抢前台，把已渲染二维码的支付窗口压到后台。
func TestTopupLaunchExpiredDoesNotRedirect(t *testing.T) {
	b := &Bridge{}
	rec := httptest.NewRecorder()
	b.handleTopupLaunch(rec, httptest.NewRequest(http.MethodGet, "/api/payments/enterprise/topup-launch?trade_no=missing-order", nil))

	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusGone)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("unexpected redirect to %q", loc)
	}
	if body := rec.Body.String(); !strings.Contains(body, "支付页已失效") {
		t.Fatalf("unexpected body: %s", body)
	}
}

// 收银台记录只保留 10 分钟：过期后同样走就地提示页，不再外跳钱包页。
func TestTopupLaunchExpiredAfterTTL(t *testing.T) {
	b := &Bridge{topupOrders: map[string]topupOrderRecord{
		"stale-order": {
			TradeNo:       "stale-order",
			GatewayURL:    "https://pay.example.com/submit.php",
			GatewayParams: map[string]string{"out_trade_no": "stale-order"},
			CreatedAt:     time.Now().Add(-topupOrderTTL - time.Minute),
		},
	}}
	rec := httptest.NewRecorder()
	b.handleTopupLaunch(rec, httptest.NewRequest(http.MethodGet, "/api/payments/enterprise/topup-launch?trade_no=stale-order", nil))

	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusGone)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("unexpected redirect to %q", loc)
	}
	if _, still := b.topupOrders["stale-order"]; still {
		t.Fatal("expired topup order should be pruned from memory")
	}
}

// 未过期的记录仍应渲染跳转表单，保证浏览器刷新/预取不会误判失效。
func TestTopupLaunchWithinTTLStillRedirects(t *testing.T) {
	b := &Bridge{topupOrders: map[string]topupOrderRecord{
		"fresh-order": {
			TradeNo:       "fresh-order",
			GatewayURL:    "https://pay.example.com/submit.php",
			GatewayParams: map[string]string{"out_trade_no": "fresh-order"},
			CreatedAt:     time.Now().Add(-time.Minute),
		},
	}}
	rec := httptest.NewRecorder()
	b.handleTopupLaunch(rec, httptest.NewRequest(http.MethodGet, "/api/payments/enterprise/topup-launch?trade_no=fresh-order", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "https://pay.example.com/submit.php") {
		t.Fatalf("expected gateway form action, got: %s", body)
	}
	if _, still := b.topupOrders["fresh-order"]; !still {
		t.Fatal("fresh topup order should stay in memory")
	}
}
