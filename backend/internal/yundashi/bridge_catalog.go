package yundashi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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

type balanceSnapshot struct {
	Points       int64
	FrozenPoints int64
	Gift         *int64
	Member       *int64
	Permanent    *int64
	Quota        int64
}

// fetchBalance 查询上游桌面端账户积分余额。
// ok=false 表示这次没有拿到可信积分（无会话、网络错误、非 200、响应无法解析或被拒绝）；
// 调用方必须省略余额字段或保留上一次缓存值，绝不能把失败当成 0 覆盖。
func (b *Bridge) fetchBalance(ctx context.Context) (balanceSnapshot, bool) {
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil || sess.DesktopToken == "" {
		return balanceSnapshot{}, false
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, b.apiURL("/api/desktop-auth/balance"), nil)
	req.Header.Set("Authorization", "Bearer "+sess.DesktopToken)
	resp, err := b.tokenHTTPClient().Do(req)
	if err != nil {
		log.Printf("[yundashi] fetchBalance request failed: %v", err)
		return balanceSnapshot{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		log.Printf("[yundashi] fetchBalance returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawErr)))
		return balanceSnapshot{}, false
	}
	var body struct {
		Success bool `json:"success"`
		Data    struct {
			Points           *int64  `json:"points"`
			FrozenPoints     *int64  `json:"frozen_points"`
			Gift             *int64  `json:"gift"`
			Member           *int64  `json:"member"`
			Permanent        *int64  `json:"permanent"`
			WalletBalance    float64 `json:"wallet_balance"`
			WalletQuota      int64   `json:"wallet_quota"`
			QuotaDisplayType string  `json:"quota_display_type"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		log.Printf("[yundashi] fetchBalance decode failed: %v", err)
		return balanceSnapshot{}, false
	}
	if !body.Success {
		log.Printf("[yundashi] fetchBalance rejected: success=false")
		return balanceSnapshot{}, false
	}
	if body.Data.Points == nil && (strings.EqualFold(strings.TrimSpace(body.Data.QuotaDisplayType), "TOKENS") || (body.Data.WalletQuota == 0 && body.Data.WalletBalance == 0)) {
		log.Printf("[yundashi] fetchBalance skipped degraded payload: points=null quota_display_type=%q", body.Data.QuotaDisplayType)
		return balanceSnapshot{}, false
	}
	var points int64
	switch {
	case body.Data.Points != nil:
		points = *body.Data.Points
	case body.Data.WalletQuota > 0:
		points = body.Data.WalletQuota
	default:
		points = int64(math.Round(body.Data.WalletBalance))
	}
	if points < 0 {
		points = 0
	}
	var frozen int64
	if body.Data.FrozenPoints != nil && *body.Data.FrozenPoints > 0 {
		frozen = *body.Data.FrozenPoints
	}
	quota := body.Data.WalletQuota
	if quota <= 0 {
		quota = points
	}
	return balanceSnapshot{
		Points:       points,
		FrozenPoints: frozen,
		Gift:         body.Data.Gift,
		Member:       body.Data.Member,
		Permanent:    body.Data.Permanent,
		Quota:        quota,
	}, true
}

func (b *Bridge) handleGetConnection(w http.ResponseWriter, r *http.Request) {
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil {
		writeAuthExpired(w)
		return
	}
	bal, balanceOK := b.fetchBalance(r.Context())
	_, etag, _ := b.catalog.get(r.Context())
	if !b.isAuthenticated() {
		writeAuthExpired(w)
		return
	}
	if etag != "" {
		w.Header().Set("X-BeefTV-Catalog-ETag", etag)
	}
	displayName := sess.DisplayName
	if displayName == "" {
		displayName = sess.Username
	}
	payload := map[string]any{
		"market": "enterprise",
		"account": map[string]any{
			"id":           sess.UserID,
			"username":     sess.Username,
			"display_name": displayName,
			"email":        "",
		},
		"token_id":           sess.UserID,
		"key_name":           productLabel(),
		"quota_display_type": "POINTS",
		"catalog_etag":       etag,
	}
	if balanceOK {
		payload["points"] = bal.Points
		payload["frozen_points"] = bal.FrozenPoints
		payload["quota"] = bal.Quota
		if bal.Gift != nil {
			payload["gift"] = *bal.Gift
		}
		if bal.Member != nil {
			payload["member"] = *bal.Member
		}
		if bal.Permanent != nil {
			payload["permanent"] = *bal.Permanent
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

func (b *Bridge) handleRedirectWallet(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, b.apiURL("/wallet"), http.StatusFound)
}

func (b *Bridge) handleRedirectUsage(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, b.apiURL("/usage-logs"), http.StatusFound)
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
	bal, balanceOK := b.fetchBalance(r.Context())
	data := map[string]any{
		"currency":            "POINTS",
		"enable_online_topup": false,
		"pay_methods":         []map[string]any{},
		"min_topup":           0,
		"max_topup":           0,
		"amount_options":      []int{},
		"topup_bonus":         map[string]any{"enabled": false, "tiers": []any{}},
		"enable_card_topup":   false,
		"card":                nil,
		"shop_endpoint":       "/api/yundashi/points/shop",
		"orders_endpoint":     "/api/yundashi/points/orders",
	}
	if balanceOK {
		data["points"] = bal.Points
		data["frozen_points"] = bal.FrozenPoints
		data["quota"] = bal.Quota
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "",
		"data":    data,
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
	writeJSON(w, http.StatusGone, map[string]any{
		"success":         false,
		"code":            "points_mode_enabled",
		"message":         "已升级为全积分模式，请前往积分超市或会员中心下单",
		"shop_endpoint":   "/api/yundashi/points/shop",
		"orders_endpoint": "/api/yundashi/points/orders",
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
	writeJSON(w, http.StatusGone, map[string]any{
		"success":         false,
		"code":            "points_mode_enabled",
		"message":         "已升级为全积分模式，请通过积分订单接口查询订单状态",
		"orders_endpoint": "/api/yundashi/points/orders",
	})
}

func (b *Bridge) handleModels(w http.ResponseWriter, r *http.Request) {
	raw, etag, err := b.catalog.get(r.Context())
	if err != nil {
		if errors.Is(err, errUpstreamAuthExpired) {
			writeAuthExpired(w)
			return
		}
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
			Spec    string `json:"spec"`
			Count   int    `json:"count"`
			Seconds int    `json:"seconds"`
		} `json:"targets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	items := make([]map[string]any, 0, len(req.Targets))
	var totalPoints int64
	hasEstimated := false
	for _, t := range req.Targets {
		count := t.Count
		if count <= 0 {
			count = 1
		}
		pointsVal := int64(0)
		basis := "unavailable"
		text := "—"
		if b.points != nil && strings.TrimSpace(t.Model) != "" {
			usage := PointsUsage{Output: int64(count)}
			if strings.EqualFold(strings.TrimSpace(t.Kind), "video") {
				sec := t.Seconds
				if sec <= 0 {
					sec = 5
				}
				usage = PointsUsage{Output: int64(sec * count), VideoWithoutInput: int64(sec * count)}
			}
			est, upErr := b.points.quotePoints(r.Context(), PointsQuoteRequest{
				Model: strings.TrimSpace(t.Model),
				Spec:  strings.TrimSpace(t.Spec),
				Usage: usage,
			})
			if upErr == nil && est != nil {
				if parsed, err := strconv.ParseInt(strings.TrimSpace(est.Points), 10, 64); err == nil && parsed >= 0 {
					pointsVal = parsed
					totalPoints += parsed
					hasEstimated = true
					basis = "points_quote"
					text = fmt.Sprintf("%d 积分", parsed)
				}
			}
		}
		items = append(items, map[string]any{
			"model":  t.Model,
			"kind":   t.Kind,
			"points": strconv.FormatInt(pointsVal, 10),
			"amount": strconv.FormatInt(pointsVal, 10),
			"basis":  basis,
			"text":   text,
		})
	}
	summaryText := "—"
	if hasEstimated {
		summaryText = fmt.Sprintf("%d 积分", totalPoints)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"currency": "POINTS",
		"items":    items,
		"summary": map[string]any{
			"points": strconv.FormatInt(totalPoints, 10),
			"amount": strconv.FormatInt(totalPoints, 10),
			"text":   summaryText,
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
	c.bridge.mu.RLock()
	sess := c.bridge.session
	c.bridge.mu.RUnlock()

	rawItems, err := c.fetchCatalogModels(ctx, sess)
	if err != nil {
		return out, err
	}
	var modelsBody struct {
		Data []rawCatalogModel
	}
	modelsBody.Data = rawItems

	pricingMap := make(map[string]pricingEntry)
	groupRate := 1.0

	overrides := loadCapabilityOverrides()
	items := make([]map[string]any, 0, len(modelsBody.Data))
	for _, m := range modelsBody.Data {
		var pricing *pricingEntry
		if pe, ok := pricingMap[m.ID]; ok {
			entry := pe
			pricing = &entry
		}
		items = append(items, buildBridgeCatalogItem(bridgeCatalogModel{
			ID:              m.ID,
			Object:          m.Object,
			Created:         m.Created,
			OwnedBy:         m.OwnedBy,
			RawType:         m.Type,
			InputModalities: m.InputModalities,
		}, pricing, overrides))
	}

	raw, _ := json.Marshal(map[string]any{
		"object": "list",
		"media_protocol": map[string]any{
			"version": "managed-media-v1",
			// audio 不在这里声明：上游 utoken 没有媒体信封形式的音频任务，
			// 声明了只会让桌面端走一条必失败的路。音频统一回退旧链路 /v1/audio/speech。
			"supported_media_types":   []string{"image", "video"},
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
	if len(items) > 0 {
		c.expiresAt = time.Now().Add(60 * time.Second)
	} else {
		// 空目录不缓存：避免上游短暂返回空列表后锁死 60s。
		c.expiresAt = time.Time{}
	}
	c.mu.Unlock()

	out.raw = raw
	out.etag = etag
	return out, nil
}

// bridgeCatalogModel 是构造一条 /v1/models 条目所需的上游 /v1/modelsinfo 字段。
type bridgeCatalogModel struct {
	ID              string
	Object          string
	Created         int64
	OwnedBy         string
	RawType         string
	InputModalities []string
}

// buildBridgeCatalogItem 组装单条 /v1/models 条目。
//
// 前端 sanitizeChannelModelCatalogItem 只认 camelCase 的 modelType / supportedEndpointTypes，
// 早先这里把上游原始 type 原样写进 modelType、把归一化结果只写在 snake_case 的 model_type /
// capability 上，归一化等于白写（上游 type 为空时 modelType 就是空串，能力判定退回名称启发式）。
// 现在三个字段统一写归一化后的能力值，snake_case 保留做协议兼容，上游原始 type 另存 upstreamType
// 供排查。部署方覆盖表（model-capabilities.json）最后合并，优先级最高。
func buildBridgeCatalogItem(m bridgeCatalogModel, pricing *pricingEntry, overrides map[string]map[string]any) map[string]any {
	capability := inferBridgeCapability(m.ID, m.RawType)
	endpoints := defaultEndpointsForCapability(m.ID, capability)
	item := map[string]any{
		"id":                       m.ID,
		"object":                   m.Object,
		"created":                  m.Created,
		"owned_by":                 m.OwnedBy,
		"displayName":              m.ID,
		"modelType":                capability,
		"model_type":               capability,
		"capability":               capability,
		"supportedEndpointTypes":   endpoints,
		"supported_endpoint_types": endpoints,
	}
	if upstream := strings.TrimSpace(m.RawType); upstream != "" {
		item["upstreamType"] = upstream
	}
	if len(m.InputModalities) > 0 {
		item["inputModalities"] = m.InputModalities
	}
	if pricing != nil {
		item["pricing"] = map[string]any{
			"modelPrice":  pricing.ModelPrice,
			"modelRatio":  pricing.ModelRatio,
			"billingMode": pricing.BillingMode,
		}
	}
	if ov := capabilityOverrideFor(m.ID, overrides); ov != nil {
		for k, v := range ov {
			item[k] = v
		}
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.ID)), "doubao-seedance-2.5") {
		if vc, ok := item["videoCapabilities"].(map[string]any); ok {
			if _, exists := vc["taskTypeConstraints"]; !exists {
				vc["taskTypeConstraints"] = true
			}
		} else {
			item["videoCapabilities"] = map[string]any{"taskTypeConstraints": true}
		}
	}
	syncBridgeCatalogAliases(item)
	return item
}

// bridgeCatalogCamelToSnake 是 /v1/models 里同一字段的两套命名。
// 前端直连渠道目录时（services/api/image-models.ts fetchOpenAIModelCatalog）读的是 snake_case，
// 托管目录与 sanitizeChannelModelCatalogItem 读的是 camelCase；只写一套会让另一半消费者拿不到值。
var bridgeCatalogCamelToSnake = map[string]string{
	"supportedEndpointTypes":   "supported_endpoint_types",
	"inputModalities":          "input_modalities",
	"imageCapabilities":        "image_capabilities",
	"imageCapabilitiesVersion": "image_capabilities_version",
	"videoCapabilities":        "video_capabilities",
	"videoCapabilitiesVersion": "video_capabilities_version",
	"mediaCapabilities":        "media_capabilities",
	"mediaCapabilitiesVersion": "media_capabilities_version",
	"videoPricing":             "video_pricing",
	"defaultParameters":        "default_parameters",
}

// syncBridgeCatalogAliases 补齐缺失的另一套命名（camelCase → snake_case）。
// 只在对方缺失时补，不覆盖显式写入的值，保证覆盖表里两种写法都能生效。
func syncBridgeCatalogAliases(item map[string]any) {
	for camel, snake := range bridgeCatalogCamelToSnake {
		value, ok := item[camel]
		if !ok || value == nil {
			continue
		}
		if _, exists := item[snake]; exists {
			continue
		}
		item[snake] = value
	}
}

// 名称兜底词汇与 backend/internal/beeftv/catalog.go 的端点/名称兜底保持同一套口径，
// 避免同一个模型在托管目录（/beeftv/connection/models）和本地代理（/v1/models）里被判成
// 不同能力，进而只出现在某一类节点的下拉里。
var (
	bridgeVideoNameHints = []string{
		"seedance", "video", "sora", "veo", "kling", "hailuo", "vidu", "pika",
		"runway", "luma", "mochi", "cogvideo", "grok-imagine", "minimax-h3",
	}
	bridgeImageNameHints = []string{
		"seedream", "seededit", "gpt-image", "image", "imagen", "flux",
		"nano-banana", "midjourney", "hy-image", "kolors", "stable-diffusion",
		"sdxl", "sd3", "wanx", "qwen-image",
	}
	bridgeAudioNameHints = []string{
		"tts", "speech", "music", "voice", "audio", "whisper", "asr",
		"transcription", "suno",
	}
)

// inferBridgeCapability 归一化上游模型能力。
//
// 上游 /v1/modelsinfo 的 type 经常为空（聚合网关尤其明显），所以必须靠名称兜底；名称兜底
// 覆盖线上主力模型（seedance / seedream / hailuo / wan3.0-video / minimax-h3 等）。
func inferBridgeCapability(modelID, rawType string) string {
	switch strings.ToLower(strings.TrimSpace(rawType)) {
	case "image":
		return "image"
	case "video":
		return "video"
	case "audio", "tts", "speech", "music":
		return "audio"
	case "text", "chat":
		return "text"
	}
	id := strings.ToLower(strings.TrimSpace(modelID))
	if id == "" {
		return "text"
	}
	if bridgeNameMatches(id, bridgeAudioNameHints) {
		return "audio"
	}
	if bridgeNameMatches(id, bridgeVideoNameHints) {
		return "video"
	}
	// wan2.x / wan3.0-video 是视频模型，wanx 是图片系列，必须排除。
	if strings.Contains(id, "wan") && !strings.Contains(id, "wanx") {
		return "video"
	}
	if bridgeNameMatches(id, bridgeImageNameHints) {
		return "image"
	}
	return "text"
}

func bridgeNameMatches(id string, hints []string) bool {
	for _, hint := range hints {
		if strings.Contains(id, hint) {
			return true
		}
	}
	return false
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

const capabilityOverrideFileName = "model-capabilities.json"

// capabilityOverrideCandidates 返回覆盖表候选路径，按优先级排列：
//  1. <exeDir>/model-capabilities.json（打包时随 payload 落到 exe 同级，Windows 安装目录）
//  2. <exeDir>/../Resources/model-capabilities.json（macOS .app 的 Contents/Resources）
//  3. 仓库内 yuncanvas-shell/catalog/model-capabilities.json（开发态兜底）
func capabilityOverrideCandidates() []string {
	var paths []string
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		exeDir := filepath.Dir(exe)
		paths = append(paths,
			filepath.Join(exeDir, capabilityOverrideFileName),
			filepath.Join(exeDir, "..", "Resources", capabilityOverrideFileName),
		)
	}
	return append(paths, filepath.Join("yuncanvas-shell", "catalog", capabilityOverrideFileName))
}

func loadCapabilityOverrides() map[string]map[string]any {
	return loadCapabilityOverridesFrom(capabilityOverrideCandidates())
}

// loadCapabilityOverridesFrom 是 loadCapabilityOverrides 的纯函数部分，便于单测注入候选路径。
// 取第一个可解析的候选；解析失败继续往下找，避免一个坏文件把仓库兜底也挡掉。
func loadCapabilityOverridesFrom(candidates []string) map[string]map[string]any {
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

// capabilityOverrideFor 取某个模型的覆盖项：先精确匹配，再支持以 "*" 结尾的前缀规则
// （例如 "doubao-seedance-2.0*"），前缀规则里最长的那条生效。
func capabilityOverrideFor(modelID string, overrides map[string]map[string]any) map[string]any {
	if len(overrides) == 0 {
		return nil
	}
	if ov, ok := overrides[modelID]; ok {
		return ov
	}
	var matched map[string]any
	matchedPrefix := -1
	for key, ov := range overrides {
		if !strings.HasSuffix(key, "*") {
			continue
		}
		prefix := strings.TrimSuffix(key, "*")
		if prefix == "" || len(prefix) <= matchedPrefix {
			continue
		}
		if strings.HasPrefix(modelID, prefix) {
			matched = ov
			matchedPrefix = len(prefix)
		}
	}
	return matched
}
