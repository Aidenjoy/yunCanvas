package yundashi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type catalogCache struct {
	bridge    *Bridge
	mu        sync.RWMutex
	expiresAt time.Time
	modelsRaw []byte
	etag      string
	pricing   map[string]pricingEntry
	groupRate float64
}

type pricingEntry struct {
	ModelName      string   `json:"model_name"`
	QuotaType      int      `json:"quota_type"`
	ModelRatio     float64  `json:"model_ratio"`
	ModelPrice     float64  `json:"model_price"`
	BillingMode    string   `json:"billing_mode"`
	SeedanceConfig string   `json:"seedance_config"`
	SeedreamConfig string   `json:"seedream_config"`
	WanConfig      string   `json:"wan_config"`
	EnableGroups   []string `json:"enable_groups"`
}

func newCatalogCache(b *Bridge) *catalogCache {
	return &catalogCache{
		bridge:    b,
		pricing:   make(map[string]pricingEntry),
		groupRate: 1,
	}
}

func (b *Bridge) fetchBalance(ctx context.Context) (string, int64) {
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil || sess.DesktopToken == "" {
		return "0.00", 0
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, b.utokenURL("/api/desktop-auth/balance"), nil)
	req.Header.Set("Authorization", "Bearer "+sess.DesktopToken)
	resp, err := b.tokenHTTPClient().Do(req)
	if err != nil {
		log.Printf("[yundashi] fetchBalance request failed: %v", err)
		return "0.00", 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		log.Printf("[yundashi] fetchBalance returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawErr)))
		return "0.00", 0
	}
	var body struct {
		Success bool `json:"success"`
		Data    struct {
			WalletBalance float64 `json:"wallet_balance"`
			WalletQuota   int64   `json:"wallet_quota"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		log.Printf("[yundashi] fetchBalance decode failed: %v", err)
		return "0.00", 0
	}
	return fmt.Sprintf("%.2f", body.Data.WalletBalance), body.Data.WalletQuota
}

func (b *Bridge) handleGetConnection(w http.ResponseWriter, r *http.Request) {
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	balCNY, quota := b.fetchBalance(r.Context())
	_, etag, _ := b.catalog.get(r.Context())
	if etag != "" {
		w.Header().Set("X-BeefTV-Catalog-ETag", etag)
	}
	displayName := sess.DisplayName
	if displayName == "" {
		displayName = sess.Username
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"market": "enterprise",
		"account": map[string]any{
			"id":           sess.UserID,
			"username":     sess.Username,
			"display_name": displayName,
			"email":        "",
		},
		"token_id":       sess.UserID,
		"key_name":       "云大师画布",
		"balance_cny":    balCNY,
		"quota":          quota,
		"quota_per_unit": 500000,
		"catalog_etag":   etag,
	})
}

func (b *Bridge) handleRedirectWallet(w http.ResponseWriter, r *http.Request) {
	target := b.utokenURL("/wallet")
	if amount := strings.TrimSpace(r.URL.Query().Get("amount")); amount != "" {
		target += "?amount=" + amount
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (b *Bridge) handleRedirectUsage(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, b.utokenURL("/usage-logs"), http.StatusFound)
}

func (b *Bridge) desktopToken() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.session == nil {
		return ""
	}
	return strings.TrimSpace(b.session.DesktopToken)
}

func (b *Bridge) handleTopupInfo(w http.ResponseWriter, r *http.Request) {
	enableOnlineTopup := true
	payMethods := []map[string]any{
		{"name": "支付宝", "type": "alipay"},
		{"name": "微信支付", "type": "wxpay"},
	}
	minTopup := 20

	if token := b.desktopToken(); token != "" {
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, b.utokenURL("/api/desktop-auth/topup/info"), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if resp, err := b.tokenHTTPClient().Do(req); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var upstream struct {
					Success bool `json:"success"`
					Data    struct {
						EnableOnlineTopup *bool `json:"enable_online_topup"`
						PayMethods        []struct {
							Name string `json:"name"`
							Type string `json:"type"`
						} `json:"pay_methods"`
						MinTopup int `json:"min_topup"`
					} `json:"data"`
				}
				if json.NewDecoder(resp.Body).Decode(&upstream) == nil && upstream.Success {
					if upstream.Data.EnableOnlineTopup != nil {
						enableOnlineTopup = *upstream.Data.EnableOnlineTopup
					}
					if upstream.Data.MinTopup > 0 {
						minTopup = upstream.Data.MinTopup
					}
					var filtered []map[string]any
					for _, m := range upstream.Data.PayMethods {
						t := strings.TrimSpace(m.Type)
						n := strings.TrimSpace(m.Name)
						if t != "" && n != "" {
							filtered = append(filtered, map[string]any{"name": n, "type": t})
						}
					}
					if len(filtered) > 0 {
						payMethods = filtered
					}
				}
			}
		}
	}

	balCNY, quota := b.fetchBalance(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "",
		"data": map[string]any{
			"currency":            "CNY",
			"enable_online_topup": enableOnlineTopup,
			"pay_methods":         payMethods,
			"min_topup":           minTopup,
			"max_topup":           100000,
			"amount_options":      []int{50, 100, 200, 500},
			"topup_bonus":         map[string]any{"enabled": false, "tiers": []any{}},
			"enable_card_topup":   false,
			"card":                nil,
			"balance_cny":         balCNY,
			"quota":               quota,
		},
	})
}

type topupOrderRecord struct {
	TradeNo       string
	PaymentMethod string
	Amount        float64
	CheckoutURL   string
	GatewayURL    string
	GatewayParams map[string]string
	Launched      bool
	CreatedAt     time.Time
}

// topupOrderTTL 决定收银台参数在内存里的保留时长。
// 收银台页只在发起充值后几秒内被打开，但浏览器预取、用户手动刷新、
// 以及在「等待支付」里点「重新打开支付页」都会再次请求该地址，
// 因此保留 10 分钟而不是读一次即删；超时后才按「支付页已失效」处理。
const topupOrderTTL = 10 * time.Minute

// pruneTopupOrdersLocked 清理超过 TTL 的收银台记录，避免进程长时间运行后内存无限增长。
// 调用方必须已持有 b.mu。
func (b *Bridge) pruneTopupOrdersLocked(now time.Time) {
	for tradeNo, rec := range b.topupOrders {
		if rec.CreatedAt.IsZero() {
			// 兼容没有时间戳的历史记录：补记时间，等下一轮再按 TTL 清理。
			rec.CreatedAt = now
			b.topupOrders[tradeNo] = rec
			continue
		}
		if now.Sub(rec.CreatedAt) > topupOrderTTL {
			delete(b.topupOrders, tradeNo)
		}
	}
}

func (b *Bridge) handleTopupCheckout(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PaymentMethod string  `json:"payment_method"`
		Amount        float64 `json:"amount"`
		AmountUSD     string  `json:"amount_usd"`
		TradeNo       string  `json:"trade_no"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	tradeNo := strings.TrimSpace(req.TradeNo)
	paymentMethod := strings.TrimSpace(req.PaymentMethod)
	amount := req.Amount
	if paymentMethod == "" {
		paymentMethod = "wxpay"
	}

	if tradeNo != "" {
		b.mu.RLock()
		existing, ok := b.topupOrders[tradeNo]
		b.mu.RUnlock()
		if ok {
			if strings.TrimSpace(req.PaymentMethod) == "" && existing.PaymentMethod != "" {
				paymentMethod = existing.PaymentMethod
			}
			if amount <= 0 && existing.Amount > 0 {
				amount = existing.Amount
			}
		}
		tradeNo = ""
	}

	token := b.desktopToken()
	if token == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "message": "未登录云大师账号"})
		return
	}
	if amount < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "充值金额无效"})
		return
	}

	payReqBody, _ := json.Marshal(map[string]any{
		"amount":         int64(math.Round(amount)),
		"payment_method": paymentMethod,
	})
	payReq, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, b.utokenURL("/api/desktop-auth/pay"), bytes.NewReader(payReqBody))
	payReq.Header.Set("Authorization", "Bearer "+token)
	payReq.Header.Set("Content-Type", "application/json")

	payResp, err := b.tokenHTTPClient().Do(payReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"success": false, "message": "请求支付接口失败: " + err.Error()})
		return
	}
	defer payResp.Body.Close()

	var epayResp struct {
		Success *bool           `json:"success"`
		Message string          `json:"message"`
		URL     string          `json:"url"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(payResp.Body).Decode(&epayResp); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"success": false, "message": "解析支付响应失败"})
		return
	}
	if payResp.StatusCode >= 300 || strings.EqualFold(epayResp.Message, "error") || (epayResp.Success != nil && !*epayResp.Success) || strings.TrimSpace(epayResp.URL) == "" {
		errMsg := strings.TrimSpace(epayResp.Message)
		var dataStr string
		if json.Unmarshal(epayResp.Data, &dataStr) == nil && strings.TrimSpace(dataStr) != "" {
			errMsg = strings.TrimSpace(dataStr)
		}
		if errMsg == "" || strings.EqualFold(errMsg, "error") {
			errMsg = "创建充值订单失败"
		}
		statusCode := http.StatusBadGateway
		if payResp.StatusCode >= 400 && payResp.StatusCode < 500 {
			statusCode = payResp.StatusCode
		}
		writeJSON(w, statusCode, map[string]any{"success": false, "message": errMsg})
		return
	}

	rawParams := make(map[string]any)
	if err := json.Unmarshal(epayResp.Data, &rawParams); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"success": false, "message": "支付签名参数格式错误"})
		return
	}
	params := make(map[string]string, len(rawParams))
	for k, v := range rawParams {
		params[k] = fmt.Sprint(v)
	}

	if outTradeNo := strings.TrimSpace(params["out_trade_no"]); outTradeNo != "" {
		tradeNo = outTradeNo
	} else if tradeNo == "" {
		tradeNo = "yc-" + randomHex(8)
	}

	checkoutURL := b.origin + "/api/payments/enterprise/topup-launch?trade_no=" + url.QueryEscape(tradeNo)

	b.mu.Lock()
	if b.topupOrders == nil {
		b.topupOrders = make(map[string]topupOrderRecord)
	}
	b.pruneTopupOrdersLocked(time.Now())
	b.topupOrders[tradeNo] = topupOrderRecord{
		TradeNo:       tradeNo,
		PaymentMethod: paymentMethod,
		Amount:        amount,
		CheckoutURL:   checkoutURL,
		GatewayURL:    strings.TrimSpace(epayResp.URL),
		GatewayParams: params,
		CreatedAt:     time.Now(),
	}
	b.mu.Unlock()

	amountStr := fmt.Sprintf("%.2f", amount)
	if m := strings.TrimSpace(params["money"]); m != "" {
		amountStr = m
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "",
		"data": map[string]any{
			"trade_no":       tradeNo,
			"payment_method": paymentMethod,
			"checkout_url":   checkoutURL,
			"amount": map[string]any{
				"currency": "CNY",
				"value":    amountStr,
			},
			"credit": map[string]any{
				"currency": "CNY",
				"value":    fmt.Sprintf("%.2f", amount),
			},
		},
	})
}

func (b *Bridge) handleTopupLaunch(w http.ResponseWriter, r *http.Request) {
	tradeNo := strings.TrimSpace(r.URL.Query().Get("trade_no"))
	b.mu.Lock()
	b.pruneTopupOrdersLocked(time.Now())
	rec, ok := b.topupOrders[tradeNo]
	if ok && rec.Launched {
		b.mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>支付页面已打开</title></head><body><p>支付页面已在其他标签页打开</p><script>window.close();</script></body></html>`))
		return
	}
	if ok && rec.GatewayURL != "" && len(rec.GatewayParams) > 0 {
		rec.Launched = true
		b.topupOrders[tradeNo] = rec
	}
	b.mu.Unlock()
	if !ok || rec.GatewayURL == "" || len(rec.GatewayParams) == 0 {
		// 收银台参数缺失（订单已被新单覆盖、进程重启后内存表已清空等）。
		// 这里不再重定向到 <utoken>/wallet：外跳会由系统浏览器抢到前台，
		// 把已经渲染出二维码的支付窗口压到后台。改为就地给出可重试的提示页。
		writeTopupLaunchExpired(w)
		return
	}

	keys := make([]string, 0, len(rec.GatewayParams))
	for k := range rec.GatewayParams {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	sb.WriteString(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>正在跳转支付...</title></head><body>`)
	sb.WriteString(`<p>正在跳转至支付收银台，请稍候...</p>`)
	sb.WriteString(`<form id="epay-form" method="POST" action="`)
	sb.WriteString(html.EscapeString(rec.GatewayURL))
	sb.WriteString(`">`)
	for _, k := range keys {
		sb.WriteString(`<input type="hidden" name="`)
		sb.WriteString(html.EscapeString(k))
		sb.WriteString(`" value="`)
		sb.WriteString(html.EscapeString(rec.GatewayParams[k]))
		sb.WriteString(`">`)
	}
	sb.WriteString(`<noscript><button type="submit">点击继续支付</button></noscript>`)
	sb.WriteString(`</form><script>document.getElementById('epay-form').submit();</script></body></html>`)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(sb.String()))
}

