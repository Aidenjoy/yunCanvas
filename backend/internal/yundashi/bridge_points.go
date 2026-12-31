package yundashi

import (
	"bytes"
	"context"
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
	pointsCacheFileName  = "yundashi-points-cache-v12.json"
	pointsPanelFreshTTL  = 5 * time.Second
	pointsBucketFree     = "free"
	pointsBucketMember   = "member"
	pointsBucketRecharge = "recharge"
	pointsTabEarned      = "earned"
	pointsTabSpent       = "spent"
	pointsTabExpired     = "expired"
)

var defaultPointsOrder = []string{
	pointsBucketFree,
	pointsBucketMember,
	pointsBucketRecharge,
}

var validPointsBuckets = map[string]bool{
	pointsBucketFree:     true,
	pointsBucketMember:   true,
	pointsBucketRecharge: true,
}

var validPointsTaskTypes = map[string]bool{
	"image": true,
	"video": true,
	"text":  true,
	"audio": true,
	"batch": true,
}

var validPointsSources = map[string]bool{
	"register": true,
	"login":    true,
	"member":   true,
	"recharge": true,
}

// PointsBalance represents the v1.2.0 available points balance (all integer strings).
type PointsBalance struct {
	Total    string `json:"total"`
	Free     string `json:"free"`
	Member   string `json:"member"`
	Recharge string `json:"recharge"`
}

// PointsMembership represents the v1.2.0 membership status and entitlements.
type PointsMembership struct {
	Status      string   `json:"status"` // none | active | expired
	PlanID      string   `json:"plan_id"`
	Name        string   `json:"name"`
	Cycle       string   `json:"cycle"` // none | year | quarter | month
	ExpiresAt   int64    `json:"expires_at"`
	AutoRenew   bool     `json:"auto_renew"`
	Concurrency int      `json:"concurrency"`
	StorageGB   int      `json:"storage_gb"`
	Models      []string `json:"models"`
}

// PointsSupport represents the v1.2.0 customer support contact info.
type PointsSupport struct {
	QRURL string `json:"qr_url"`
	Email string `json:"email"`
}

// PointsPanelData represents GET /api/canvas/points data payload.
type PointsPanelData struct {
	Balance    PointsBalance    `json:"balance"`
	Membership PointsMembership `json:"membership"`
	Support    PointsSupport    `json:"support"`
	Order      []string         `json:"order"`
	Zone       string           `json:"zone"`
	ServerTime int64            `json:"server_time"`
	// Local bridge metadata (non-authoritative UI hints)
	Stale    bool `json:"stale,omitempty"`
	MockMode bool `json:"mockMode,omitempty"`
}

// PointsOrderData represents PUT /api/canvas/points/order data payload.
type PointsOrderData struct {
	Order []string `json:"order"`
}

// PointsDetailItem represents an item in GET /api/canvas/points/details (earned / spent / expired).
type PointsDetailItem struct {
	ID             string `json:"id"`
	Time           int64  `json:"time"`
	BatchID        string `json:"batch_id"`
	Points         string `json:"points"`
	Source         string `json:"source,omitempty"`
	Detail         string `json:"detail,omitempty"`
	EffectiveAt    int64  `json:"effective_at,omitempty"`
	ExpiresAt      int64  `json:"expires_at,omitempty"`
	Action         string `json:"action,omitempty"`
	TaskType       string `json:"task_type,omitempty"`
	TaskID         string `json:"task_id,omitempty"`
	Project        string `json:"project,omitempty"`
	Model          string `json:"model,omitempty"`
	RecordID       string `json:"record_id,omitempty"`
	OriginalID     string `json:"original_id,omitempty"`
	OriginalPoints string `json:"original_points,omitempty"`
}

// PointsDetailsData represents GET /api/canvas/points/details data payload.
type PointsDetailsData struct {
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
	Total    int64              `json:"total"`
	Items    []PointsDetailItem `json:"items"`
}

// PointsDetailsQuery represents sanitized query params for details / export.
type PointsDetailsQuery struct {
	Tab      string
	From     int64
	Until    int64
	TaskType string
	Model    string
	Source   string
	Page     int
	PageSize int
}

