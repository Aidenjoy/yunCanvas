package yundashi

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/browser"
)

const (
	pointsCacheFileName     = "yundashi-points-cache.json"
	pointsSummaryFreshTTL   = 5 * time.Second
	pointsExportMaxRows     = 5000
	pointsBucketMembership  = "membership"
	pointsBucketRecharge    = "recharge"
	pointsBucketFree        = "free"
	pointsLedgerTabEarned   = "earned"
	pointsLedgerTabConsumed = "consumed"
	pointsLedgerTabRefunded = "refunded"
)

var defaultPointsDeductionOrder = []string{
	pointsBucketFree,
	pointsBucketMembership,
	pointsBucketRecharge,
}

var pointsBucketLabels = map[string]string{
	pointsBucketMembership: "会员订购积分",
	pointsBucketRecharge:   "通用充值积分",
	pointsBucketFree:       "免费积分",
}

// PointsBucket describes a single points pool balance and expiry hint.
// All three pools (membership / recharge / free) use unified nextExpireAt / expiringSoon metadata.
type PointsBucket struct {
	Type         string `json:"type"`
	Label        string `json:"label"`
	Balance      int64  `json:"balance"`
	ExpiringSoon int64  `json:"expiringSoon,omitempty"`
	NextExpireAt string `json:"nextExpireAt,omitempty"`
}

type MembershipEntitlement struct {
	TierCode       string `json:"tierCode"`
	TierName       string `json:"tierName"`
	Active         bool   `json:"active"`
	ExpiresAt      string `json:"expiresAt,omitempty"`
	MaxConcurrency int    `json:"maxConcurrency,omitempty"`
	StorageQuotaMB int64  `json:"storageQuotaMb,omitempty"`
	StorageUsedMB  int64  `json:"storageUsedMb,omitempty"`
}

type PointsLinks struct {
	SupportURL string `json:"supportUrl,omitempty"`
}

type PointsSummaryData struct {
	Stale      bool                  `json:"stale,omitempty"`
	MockMode   bool                  `json:"mockMode,omitempty"`
	FetchedAt  string                `json:"fetchedAt,omitempty"`
	Total      int64                 `json:"total"`
	Buckets    []PointsBucket        `json:"buckets"`
	Membership MembershipEntitlement `json:"membership"`
	Links      PointsLinks           `json:"links"`
}

type DeductionOrderData struct {
	Order         []string `json:"order"`
	DefaultOrder  []string `json:"defaultOrder"`
	LockedBuckets []string `json:"lockedBuckets,omitempty"`
	UpdatedAt     string   `json:"updatedAt,omitempty"`
}

type PointsLedgerItem struct {
	ID           string `json:"id"`
	CreatedAt    string `json:"createdAt"`
	Tab          string `json:"tab"`
	Points       int64  `json:"points"`
	BucketType   string `json:"bucketType"`
	BucketLabel  string `json:"bucketLabel"`
	SourceType   string `json:"sourceType,omitempty"`
	EffectiveAt  string `json:"effectiveAt,omitempty"`
	ExpireAt     string `json:"expireAt,omitempty"`
	ProjectName  string `json:"projectName,omitempty"`
	TaskType     string `json:"taskType,omitempty"`
	Model        string `json:"model,omitempty"`
	SpecSummary  string `json:"specSummary,omitempty"`
	TaskID       string `json:"taskId,omitempty"`
	OrderNo      string `json:"orderNo,omitempty"`
	BalanceAfter *int64 `json:"balanceAfter,omitempty"`
	Remark       string `json:"remark,omitempty"`
}

type PointsLedgerSummary struct {
	TotalPoints int64 `json:"totalPoints"`
}

type PointsLedgerData struct {
	Tab      string              `json:"tab"`
	Items    []PointsLedgerItem  `json:"items"`
	Total    int64               `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"pageSize"`
	Summary  PointsLedgerSummary `json:"summary"`
}

type PointsLedgerQuery struct {
	Tab       string
	StartDate string
	EndDate   string
	TaskType  string
	Model     string
	Page      int
	PageSize  int
}

type CashierLaunchRequest struct {
	Scene  string `json:"scene"`  // "mall" | "membership" | "topup"
	Source string `json:"source"` // "topbar" | "error_402" | "ledger"
}