// writeTopupLaunchExpired 在收银台参数不可用时返回就地提示页。
// 关键点：不做任何外跳，避免系统浏览器接管前台、把支付二维码窗口压到后台。
func writeTopupLaunchExpired(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusGone)
	_, _ = w.Write([]byte(`<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<title>支付页已失效</title>` +
		`<style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;` +
		`background:#f5f5f5;font:14px/1.7 -apple-system,"Segoe UI",sans-serif;color:#333}` +
		`.card{max-width:420px;padding:32px 28px;background:#fff;border-radius:12px;text-align:center;` +
		`box-shadow:0 6px 24px rgba(0,0,0,.06)}h1{margin:0 0 12px;font-size:17px}p{margin:0;color:#666}` +
		`</style></head><body><div class="card"><h1>支付页已失效</h1>` +
		`<p>这笔充值订单的收银台信息已过期或未被找到（应用可能重启过）。</p>` +
		`<p>请回到画布窗口，在「账号与余额」里重新发起充值。</p>` +
		`</div></body></html>`))
}

func (b *Bridge) handleTopupReconcile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TradeNo string `json:"trade_no"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	tradeNo := strings.TrimSpace(req.TradeNo)

	status := "pending"
	credited := false
	settled := false
	retryAfter := 3

	if tradeNo != "" {
		if token := b.desktopToken(); token != "" {
			statusReq, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, b.utokenURL("/api/desktop-auth/topup/"+url.PathEscape(tradeNo)), nil)
			statusReq.Header.Set("Authorization", "Bearer "+token)
			if resp, err := b.tokenHTTPClient().Do(statusReq); err == nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					var body struct {
						Success bool   `json:"success"`
						Status  string `json:"status"`
						Data    struct {
							Status string `json:"status"`
						} `json:"data"`
					}
					if json.NewDecoder(resp.Body).Decode(&body) == nil {
						rawStatus := strings.ToLower(strings.TrimSpace(body.Data.Status))
						if rawStatus == "" {
							rawStatus = strings.ToLower(strings.TrimSpace(body.Status))
						}
						switch rawStatus {
						case "success", "paid", "completed":
							status = "success"
							credited = true
							settled = true
							retryAfter = 0
						case "failed", "cancelled", "expired":
							status = "failed"
							credited = false
							settled = true
							retryAfter = 0
						default:
							status = "pending"
							credited = false
							settled = false
							retryAfter = 3
						}
					}
				}
			}
		}
	}

	balCNY, quota := b.fetchBalance(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "",
		"data": map[string]any{
			"status":      status,
			"credited":    credited,
			"settled":     settled,
			"retry_after": retryAfter,
			"balance_cny": balCNY,
			"quota":       quota,
		},
	})
}

func (b *Bridge) handleModels(w http.ResponseWriter, r *http.Request) {
	raw, etag, err := b.catalog.get(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
		w.Header().Set("X-BeefTV-Catalog-ETag", etag)
		if match := strings.TrimSpace(r.Header.Get("If-None-Match")); match != "" && strings.Trim(match, `"`) == strings.Trim(etag, `"`) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("X-BeefAPI-Media-Protocol", "managed-media-v1")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (b *Bridge) handlePricingEstimate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Targets []struct {
			Model   string `json:"model"`
			Kind    string `json:"kind"`
			Count   int    `json:"count"`
			Seconds int    `json:"seconds"`
		} `json:"targets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	_, _, _ = b.catalog.get(r.Context())

	c := b.catalog
	c.mu.RLock()
	pricingMap := c.pricing
	groupRate := c.groupRate
	c.mu.RUnlock()

	items := make([]map[string]any, 0, len(req.Targets))
	totalAmount := 0.0
	for _, t := range req.Targets {
		count := t.Count
		if count <= 0 {
			count = 1
		}
		entry, ok := pricingMap[t.Model]
		unit := 0.0
		basis := "estimated"
		if ok && entry.ModelPrice > 0 {
			unit = entry.ModelPrice * groupRate
			basis = "model_price"
		} else if ok && entry.ModelRatio > 0 {
			unit = entry.ModelRatio * 0.002 * groupRate
			basis = "model_ratio"
		}
		amount := unit * float64(count)
		totalAmount += amount
		items = append(items, map[string]any{
			"model":  t.Model,
			"kind":   t.Kind,
			"amount": fmt.Sprintf("%.4f", amount),
			"basis":  basis,
			"text":   fmt.Sprintf("¥%.4f", amount),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"summary": map[string]any{
			"amount": fmt.Sprintf("%.4f", totalAmount),
			"text":   fmt.Sprintf("¥%.4f", totalAmount),
		},
	})
}