// PointsUpstreamError carries structured upstream error details.
type PointsUpstreamError struct {
	Status  int
	Code    string
	Message string
}

type CashierLaunchRequest struct {
	Scene  string `json:"scene"`  // "mall" | "membership" | "topup" | "orders" | "details"
	Source string `json:"source"` // "topbar" | "error_402" | "ledger" | "account"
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
	UserID int              `json:"user_id"`
	Panel  *PointsPanelData `json:"panel"`
}

type pointsManager struct {
	bridge  *Bridge
	openURL func(string) error

	mu            sync.RWMutex
	cachedUser    int
	cachedPanel   *PointsPanelData
	cachedAt      time.Time
	cachedRates   *PointsRatesData
	cachedRatesAt time.Time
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
	if json.Unmarshal(raw, &persisted) != nil || persisted.Panel == nil || persisted.UserID <= 0 {
		return
	}
	pm.cachedUser = persisted.UserID
	pm.cachedPanel = clonePointsPanel(persisted.Panel)
}

func (pm *pointsManager) persistDiskCacheLocked() {
	path := pm.cacheFilePath()
	if path == "" || pm.cachedPanel == nil || pm.cachedUser <= 0 {
		return
	}
	payload, err := json.Marshal(persistedPointsCache{
		UserID: pm.cachedUser,
		Panel:  pm.cachedPanel,
	})
	if err != nil {
		return
	}
	_ = atomicWriteFile(path, payload, 0o600)
}