type CashierLaunchData struct {
	Scene       string `json:"scene"`
	Opened      bool   `json:"opened"`
	CheckoutURL string `json:"checkoutUrl,omitempty"`
	TradeNo     string `json:"tradeNo,omitempty"`
	MockMode    bool   `json:"mockMode,omitempty"`
	Message     string `json:"message,omitempty"`
}

type persistedPointsCache struct {
	UserID  int                `json:"user_id"`
	Summary *PointsSummaryData `json:"summary"`
}

type pointsManager struct {
	bridge  *Bridge
	openURL func(string) error

	mu            sync.RWMutex
	cachedUserID  int
	cachedSummary *PointsSummaryData
	cachedAt      time.Time
	mockState     *pointsMockState
}

func (b *Bridge) ensurePointsManager() *pointsManager {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.points == nil {
		pm := &pointsManager{
			bridge:  b,
			openURL: browser.OpenURL,
		}
		pm.loadDiskCacheLocked()
		b.points = pm
	}
	return b.points
}

func (pm *pointsManager) cacheFilePath() string {
	if pm == nil || pm.bridge == nil || strings.TrimSpace(pm.bridge.dataDir) == "" {
		return ""
	}
	return filepath.Join(pm.bridge.dataDir, pointsCacheFileName)
}

func (pm *pointsManager) loadDiskCacheLocked() {
	path := pm.cacheFilePath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var persisted persistedPointsCache
	if json.Unmarshal(raw, &persisted) != nil || persisted.Summary == nil || persisted.UserID <= 0 {
		return
	}
	pm.cachedUserID = persisted.UserID
	pm.cachedSummary = clonePointsSummary(persisted.Summary)
}

func (pm *pointsManager) persistDiskCacheLocked() {
	path := pm.cacheFilePath()
	if path == "" || pm.cachedSummary == nil || pm.cachedUserID <= 0 {
		return
	}
	payload, err := json.Marshal(persistedPointsCache{
		UserID:  pm.cachedUserID,
		Summary: pm.cachedSummary,
	})
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, payload, 0o600)
}

func clonePointsSummary(src *PointsSummaryData) *PointsSummaryData {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Buckets != nil {
		cp.Buckets = make([]PointsBucket, len(src.Buckets))
		copy(cp.Buckets, src.Buckets)
	}
	return &cp
}

func (b *Bridge) currentSessionUserID() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.session == nil {
		return 0
	}
	return b.session.UserID
}

func (pm *pointsManager) currentCachedForUser(userID int) (*PointsSummaryData, time.Time) {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	if pm.cachedSummary == nil {
		return nil, time.Time{}
	}
	if userID > 0 && pm.cachedUserID != 0 && pm.cachedUserID != userID {
		return nil, time.Time{}
	}
	return clonePointsSummary(pm.cachedSummary), pm.cachedAt
}