func (c *catalogCache) get(ctx context.Context) ([]byte, string, error) {
	c.mu.RLock()
	if len(c.modelsRaw) > 0 && time.Now().Before(c.expiresAt) {
		raw, etag := c.modelsRaw, c.etag
		c.mu.RUnlock()
		return raw, etag, nil
	}
	c.mu.RUnlock()

	val, err := c.bridge.sf.Do("catalog_refresh", func() (any, error) {
		return c.refresh(ctx)
	})
	if err != nil {
		return nil, "", err
	}
	res := val.(struct {
		raw  []byte
		etag string
	})
	return res.raw, res.etag, nil
}

func (c *catalogCache) refresh(ctx context.Context) (struct {
	raw  []byte
	etag string
}, error) {
	var out struct {
		raw  []byte
		etag string
	}
	mReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.bridge.utokenURL("/v1/modelsinfo?type=all"), nil)
	c.bridge.mu.RLock()
	sess := c.bridge.session
	c.bridge.mu.RUnlock()
	if sess != nil && sess.LanguageAPIKey != "" {
		mReq.Header.Set("Authorization", "Bearer "+sess.LanguageAPIKey)
	}
	mResp, err := c.bridge.tokenHTTPClient().Do(mReq)
	if err != nil {
		return out, err
	}
	if mResp.StatusCode != http.StatusOK {
		_ = mResp.Body.Close()
		fallbackReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.bridge.utokenURL("/v1/models"), nil)
		if sess != nil && sess.LanguageAPIKey != "" {
			fallbackReq.Header.Set("Authorization", "Bearer "+sess.LanguageAPIKey)
		}
		mResp, err = c.bridge.tokenHTTPClient().Do(fallbackReq)
		if err != nil {
			return out, err
		}
	}
	defer mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("GET /v1/modelsinfo returned %d", mResp.StatusCode)
	}
	var modelsBody struct {
		Data []struct {
			ID              string   `json:"id"`
			Object          string   `json:"object"`
			Created         int64    `json:"created"`
			OwnedBy         string   `json:"owned_by"`
			Type            string   `json:"type"`
			InputModalities []string `json:"input_modalities"`
		} `json:"data"`
	}
	if err := json.NewDecoder(mResp.Body).Decode(&modelsBody); err != nil {
		return out, err
	}

	pricingMap := make(map[string]pricingEntry)
	groupRate := 1.0
	pReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.bridge.utokenURL("/api/pricing"), nil)
	if pResp, err := c.bridge.tokenHTTPClient().Do(pReq); err == nil {
		defer pResp.Body.Close()
		if pResp.StatusCode == http.StatusOK {
			var pBody struct {
				Data       []pricingEntry     `json:"data"`
				GroupRatio map[string]float64 `json:"group_ratio"`
			}
			if json.NewDecoder(pResp.Body).Decode(&pBody) == nil {
				for _, entry := range pBody.Data {
					pricingMap[entry.ModelName] = entry
				}
				if r, ok := pBody.GroupRatio["default"]; ok && r > 0 {
					groupRate = r
				}
			}
		}
	}

	overrides := loadCapabilityOverrides()
	items := make([]map[string]any, 0, len(modelsBody.Data))
	for _, m := range modelsBody.Data {
		cap := inferBridgeCapability(m.ID, m.Type)
		endpoints := defaultEndpointsForCapability(m.ID, cap)
		item := map[string]any{
			"id":                       m.ID,
			"object":                   m.Object,
			"created":                  m.Created,
			"owned_by":                 m.OwnedBy,
			"displayName":              m.ID,
			"modelType":                m.Type,
			"model_type":               cap,
			"supported_endpoint_types": endpoints,
			"capability":               cap,
		}
		if len(m.InputModalities) > 0 {
			item["inputModalities"] = m.InputModalities
		}
		if pe, ok := pricingMap[m.ID]; ok {
			item["pricing"] = map[string]any{
				"modelPrice":  pe.ModelPrice,
				"modelRatio":  pe.ModelRatio,
				"billingMode": pe.BillingMode,
			}
		}
		if ov, ok := overrides[m.ID]; ok {
			for k, v := range ov {
				item[k] = v
			}
		}
		items = append(items, item)
	}

	raw, _ := json.Marshal(map[string]any{
		"object": "list",
		"media_protocol": map[string]any{
			"version":                 "managed-media-v1",
			"supported_media_types":   []string{"image", "video", "audio"},
			"task_submit_url":         "/v1/media/tasks",
			"task_query_url_template": "/v1/media/tasks/{task_ref}",
			"uploads_url":             "/v1/media/uploads",
		},
		"data": items,
	})
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`

	c.mu.Lock()
	c.modelsRaw = raw
	c.etag = etag
	c.pricing = pricingMap
	c.groupRate = groupRate
	c.expiresAt = time.Now().Add(60 * time.Second)
	c.mu.Unlock()

	out.raw = raw
	out.etag = etag
	return out, nil
}

func inferBridgeCapability(modelID, rawType string) string {
	switch strings.ToLower(strings.TrimSpace(rawType)) {
	case "image":
		return "image"
	case "video":
		return "video"
	case "audio", "tts":
		return "audio"
	case "text", "chat":
		return "text"
	}
	low := strings.ToLower(modelID)
	for _, kw := range []string{"seedance", "video", "sora", "veo", "kling", "wan"} {
		if strings.Contains(low, kw) {
			return "video"
		}
	}
	for _, kw := range []string{"seedream", "gpt-image", "image", "imagen", "flux", "nano-banana", "midjourney"} {
		if strings.Contains(low, kw) {
			return "image"
		}
	}
	for _, kw := range []string{"tts", "audio", "speech", "voice"} {
		if strings.Contains(low, kw) {
			return "audio"
		}
	}
	return "text"
}

func defaultEndpointsForCapability(modelID, cap string) []string {
	switch cap {
	case "image":
		return []string{"image-generation"}
	case "video":
		return []string{"openai-video"}
	case "audio":
		return []string{"audio.speech"}
	default:
		low := strings.ToLower(modelID)
		if strings.Contains(low, "claude") {
			return []string{"anthropic"}
		}
		if strings.Contains(low, "gemini") {
			return []string{"gemini"}
		}
		return []string{"openai-response"}
	}
}

func loadCapabilityOverrides() map[string]map[string]any {
	candidates := []string{
		filepath.Join("yuncanvas-shell", "catalog", "model-capabilities.json"),
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "model-capabilities.json"))
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var parsed map[string]map[string]any
		if json.Unmarshal(raw, &parsed) == nil {
			return parsed
		}
	}
	return nil
}
