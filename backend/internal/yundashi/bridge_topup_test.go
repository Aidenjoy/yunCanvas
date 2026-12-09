package yundashi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTopupFlowWithUTokenDesktopAuth(t *testing.T) {
	var payCalls atomic.Int32
	var orderStatus atomic.Value
	orderStatus.Store("pending")

	utokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer desktop-tok-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/desktop-auth/topup/info":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"enable_online_topup": true,
					"pay_methods": []map[string]any{
						{"name": "支付宝", "type": "alipay"},
						{"name": "微信支付", "type": "wxpay"},
					},
					"min_topup": 10,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/pay":
			n := payCalls.Add(1)
			outTradeNo := "USR1NOabc123"
			if n > 1 {
				outTradeNo = "USR1NOabc124"
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"message": "success",
				"url":     "https://pay.example.com/submit.php",
				"data": map[string]any{
					"out_trade_no": outTradeNo,
					"money":        "50.00",
					"type":         "wxpay",
					"sign":         "sig-xyz",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/desktop-auth/topup/USR1NOabc123":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"status": orderStatus.Load().(string),
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/desktop-auth/balance":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"balance_cny": "150.00",
					"quota":       75000000,
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer utokenSrv.Close()

	b := &Bridge{
		origin:     "http://127.0.0.1:43210",
		contract:   RuntimeContract{UtokenBaseURL: utokenSrv.URL},
		httpClient: utokenSrv.Client(),
		session:    &persistedSession{DesktopToken: "desktop-tok-123"},
	}

	// 1. Topup info
	infoReq := httptest.NewRequest(http.MethodGet, "/v1/beeftv/topup/info", nil)
	infoRec := httptest.NewRecorder()
	b.handleTopupInfo(infoRec, infoReq)
	if infoRec.Code != http.StatusOK {
		t.Fatalf("info status = %d, body = %s", infoRec.Code, infoRec.Body.String())
	}
	var infoRes struct {
		Success bool `json:"success"`
		Data    struct {
			MinTopup   int `json:"min_topup"`
			PayMethods []struct {
				Type string `json:"type"`
			} `json:"pay_methods"`
		} `json:"data"`
	}
	if err := json.Unmarshal(infoRec.Body.Bytes(), &infoRes); err != nil {
		t.Fatalf("unmarshal info: %v", err)
	}
	if !infoRes.Success || infoRes.Data.MinTopup != 10 || len(infoRes.Data.PayMethods) != 2 {
		t.Fatalf("unexpected info: %+v", infoRes)
	}

	// 2. Create topup order with amount=50
	req := httptest.NewRequest(http.MethodPost, "/v1/beeftv/topup/checkout", strings.NewReader(`{"payment_method":"wxpay","amount":50}`))
	rec := httptest.NewRecorder()
	b.handleTopupCheckout(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("checkout status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var res struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo       string `json:"trade_no"`
			PaymentMethod string `json:"payment_method"`
			CheckoutURL   string `json:"checkout_url"`
			Amount        struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
			} `json:"amount"`
			Credit struct {
				Currency string `json:"currency"`
				Value    string `json:"value"`
			} `json:"credit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal checkout: %v", err)
	}
	if !res.Success || res.Data.TradeNo != "USR1NOabc123" {
		t.Fatalf("unexpected trade_no: %+v", res.Data)
	}
	if res.Data.PaymentMethod != "wxpay" || res.Data.Amount.Currency != "CNY" || res.Data.Amount.Value != "50.00" || res.Data.Credit.Value != "50.00" {
		t.Fatalf("unexpected amount/credit: %+v", res.Data)
	}
	if res.Data.CheckoutURL != "http://127.0.0.1:43210/api/payments/enterprise/topup-launch?trade_no=USR1NOabc123" {
		t.Fatalf("unexpected checkout_url: %s", res.Data.CheckoutURL)
	}

	// 3. Reopen by trade_no creates a fresh UToken order (avoids Epay 40900 duplicate out_trade_no)
	req2 := httptest.NewRequest(http.MethodPost, "/v1/beeftv/topup/checkout", strings.NewReader(`{"payment_method":"wxpay","trade_no":"USR1NOabc123"}`))
	rec2 := httptest.NewRecorder()
	b.handleTopupCheckout(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("reopen status = %d", rec2.Code)
	}
	var res2 struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo     string `json:"trade_no"`
			CheckoutURL string `json:"checkout_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
		t.Fatalf("unmarshal reopen: %v", err)
	}
	if !res2.Success || res2.Data.TradeNo != "USR1NOabc124" {
		t.Fatalf("expected fresh trade_no USR1NOabc124 on reopen, got %+v", res2.Data)
	}
	if payCalls.Load() != 2 {
		t.Fatalf("expected 2 pay calls, got %d", payCalls.Load())
	}

	// 4. Launch renders auto-submitting epay POST form
	launchReq := httptest.NewRequest(http.MethodGet, "/api/payments/enterprise/topup-launch?trade_no=USR1NOabc123", nil)
	launchRec := httptest.NewRecorder()
	b.handleTopupLaunch(launchRec, launchReq)
	if launchRec.Code != http.StatusOK {
		t.Fatalf("launch status = %d", launchRec.Code)
	}
	htmlBody := launchRec.Body.String()
	if !strings.Contains(htmlBody, `action="https://pay.example.com/submit.php"`) || !strings.Contains(htmlBody, `name="sign" value="sig-xyz"`) {
		t.Fatalf("unexpected launch html: %s", htmlBody)
	}

	// 5. Reconcile pending -> paid
	recPending := httptest.NewRecorder()
	b.handleTopupReconcile(recPending, httptest.NewRequest(http.MethodPost, "/v1/beeftv/topup/reconcile", strings.NewReader(`{"trade_no":"USR1NOabc123"}`)))
	if !strings.Contains(recPending.Body.String(), `"status":"pending"`) {
		t.Fatalf("expected pending, got %s", recPending.Body.String())
	}

	orderStatus.Store("success")
	recPaid := httptest.NewRecorder()
	b.handleTopupReconcile(recPaid, httptest.NewRequest(http.MethodPost, "/v1/beeftv/topup/reconcile", strings.NewReader(`{"trade_no":"USR1NOabc123"}`)))
	if !strings.Contains(recPaid.Body.String(), `"status":"success"`) || !strings.Contains(recPaid.Body.String(), `"credited":true`) {
		t.Fatalf("expected success, got %s", recPaid.Body.String())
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