func clonePointsPanel(src *PointsPanelData) *PointsPanelData {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Order != nil {
		cp.Order = append([]string(nil), src.Order...)
	}
	if src.Membership.Models != nil {
		cp.Membership.Models = append([]string(nil), src.Membership.Models...)
	} else {
		cp.Membership.Models = []string{}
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

func (pm *pointsManager) currentCachedForUser(userID int) (*PointsPanelData, time.Time) {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	if pm.cachedPanel == nil {
		return nil, time.Time{}
	}
	if userID > 0 && pm.cachedUser != 0 && pm.cachedUser != userID {
		return nil, time.Time{}
	}
	return clonePointsPanel(pm.cachedPanel), pm.cachedAt
}

func (pm *pointsManager) saveCachedPanel(userID int, panel *PointsPanelData) {
	if panel == nil {
		return
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.cachedUser = userID
	pm.cachedPanel = clonePointsPanel(panel)
	pm.cachedAt = time.Now()
	pm.persistDiskCacheLocked()
}

func (pm *pointsManager) clearCache() {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.cachedUser = 0
	pm.cachedPanel = nil
	pm.cachedAt = time.Time{}
	if path := pm.cacheFilePath(); path != "" {
		_ = os.Remove(path)
	}
}

func writePointsSuccess(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
}

func writePointsError(c *gin.Context, err *PointsUpstreamError) {
	status := http.StatusBadGateway
	code := ""
	msg := "请求失败"
	if err != nil {
		if err.Status > 0 {
			status = err.Status
		}
		code = strings.TrimSpace(err.Code)
		if strings.TrimSpace(err.Message) != "" {
			msg = strings.TrimSpace(err.Message)
		}
	}
	body := gin.H{
		"success": false,
		"message": msg,
	}
	if code != "" {
		body["code"] = code
	}
	c.JSON(status, body)
}

func registerPointsRoutes(api gin.IRouter, b *Bridge) {
	if api == nil || b == nil {
		return
	}
	pm := b.ensurePointsManager()
	registerPointsBillingRoutes(api, pm)

	handlePanel := func(c *gin.Context) {
		forceRefresh := strings.TrimSpace(c.Query("refresh")) == "1" || strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true")
		panel, upErr := pm.getPanel(c.Request.Context(), forceRefresh)
		if panel == nil {
			writePointsError(c, upErr)
			return
		}
		writePointsSuccess(c, panel)
	}
	api.GET("/yundashi/points/panel", handlePanel)
	api.GET("/yundashi/points/summary", handlePanel)

	api.PUT("/yundashi/points/order", func(c *gin.Context) {
		var req struct {
			Order []string `json:"order"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: "参数或筛选条件不合法",
			})
			return
		}
		normalized, err := validatePointsOrder(req.Order)
		if err != nil {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: err.Error(),
			})
			return
		}
		data, upErr := pm.saveOrder(c.Request.Context(), normalized)
		if data == nil {
			writePointsError(c, upErr)
			return
		}
		writePointsSuccess(c, data)
	})

	api.GET("/yundashi/points/details", func(c *gin.Context) {
		query, err := parsePointsDetailsQuery(c, false)
		if err != nil {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: err.Error(),
			})
			return
		}
		data, upErr := pm.getDetails(c.Request.Context(), query)
		if data == nil {
			writePointsError(c, upErr)
			return
		}
		writePointsSuccess(c, data)
	})

	api.GET("/yundashi/points/export", func(c *gin.Context) {
		query, err := parsePointsDetailsQuery(c, true)
		if err != nil {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: err.Error(),
			})
			return
		}
		pm.handleExportCSV(c, query)
	})

	api.POST("/yundashi/points/cashier-launch", func(c *gin.Context) {
		var req CashierLaunchRequest
		_ = c.ShouldBindJSON(&req)
		data, upErr := pm.launchCashier(c.Request.Context(), req)
		if data == nil {
			writePointsError(c, upErr)
			return
		}
		writePointsSuccess(c, data)
	})

	api.POST("/yundashi/points/mock/topup", func(c *gin.Context) {
		if !isPointsMockEnabled() {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusNotFound,
				Code:    "NOT_FOUND",
				Message: "mock mode disabled",
			})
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
		panel := pm.mockTopUp(req.BucketType, req.Points)
		writePointsSuccess(c, panel)
	})
}

func normalizePointsTab(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case pointsTabSpent:
		return pointsTabSpent
	case pointsTabExpired:
		return pointsTabExpired
	case pointsTabEarned, "":
		return pointsTabEarned
	default:
		return pointsTabEarned
	}
}

func parsePointsDetailsQuery(c *gin.Context, forExport bool) (PointsDetailsQuery, error) {
	tab := normalizePointsTab(c.Query("tab"))

	var fromVal, untilVal int64
	if rawFrom := strings.TrimSpace(c.Query("from")); rawFrom != "" {
		v, err := strconv.ParseInt(rawFrom, 10, 64)
		if err != nil || v <= 0 {
			return PointsDetailsQuery{}, errors.New("参数 from 不合法")
		}
		fromVal = v
	}
	if rawUntil := strings.TrimSpace(c.Query("until")); rawUntil != "" {
		v, err := strconv.ParseInt(rawUntil, 10, 64)
		if err != nil || v <= 0 {
			return PointsDetailsQuery{}, errors.New("参数 until 不合法")
		}
		untilVal = v
	}
	if fromVal > 0 && untilVal > 0 && untilVal <= fromVal {
		return PointsDetailsQuery{}, errors.New("结束时间必须大于开始时间")
	}

	var taskType, model, source string
	switch tab {
	case pointsTabSpent:
		tt := strings.ToLower(strings.TrimSpace(c.Query("task_type")))
		if validPointsTaskTypes[tt] {
			taskType = tt
		}
		m := strings.TrimSpace(c.Query("model"))
		if len(m) > 256 {
			m = m[:256]
		}
		model = m
	case pointsTabExpired:
		src := strings.ToLower(strings.TrimSpace(c.Query("source")))
		if validPointsSources[src] {
			source = src
		}
	}

	page := 1
	pageSize := 20
	if !forExport {
		if p, err := strconv.Atoi(strings.TrimSpace(c.Query("page"))); err == nil && p >= 1 {
			page = p
		}
		if ps, err := strconv.Atoi(strings.TrimSpace(c.Query("page_size"))); err == nil && ps > 0 {
			pageSize = ps
		}
		if pageSize > 100 {
			pageSize = 100
		}
	}

	return PointsDetailsQuery{
		Tab:      tab,
		From:     fromVal,
		Until:    untilVal,
		TaskType: taskType,
		Model:    model,
		Source:   source,
		Page:     page,
		PageSize: pageSize,
	}, nil
}

func buildPointsQueryValues(q PointsDetailsQuery, forExport bool) url.Values {
	params := url.Values{}
	tab := normalizePointsTab(q.Tab)
	params.Set("tab", tab)

	if q.From > 0 && (q.Until == 0 || q.Until > q.From) {
		params.Set("from", strconv.FormatInt(q.From, 10))
	}
	if q.Until > 0 && (q.From == 0 || q.Until > q.From) {
		params.Set("until", strconv.FormatInt(q.Until, 10))
	}

	switch tab {
	case pointsTabSpent:
		if validPointsTaskTypes[q.TaskType] {
			params.Set("task_type", q.TaskType)
		}
		if m := strings.TrimSpace(q.Model); m != "" {
			if len(m) > 256 {
				m = m[:256]
			}
			params.Set("model", m)
		}
	case pointsTabExpired:
		if validPointsSources[q.Source] {
			params.Set("source", q.Source)
		}
	}

	if !forExport {
		page := maxInt(1, q.Page)
		pageSize := q.PageSize
		if pageSize <= 0 {
			pageSize = 20
		}
		if pageSize > 100 {
			pageSize = 100
		}
		params.Set("page", strconv.Itoa(page))
		params.Set("page_size", strconv.Itoa(pageSize))
	}

	return params
}

func validatePointsOrder(raw []string) ([]string, error) {
	if len(raw) != len(defaultPointsOrder) {
		return nil, errors.New("消耗顺序必须包含全部 3 类积分")
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		key := strings.ToLower(strings.TrimSpace(item))
		if !validPointsBuckets[key] {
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

// doCanvasPointsUpstream proxies requests to /api/canvas/points* using the current session Cookie.
// JSON write requests (PUT/POST) attach X-Operation: 1 and same-origin Origin/Referer headers.
func (pm *pointsManager) doCanvasPointsUpstream(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}

	baseOrigin := strings.TrimRight(pm.bridge.contract.EffectiveBaseURL(), "/")
	isWrite := method == http.MethodPut || method == http.MethodPost || method == http.MethodPatch || method == http.MethodDelete

	doOnce := func() (*http.Response, error) {
		var reader io.Reader
		if len(bodyBytes) > 0 {
			reader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, pm.bridge.apiURL(path), reader)
		if err != nil {
			return nil, err
		}
		if isWrite {
			req.Header.Set("X-Operation", "1")
			if baseOrigin != "" {
				req.Header.Set("Origin", baseOrigin)
				req.Header.Set("Referer", baseOrigin+"/")
			}
			req.Header.Set("Content-Type", "application/json")
		}
		return pm.bridge.sessionHTTPClient().Do(req)
	}

	if u, parseErr := url.Parse(pm.bridge.apiURL(path)); parseErr == nil {
		pm.bridge.mu.RLock()
		jar := pm.bridge.jar
		pm.bridge.mu.RUnlock()
		if jar == nil || len(jar.Cookies(u)) == 0 {
			_ = pm.bridge.refreshSessionCookie(ctx)
		}
	}

	resp, err := doOnce()
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		if refreshErr := pm.bridge.refreshSessionCookieWithForce(ctx, true); refreshErr == nil {
			_ = resp.Body.Close()
			return doOnce()
		}
	}
	return resp, nil
}

func parseUpstreamPointsError(resp *http.Response, fallbackMsg string) *PointsUpstreamError {
	status := resp.StatusCode
	if status <= 0 {
		status = http.StatusBadGateway
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	var parsed struct {
		Message string `json:"message"`
		Msg     string `json:"msg"`
		Code    string `json:"code"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) == nil {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Msg)
		}
		if msg == "" {
			msg = strings.TrimSpace(parsed.Error)
		}
		if msg == "" {
			msg = fallbackMsg
		}
		return &PointsUpstreamError{
			Status:  status,
			Code:    strings.TrimSpace(parsed.Code),
			Message: msg,
		}
	}
	return &PointsUpstreamError{
		Status:  status,
		Message: fallbackMsg,
	}
}

func (pm *pointsManager) getPanel(ctx context.Context, forceRefresh bool) (*PointsPanelData, *PointsUpstreamError) {
	if isPointsMockEnabled() {
		return pm.mockGetPanel(forceRefresh)
	}

	userID := pm.bridge.currentSessionUserID()
	if !forceRefresh {
		if cached, fetchedAt := pm.currentCachedForUser(userID); cached != nil && !fetchedAt.IsZero() && time.Since(fetchedAt) < pointsPanelFreshTTL {
			cached.Stale = false
			return cached, nil
		}
	}

	panel, upErr := pm.fetchPanelFromUpstream(ctx)
	if upErr == nil && panel != nil {
		pm.saveCachedPanel(userID, panel)
		return clonePointsPanel(panel), nil
	}

	// 401/403 鉴权失败直接透传，不掩盖过期态
	if upErr != nil && (upErr.Status == http.StatusUnauthorized || upErr.Status == http.StatusForbidden) {
		return nil, upErr
	}

	// 防归零策略：上游网络/503 失败时保留同账号缓存并标 stale=true
	if cached, _ := pm.currentCachedForUser(userID); cached != nil {
		cached.Stale = true
		return cached, nil
	}
	if upErr != nil {
		return nil, upErr
	}
	return nil, &PointsUpstreamError{
		Status:  http.StatusServiceUnavailable,
		Code:    "UNAVAILABLE",
		Message: "暂时无法获取积分余额，请稍后重试",
	}
}

func (pm *pointsManager) fetchPanelFromUpstream(ctx context.Context) (*PointsPanelData, *PointsUpstreamError) {
	resp, err := pm.doCanvasPointsUpstream(ctx, http.MethodGet, "/api/canvas/points", nil)
	if err != nil {
		log.Printf("[yundashi] fetchCanvasPointsPanel request failed: %v", err)
		return nil, &PointsUpstreamError{
			Status:  http.StatusServiceUnavailable,
			Code:    "UNAVAILABLE",
			Message: "暂时无法连接积分服务，请稍后重试",
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, parseUpstreamPointsError(resp, "获取积分面板失败")
	}
	var env struct {
		Success bool             `json:"success"`
		Message string           `json:"message"`
		Code    string           `json:"code"`
		Data    *PointsPanelData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&env); err != nil {
		log.Printf("[yundashi] fetchCanvasPointsPanel decode failed: %v", err)
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Message: "解析积分面板响应失败",
		}
	}
	if !env.Success || env.Data == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "获取积分面板失败"
		}
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Code:    strings.TrimSpace(env.Code),
			Message: msg,
		}
	}
	return normalizePointsPanel(env.Data), nil
}