func (pm *pointsManager) saveCachedSummary(userID int, summary *PointsSummaryData) {
	if summary == nil {
		return
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.cachedUserID = userID
	pm.cachedSummary = clonePointsSummary(summary)
	pm.cachedAt = time.Now()
	pm.persistDiskCacheLocked()
}

func (pm *pointsManager) clearCache() {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.cachedUserID = 0
	pm.cachedSummary = nil
	pm.cachedAt = time.Time{}
	if path := pm.cacheFilePath(); path != "" {
		_ = os.Remove(path)
	}
}

func registerPointsRoutes(api gin.IRouter, b *Bridge) {
	if api == nil || b == nil {
		return
	}
	pm := b.ensurePointsManager()

	api.GET("/yundashi/points/summary", func(c *gin.Context) {
		forceRefresh := strings.TrimSpace(c.Query("refresh")) == "1" || strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true")
		summary, status, errMsg := pm.getSummary(c.Request.Context(), forceRefresh)
		if summary == nil {
			if status == 0 {
				status = http.StatusBadGateway
			}
			c.JSON(status, gin.H{"code": status, "msg": errMsg})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": summary, "msg": "ok"})
	})

	api.GET("/yundashi/points/deduction-order", func(c *gin.Context) {
		data, status, errMsg := pm.getDeductionOrder(c.Request.Context())
		if data == nil {
			c.JSON(status, gin.H{"code": status, "msg": errMsg})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})

	api.PUT("/yundashi/points/deduction-order", func(c *gin.Context) {
		var req struct {
			Order []string `json:"order"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "请求参数格式错误"})
			return
		}
		normalized, err := validateDeductionOrder(req.Order)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": err.Error()})
			return
		}
		data, status, errMsg := pm.saveDeductionOrder(c.Request.Context(), normalized)
		if data == nil {
			c.JSON(status, gin.H{"code": status, "msg": errMsg})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})

	api.POST("/yundashi/points/deduction-order/reset", func(c *gin.Context) {
		data, status, errMsg := pm.resetDeductionOrder(c.Request.Context())
		if data == nil {
			c.JSON(status, gin.H{"code": status, "msg": errMsg})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})

	api.GET("/yundashi/points/ledger", func(c *gin.Context) {
		query := parsePointsLedgerQuery(c)
		data, status, errMsg := pm.getLedger(c.Request.Context(), query)
		if data == nil {
			c.JSON(status, gin.H{"code": status, "msg": errMsg})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})

	api.GET("/yundashi/points/ledger/export", func(c *gin.Context) {
		query := parsePointsLedgerQuery(c)
		csvBytes, filename, status, errMsg := pm.exportLedgerCSV(c.Request.Context(), query)
		if errMsg != "" {
			c.JSON(status, gin.H{"code": status, "msg": errMsg})
			return
		}
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		c.Data(http.StatusOK, "text/csv; charset=utf-8", csvBytes)
	})

	api.POST("/yundashi/points/cashier-launch", func(c *gin.Context) {
		var req CashierLaunchRequest
		_ = c.ShouldBindJSON(&req)
		data, status, errMsg := pm.launchCashier(c.Request.Context(), req)
		if data == nil {
			c.JSON(status, gin.H{"code": status, "msg": errMsg})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})

	api.POST("/yundashi/points/mock/topup", func(c *gin.Context) {
		if !isPointsMockEnabled() {
			c.JSON(http.StatusNotFound, gin.H{"code": http.StatusNotFound, "msg": "mock mode disabled"})
			return
		}
		var req struct {
			Points     int64  `json:"points"`
			BucketType string `json:"bucketType"`
		}
		_ = c.ShouldBindJSON(&req)
		if req.Points <= 0 {
			req.Points = 500
		}
		if strings.TrimSpace(req.BucketType) == "" {
			req.BucketType = pointsBucketRecharge
		}
		summary := pm.mockTopUp(req.BucketType, req.Points)
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": summary, "msg": "ok"})
	})
}

func parsePointsLedgerQuery(c *gin.Context) PointsLedgerQuery {
	tab := normalizeLedgerTab(c.Query("tab"))
	page, _ := strconv.Atoi(strings.TrimSpace(c.Query("page")))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(strings.TrimSpace(c.Query("pageSize")))
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return PointsLedgerQuery{
		Tab:       tab,
		StartDate: strings.TrimSpace(c.Query("startDate")),
		EndDate:   strings.TrimSpace(c.Query("endDate")),
		TaskType:  strings.TrimSpace(c.Query("taskType")),
		Model:     strings.TrimSpace(c.Query("model")),
		Page:      page,
		PageSize:  pageSize,
	}
}

func normalizeLedgerTab(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case pointsLedgerTabConsumed:
		return pointsLedgerTabConsumed
	case pointsLedgerTabRefunded:
		return pointsLedgerTabRefunded
	case pointsLedgerTabEarned, "":
		return pointsLedgerTabEarned
	default:
		return pointsLedgerTabEarned
	}
}

func validateDeductionOrder(raw []string) ([]string, error) {
	if len(raw) != len(defaultPointsDeductionOrder) {
		return nil, errors.New("消耗顺序必须包含全部 3 类积分")
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		key := strings.ToLower(strings.TrimSpace(item))
		if _, ok := pointsBucketLabels[key]; !ok {
			return nil, fmt.Errorf("不支持的积分类型：%s", item)
		}
		if seen[key] {
			return nil, fmt.Errorf("积分类型重复：%s", key)
		}
		seen[key] = true
		out = append(out, key)
	}
	return out, nil
}

func (pm *pointsManager) doPointsUpstream(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	doOnce := func(token string) (*http.Response, error) {
		var reader io.Reader
		if len(bodyBytes) > 0 {
			reader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, pm.bridge.apiURL(path), reader)
		if err != nil {
			return nil, err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if len(bodyBytes) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		return pm.bridge.tokenHTTPClient().Do(req)
	}

	token := pm.bridge.desktopToken()
	if token == "" {
		return nil, errors.New(loginRequiredMessage())
	}
	resp, err := doOnce(token)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		if refreshErr := pm.bridge.refreshSessionCookie(ctx); refreshErr == nil {
			_ = resp.Body.Close()
			return doOnce(pm.bridge.desktopToken())
		}
	}
	return resp, nil
}

func (pm *pointsManager) getSummary(ctx context.Context, forceRefresh bool) (*PointsSummaryData, int, string) {
	if isPointsMockEnabled() {
		return pm.mockGetSummary(forceRefresh)
	}

	userID := pm.bridge.currentSessionUserID()
	if pm.bridge.desktopToken() == "" {
		return nil, http.StatusUnauthorized, loginRequiredMessage()
	}

	if !forceRefresh {
		if cached, fetchedAt := pm.currentCachedForUser(userID); cached != nil && !fetchedAt.IsZero() && time.Since(fetchedAt) < pointsSummaryFreshTTL {
			cached.Stale = false
			return cached, http.StatusOK, ""
		}
	}

	summary, ok := pm.fetchSummaryFromUpstream(ctx)
	if ok && summary != nil {
		pm.saveCachedSummary(userID, summary)
		return clonePointsSummary(summary), http.StatusOK, ""
	}

	// 防归零策略（沿用 a3d899f5）：上游刷新失败时保留同账号缓存并标 stale=true，绝不返回 0 覆盖。
	if cached, _ := pm.currentCachedForUser(userID); cached != nil {
		cached.Stale = true
		return cached, http.StatusOK, ""
	}
	return nil, http.StatusBadGateway, "暂时无法获取积分余额，请稍后重试"
}

func (pm *pointsManager) fetchSummaryFromUpstream(ctx context.Context) (*PointsSummaryData, bool) {
	resp, err := pm.doPointsUpstream(ctx, http.MethodGet, "/api/desktop-auth/points/summary", nil)
	if err != nil {
		log.Printf("[yundashi] fetchPointsSummary request failed: %v", err)
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		log.Printf("[yundashi] fetchPointsSummary returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawErr)))
		return nil, false
	}
	var envelope struct {
		Success bool               `json:"success"`
		Code    *int               `json:"code"`
		Data    *PointsSummaryData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&envelope); err != nil {
		log.Printf("[yundashi] fetchPointsSummary decode failed: %v", err)
		return nil, false
	}
	okResp := envelope.Success || (envelope.Code != nil && *envelope.Code == 0)
	if !okResp || envelope.Data == nil {
		log.Printf("[yundashi] fetchPointsSummary rejected: missing authoritative data")
		return nil, false
	}
	normalized, valid := normalizePointsSummary(envelope.Data)
	if !valid {
		return nil, false
	}
	return normalized, true
}

func normalizePointsSummary(in *PointsSummaryData) (*PointsSummaryData, bool) {
	if in == nil {
		return nil, false
	}
	byType := make(map[string]PointsBucket, len(in.Buckets))
	var sum int64
	for _, b := range in.Buckets {
		key := strings.ToLower(strings.TrimSpace(b.Type))
		label, ok := pointsBucketLabels[key]
		if !ok || b.Balance < 0 {
			continue
		}
		if strings.TrimSpace(b.Label) != "" {
			label = strings.TrimSpace(b.Label)
		}
		b.Type = key
		b.Label = label
		if b.ExpiringSoon < 0 {
			b.ExpiringSoon = 0
		}
		byType[key] = b
		sum += b.Balance
	}
	if len(byType) == 0 && in.Total < 0 {
		return nil, false
	}
	orderedTypes := []string{pointsBucketMembership, pointsBucketRecharge, pointsBucketFree}
	buckets := make([]PointsBucket, 0, len(orderedTypes))
	for _, t := range orderedTypes {
		if b, ok := byType[t]; ok {
			buckets = append(buckets, b)
		} else {
			buckets = append(buckets, PointsBucket{
				Type:    t,
				Label:   pointsBucketLabels[t],
				Balance: 0,
			})
		}
	}
	total := in.Total
	if total <= 0 && sum > 0 {
		total = sum
	}
	if total < 0 {
		return nil, false
	}
	fetchedAt := strings.TrimSpace(in.FetchedAt)
	if fetchedAt == "" {
		fetchedAt = time.Now().UTC().Format(time.RFC3339)
	}
	out := &PointsSummaryData{
		Stale:      false,
		FetchedAt:  fetchedAt,
		Total:      total,
		Buckets:    buckets,
		Membership: in.Membership,
		Links:      in.Links,
	}
	if strings.TrimSpace(out.Membership.TierName) == "" {
		if out.Membership.Active {
			out.Membership.TierName = "会员"
		} else {
			out.Membership.TierName = "免费版"
		}
	}
	if strings.TrimSpace(out.Membership.TierCode) == "" {
		if out.Membership.Active {
			out.Membership.TierCode = "pro"
		} else {
			out.Membership.TierCode = "free"
		}
	}
	return out, true
}

func (pm *pointsManager) getDeductionOrder(ctx context.Context) (*DeductionOrderData, int, string) {
	if isPointsMockEnabled() {
		return pm.mockGetDeductionOrder(), http.StatusOK, ""
	}
	resp, err := pm.doPointsUpstream(ctx, http.MethodGet, "/api/desktop-auth/points/deduction-order", nil)
	if err != nil {
		return nil, http.StatusUnauthorized, err.Error()
	}
	return decodeDeductionOrderResponse(resp)
}

func (pm *pointsManager) saveDeductionOrder(ctx context.Context, order []string) (*DeductionOrderData, int, string) {
	if isPointsMockEnabled() {
		return pm.mockSaveDeductionOrder(order), http.StatusOK, ""
	}
	resp, err := pm.doPointsUpstream(ctx, http.MethodPut, "/api/desktop-auth/points/deduction-order", map[string]any{
		"order": order,
	})
	if err != nil {
		return nil, http.StatusUnauthorized, err.Error()
	}
	return decodeDeductionOrderResponse(resp)
}

func (pm *pointsManager) resetDeductionOrder(ctx context.Context) (*DeductionOrderData, int, string) {
	if isPointsMockEnabled() {
		return pm.mockResetDeductionOrder(), http.StatusOK, ""
	}
	resp, err := pm.doPointsUpstream(ctx, http.MethodPost, "/api/desktop-auth/points/deduction-order/reset", nil)
	if err != nil {
		return nil, http.StatusUnauthorized, err.Error()
	}
	return decodeDeductionOrderResponse(resp)
}

func decodeDeductionOrderResponse(resp *http.Response) (*DeductionOrderData, int, string) {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, mapUpstreamPointsHTTPStatus(resp.StatusCode), readUpstreamErrorMessage(resp.Body, "读取消耗顺序失败")
	}
	var env struct {
		Success bool                `json:"success"`
		Code    *int                `json:"code"`
		Message string              `json:"message"`
		Msg     string              `json:"msg"`
		Data    *DeductionOrderData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil {
		return nil, http.StatusBadGateway, "解析消耗顺序响应失败"
	}
	if !(env.Success || (env.Code != nil && *env.Code == 0)) || env.Data == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = strings.TrimSpace(env.Msg)
		}
		if msg == "" {
			msg = "获取消耗顺序失败"
		}
		return nil, http.StatusBadGateway, msg
	}
	if len(env.Data.DefaultOrder) == 0 {
		env.Data.DefaultOrder = append([]string(nil), defaultPointsDeductionOrder...)
	}
	if len(env.Data.Order) == 0 {
		env.Data.Order = append([]string(nil), env.Data.DefaultOrder...)
	}
	return env.Data, http.StatusOK, ""
}

func (pm *pointsManager) getLedger(ctx context.Context, query PointsLedgerQuery) (*PointsLedgerData, int, string) {
	if isPointsMockEnabled() {
		return pm.mockGetLedger(query), http.StatusOK, ""
	}
	params := buildLedgerURLValues(query)
	resp, err := pm.doPointsUpstream(ctx, http.MethodGet, "/api/desktop-auth/points/ledger?"+params.Encode(), nil)
	if err != nil {
		return nil, http.StatusUnauthorized, err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, mapUpstreamPointsHTTPStatus(resp.StatusCode), readUpstreamErrorMessage(resp.Body, "获取积分明细失败")
	}
	var env struct {
		Success bool              `json:"success"`
		Code    *int              `json:"code"`
		Message string            `json:"message"`
		Data    *PointsLedgerData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&env); err != nil {
		return nil, http.StatusBadGateway, "解析积分明细失败"
	}
	if !(env.Success || (env.Code != nil && *env.Code == 0)) || env.Data == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "获取积分明细失败"
		}
		return nil, http.StatusBadGateway, msg
	}
	if env.Data.Items == nil {
		env.Data.Items = []PointsLedgerItem{}
	}
	env.Data.Tab = query.Tab
	return env.Data, http.StatusOK, ""
}

func buildLedgerURLValues(query PointsLedgerQuery) url.Values {
	params := url.Values{}
	params.Set("tab", normalizeLedgerTab(query.Tab))
	params.Set("page", strconv.Itoa(maxInt(1, query.Page)))
	params.Set("pageSize", strconv.Itoa(maxInt(1, query.PageSize)))
	if query.StartDate != "" {
		params.Set("startDate", query.StartDate)
	}
	if query.EndDate != "" {
		params.Set("endDate", query.EndDate)
	}
	if query.TaskType != "" && query.TaskType != "all" {
		params.Set("taskType", query.TaskType)
	}
	if query.Model != "" {
		params.Set("model", query.Model)
	}
	return params
}

func (pm *pointsManager) exportLedgerCSV(ctx context.Context, query PointsLedgerQuery) ([]byte, string, int, string) {
	tab := normalizeLedgerTab(query.Tab)
	filename := fmt.Sprintf("yundashi-points-%s-%s.csv", tab, time.Now().Format("20060102"))

	var allItems []PointsLedgerItem
	page := 1
	for len(allItems) < pointsExportMaxRows {
		pageQuery := query
		pageQuery.Tab = tab
		pageQuery.Page = page
		pageQuery.PageSize = 100
		data, status, errMsg := pm.getLedger(ctx, pageQuery)
		if data == nil {
			return nil, "", status, errMsg
		}
		allItems = append(allItems, data.Items...)
		if len(data.Items) < 100 || int64(len(allItems)) >= data.Total {
			break
		}
		page++
	}
	if len(allItems) > pointsExportMaxRows {
		allItems = allItems[:pointsExportMaxRows]
	}

	var buf bytes.Buffer
	// UTF-8 BOM for Excel compatibility on Windows/macOS.
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)

	switch tab {
	case pointsLedgerTabEarned:
		_ = w.Write([]string{"时间", "获取来源", "积分类型", "变动积分", "生效时间", "到期时间", "订单号", "备注"})
		for _, item := range allItems {
			_ = w.Write([]string{
				sanitizeCSVCell(item.CreatedAt),
				sanitizeCSVCell(item.SourceType),
				sanitizeCSVCell(bucketLabelOf(item.BucketType, item.BucketLabel)),
				sanitizeCSVCell(fmt.Sprintf("+%d", item.Points)),
				sanitizeCSVCell(item.EffectiveAt),
				sanitizeCSVCell(item.ExpireAt),
				sanitizeCSVCell(item.OrderNo),
				sanitizeCSVCell(item.Remark),
			})
		}
	case pointsLedgerTabRefunded:
		_ = w.Write([]string{"时间", "返还原因", "项目名称", "任务类型", "模型", "返还积分池", "变动积分", "任务 ID"})
		for _, item := range allItems {
			_ = w.Write([]string{
				sanitizeCSVCell(item.CreatedAt),
				sanitizeCSVCell(item.SourceType),
				sanitizeCSVCell(item.ProjectName),
				sanitizeCSVCell(item.TaskType),
				sanitizeCSVCell(stripManagedPrefix(item.Model)),
				sanitizeCSVCell(bucketLabelOf(item.BucketType, item.BucketLabel)),
				sanitizeCSVCell(fmt.Sprintf("+%d", item.Points)),
				sanitizeCSVCell(item.TaskID),
			})
		}
	default: // consumed
		_ = w.Write([]string{"时间", "项目名称", "任务类型", "模型", "规格", "消耗积分池", "变动积分", "任务 ID"})
		for _, item := range allItems {
			_ = w.Write([]string{
				sanitizeCSVCell(item.CreatedAt),
				sanitizeCSVCell(item.ProjectName),
				sanitizeCSVCell(item.TaskType),
				sanitizeCSVCell(stripManagedPrefix(item.Model)),
				sanitizeCSVCell(item.SpecSummary),
				sanitizeCSVCell(bucketLabelOf(item.BucketType, item.BucketLabel)),
				sanitizeCSVCell(fmt.Sprintf("-%d", item.Points)),
				sanitizeCSVCell(item.TaskID),
			})
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, "", http.StatusInternalServerError, "生成导出文件失败"
	}
	return buf.Bytes(), filename, http.StatusOK, ""
}

func sanitizeCSVCell(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Prevent CSV formula injection in spreadsheet apps.
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func bucketLabelOf(bucketType, fallback string) string {
	if strings.TrimSpace(fallback) != "" {
		return strings.TrimSpace(fallback)
	}
	if label, ok := pointsBucketLabels[strings.ToLower(strings.TrimSpace(bucketType))]; ok {
		return label
	}
	return bucketType
}

func stripManagedPrefix(model string) string {
	return strings.TrimPrefix(strings.TrimSpace(model), "beeftv::")
}

func (pm *pointsManager) launchCashier(ctx context.Context, req CashierLaunchRequest) (*CashierLaunchData, int, string) {
	scene := strings.ToLower(strings.TrimSpace(req.Scene))
	switch scene {
	case "mall", "membership", "topup":
	default:
		scene = "mall"
	}
	if isPointsMockEnabled() {
		return pm.mockLaunchCashier(scene), http.StatusOK, ""
	}

	targetURL := ""
	tradeNo := ""
	resp, err := pm.doPointsUpstream(ctx, http.MethodPost, "/api/desktop-auth/points/cashier-launch", map[string]any{
		"scene":  scene,
		"source": strings.TrimSpace(req.Source),
	})
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var env struct {
				Success bool `json:"success"`
				Code    *int `json:"code"`
				Data    struct {
					CheckoutURL string `json:"checkoutUrl"`
					URL         string `json:"url"`
					TradeNo     string `json:"tradeNo"`
				} `json:"data"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env) == nil && (env.Success || (env.Code != nil && *env.Code == 0)) {
				targetURL = strings.TrimSpace(env.Data.CheckoutURL)
				if targetURL == "" {
					targetURL = strings.TrimSpace(env.Data.URL)
				}
				tradeNo = strings.TrimSpace(env.Data.TradeNo)
			}
		}
	}

	if targetURL == "" {
		// 兜底：若 utoken 尚未提供专用免登换票接口，则回退至 canvasBaseUrl 对应 H5 路径。
		switch scene {
		case "membership":
			targetURL = pm.bridge.apiURL("/h5/membership")
		case "topup":
			targetURL = pm.bridge.apiURL("/h5/points-mall?scene=topup")
		default:
			targetURL = pm.bridge.apiURL("/h5/points-mall")
		}
	}

	validated, err := validateCashierURL(pm.bridge.contract.EffectiveBaseURL(), targetURL)
	if err != nil {
		return nil, http.StatusBadRequest, err.Error()
	}

	opened := false
	openMsg := ""
	if pm.openURL != nil {
		if openErr := pm.openURL(validated); openErr != nil {
			openMsg = "无法自动打开系统浏览器，请手动复制链接前往"
		} else {
			opened = true
		}
	}
	return &CashierLaunchData{
		Scene:       scene,
		Opened:      opened,
		CheckoutURL: validated,
		TradeNo:     tradeNo,
		Message:     openMsg,
	}, http.StatusOK, ""
}

func validateCashierURL(baseOrigin, raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil {
		return "", errors.New("收银台地址无效")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("收银台地址协议不受支持")
	}
	base, err := url.Parse(strings.TrimSpace(baseOrigin))
	if err != nil || base.Host == "" {
		return "", errors.New("未配置有效的服务地址")
	}
	if !strings.EqualFold(parsed.Scheme, base.Scheme) || !strings.EqualFold(parsed.Host, base.Host) {
		return "", errors.New("收银台地址不属于当前服务域名")
	}
	return parsed.String(), nil
}

func mapUpstreamPointsHTTPStatus(status int) int {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusBadRequest || status == http.StatusPaymentRequired || status == http.StatusTooManyRequests || status == http.StatusRequestEntityTooLarge:
		return status
	case status >= 500:
		return http.StatusBadGateway
	default:
		return http.StatusBadGateway
	}
}

func readUpstreamErrorMessage(body io.Reader, fallback string) string {
	raw, _ := io.ReadAll(io.LimitReader(body, 32*1024))
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		for _, k := range []string{"message", "msg", "error"} {
			if s, ok := parsed[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return fallback
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