func normalizePointsPanel(in *PointsPanelData) *PointsPanelData {
	cp := clonePointsPanel(in)
	if strings.TrimSpace(cp.Balance.Total) == "" {
		cp.Balance.Total = "0"
	}
	if strings.TrimSpace(cp.Balance.Free) == "" {
		cp.Balance.Free = "0"
	}
	if strings.TrimSpace(cp.Balance.Member) == "" {
		cp.Balance.Member = "0"
	}
	if strings.TrimSpace(cp.Balance.Recharge) == "" {
		cp.Balance.Recharge = "0"
	}
	if cp.Membership.Status == "" {
		cp.Membership.Status = "none"
	}
	if cp.Membership.Cycle == "" {
		cp.Membership.Cycle = "none"
	}
	if cp.Membership.Status == "none" && cp.Membership.StorageGB <= 0 {
		cp.Membership.StorageGB = 3
	}
	if cp.Membership.Models == nil {
		cp.Membership.Models = []string{}
	}
	if len(cp.Order) != len(defaultPointsOrder) {
		cp.Order = append([]string(nil), defaultPointsOrder...)
	}
	if strings.TrimSpace(cp.Zone) == "" {
		cp.Zone = "Asia/Shanghai"
	}
	if cp.ServerTime <= 0 {
		cp.ServerTime = time.Now().Unix()
	}
	cp.Stale = false
	return cp
}

func (pm *pointsManager) saveOrder(ctx context.Context, order []string) (*PointsOrderData, *PointsUpstreamError) {
	if isPointsMockEnabled() {
		return pm.mockSaveOrder(order), nil
	}
	resp, err := pm.doCanvasPointsUpstream(ctx, http.MethodPut, "/api/canvas/points/order", map[string]any{
		"order": order,
	})
	if err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusServiceUnavailable,
			Code:    "UNAVAILABLE",
			Message: "暂时无法连接积分服务，请稍后重试",
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, parseUpstreamPointsError(resp, "保存消耗顺序失败")
	}
	var env struct {
		Success bool             `json:"success"`
		Message string           `json:"message"`
		Code    string           `json:"code"`
		Data    *PointsOrderData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Message: "解析消耗顺序响应失败",
		}
	}
	if !env.Success || env.Data == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "保存消耗顺序失败"
		}
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Code:    strings.TrimSpace(env.Code),
			Message: msg,
		}
	}
	if len(env.Data.Order) != len(defaultPointsOrder) {
		env.Data.Order = append([]string(nil), order...)
	}
	return env.Data, nil
}

func (pm *pointsManager) getDetails(ctx context.Context, query PointsDetailsQuery) (*PointsDetailsData, *PointsUpstreamError) {
	if isPointsMockEnabled() {
		return pm.mockGetDetails(query)
	}
	params := buildPointsQueryValues(query, false)
	resp, err := pm.doCanvasPointsUpstream(ctx, http.MethodGet, "/api/canvas/points/details?"+params.Encode(), nil)
	if err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusServiceUnavailable,
			Code:    "UNAVAILABLE",
			Message: "暂时无法连接积分服务，请稍后重试",
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, parseUpstreamPointsError(resp, "获取积分明细失败")
	}
	var env struct {
		Success bool               `json:"success"`
		Message string             `json:"message"`
		Code    string             `json:"code"`
		Data    *PointsDetailsData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&env); err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Message: "解析积分明细失败",
		}
	}
	if !env.Success || env.Data == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "获取积分明细失败"
		}
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Code:    strings.TrimSpace(env.Code),
			Message: msg,
		}
	}
	if env.Data.Items == nil {
		env.Data.Items = []PointsDetailItem{}
	}
	return filterPointsDetailsDataByRange(env.Data, query), nil
}

func (pm *pointsManager) handleExportCSV(c *gin.Context, query PointsDetailsQuery) {
	tab := normalizePointsTab(query.Tab)
	defaultFilename := fmt.Sprintf("points-%s.csv", tab)

	if isPointsMockEnabled() {
		csvBytes, upErr := pm.mockExportCSV(query)
		if upErr != nil {
			writePointsError(c, upErr)
			return
		}
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, defaultFilename))
		c.Data(http.StatusOK, "text/csv; charset=utf-8", csvBytes)
		return
	}

	params := buildPointsQueryValues(query, true)
	resp, err := pm.doCanvasPointsUpstream(c.Request.Context(), http.MethodGet, "/api/canvas/points/export?"+params.Encode(), nil)
	if err != nil {
		writePointsError(c, &PointsUpstreamError{
			Status:  http.StatusServiceUnavailable,
			Code:    "UNAVAILABLE",
			Message: "暂时无法连接积分服务，请稍后重试",
		})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writePointsError(c, parseUpstreamPointsError(resp, "导出积分明细失败"))
		return
	}

	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "text/csv; charset=utf-8"
	}
	disposition := strings.TrimSpace(resp.Header.Get("Content-Disposition"))
	if disposition == "" {
		disposition = fmt.Sprintf(`attachment; filename="%s"`, defaultFilename)
	}
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", disposition)
	bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if readErr != nil {
		writePointsError(c, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Message: "读取导出文件失败",
		})
		return
	}
	filteredCSV := filterPointsCSVByRange(bodyBytes, query)
	c.Data(http.StatusOK, contentType, filteredCSV)
}
