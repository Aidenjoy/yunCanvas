package yundashi

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	envPointsMock         = "YUNDASHI_POINTS_MOCK"
	envPointsMockScenario = "YUNDASHI_POINTS_MOCK_SCENARIO"
)

var shanghaiLoc = time.FixedZone("Asia/Shanghai", 8*3600)

type pointsMockState struct {
	scenario string
	panel    *PointsPanelData
	earned   []PointsDetailItem
	spent    []PointsDetailItem
	expired  []PointsDetailItem
}

func isPointsMockEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(envPointsMock)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func currentPointsMockScenario() string {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(envPointsMockScenario)))
	if v == "" {
		return "normal"
	}
	return v
}

func (pm *pointsManager) ensureMockStateLocked() *pointsMockState {
	scenario := currentPointsMockScenario()
	if pm.mockState != nil && pm.mockState.scenario == scenario {
		return pm.mockState
	}

	now := time.Now()
	nowUnix := now.Unix()
	memberExpireUnix := now.AddDate(0, 1, 0).Unix()

	var freeBal, memberBal, rechargeBal int64
	membership := PointsMembership{
		Status:      "active",
		PlanID:      "advanced",
		Name:        "进阶版",
		Cycle:       "month",
		ExpiresAt:   memberExpireUnix,
		AutoRenew:   true,
		Concurrency: 8,
		StorageGB:   20,
		Models:      []string{},
	}

	switch scenario {
	case "low":
		freeBal, memberBal, rechargeBal = 5, 12, 8
	case "zero":
		freeBal, memberBal, rechargeBal = 0, 0, 0
		membership = PointsMembership{
			Status:      "none",
			PlanID:      "",
			Name:        "",
			Cycle:       "none",
			ExpiresAt:   0,
			AutoRenew:   false,
			Concurrency: 0,
			StorageGB:   3,
			Models:      []string{},
		}
	case "expired_member":
		freeBal, memberBal, rechargeBal = 20, 0, 100
		membership = PointsMembership{
			Status:      "expired",
			PlanID:      "standard",
			Name:        "标准版",
			Cycle:       "month",
			ExpiresAt:   now.AddDate(0, 0, -3).Unix(),
			AutoRenew:   false,
			Concurrency: 0,
			StorageGB:   3,
			Models:      []string{},
		}
	case "vip":
		freeBal, memberBal, rechargeBal = 300, 4800, 3200
		membership = PointsMembership{
			Status:      "active",
			PlanID:      "supreme",
			Name:        "至尊版",
			Cycle:       "year",
			ExpiresAt:   now.AddDate(1, 0, 0).Unix(),
			AutoRenew:   false,
			Concurrency: 16,
			StorageGB:   200,
			Models:      []string{},
		}
	default: // normal / stale_error / expired_pending
		freeBal, memberBal, rechargeBal = 100, 1200, 680
	}

	totalBal := freeBal + memberBal + rechargeBal
	panel := &PointsPanelData{
		Balance: PointsBalance{
			Total:    strconv.FormatInt(totalBal, 10),
			Free:     strconv.FormatInt(freeBal, 10),
			Member:   strconv.FormatInt(memberBal, 10),
			Recharge: strconv.FormatInt(rechargeBal, 10),
		},
		Membership: membership,
		Support: PointsSupport{
			QRURL: "",
			Email: "support@yundashi.com",
		},
		Order:      append([]string(nil), defaultPointsOrder...),
		Zone:       "Asia/Shanghai",
		ServerTime: nowUnix,
		MockMode:   true,
	}

	earned, spent, expired := buildMockDetailSamples(now)
	pm.mockState = &pointsMockState{
		scenario: scenario,
		panel:    panel,
		earned:   earned,
		spent:    spent,
		expired:  expired,
	}
	return pm.mockState
}

func buildMockDetailSamples(now time.Time) (earned, spent, expired []PointsDetailItem) {
	nowSH := now.In(shanghaiLoc)
	todayStart := time.Date(nowSH.Year(), nowSH.Month(), nowSH.Day(), 0, 0, 0, 0, shanghaiLoc)
	tomorrowStart := todayStart.AddDate(0, 0, 1)

	earned = []PointsDetailItem{
		{
			ID:          "1001",
			Time:        now.Add(-2 * time.Hour).Unix(),
			BatchID:     "901",
			EffectiveAt: now.Add(-2 * time.Hour).Unix(),
			ExpiresAt:   now.AddDate(0, 0, 31).Unix(),
			Points:      "80",
			Source:      "register",
			Detail:      "注册礼",
		},
		{
			ID:          "1002",
			Time:        todayStart.Add(8 * time.Hour).Unix(),
			BatchID:     "902",
			EffectiveAt: todayStart.Add(8 * time.Hour).Unix(),
			ExpiresAt:   tomorrowStart.Unix(),
			Points:      "20",
			Source:      "login",
			Detail:      "每日登录",
		},
		{
			ID:          "1003",
			Time:        now.Add(-48 * time.Hour).Unix(),
			BatchID:     "903",
			EffectiveAt: now.Add(-48 * time.Hour).Unix(),
			ExpiresAt:   now.AddDate(0, 1, 0).Unix(),
			Points:      "1200",
			Source:      "member",
			Detail:      "进阶版月度发放",
		},
		{
			ID:          "1004",
			Time:        now.Add(-72 * time.Hour).Unix(),
			BatchID:     "904",
			EffectiveAt: now.Add(-72 * time.Hour).Unix(),
			ExpiresAt:   now.AddDate(2, 0, 0).Unix(),
			Points:      "680",
			Source:      "recharge",
			Detail:      "轻量尝鲜充值包",
		},
	}

	spent = []PointsDetailItem{
		{
			ID:         "2003",
			Time:       now.Add(-30 * time.Minute).Unix(),
			BatchID:    "901",
			ExpiresAt:  now.AddDate(0, 0, 31).Unix(),
			Points:     "80",
			Action:     "refund",
			TaskType:   "video",
			TaskID:     "yh_701",
			Project:    "赛博朋克短片",
			Model:      "doubao-seedance-2.5",
			Detail:     "720p · 5秒",
			RecordID:   "803",
			OriginalID: "802",
		},
		{
			ID:         "2002",
			Time:       now.Add(-35 * time.Minute).Unix(),
			BatchID:    "901",
			ExpiresAt:  now.AddDate(0, 0, 31).Unix(),
			Points:     "80",
			Action:     "debit",
			TaskType:   "video",
			TaskID:     "yh_701",
			Project:    "赛博朋克短片",
			Model:      "doubao-seedance-2.5",
			Detail:     "720p · 5秒",
			RecordID:   "802",
			OriginalID: "",
		},
		{
			ID:         "2001",
			Time:       now.Add(-3 * time.Hour).Unix(),
			BatchID:    "902",
			ExpiresAt:  tomorrowStart.Unix(),
			Points:     "12",
			Action:     "debit",
			TaskType:   "image",
			TaskID:     "yh_698",
			Project:    "品牌主视觉海报",
			Model:      "doubao-seedream-4.0",
			Detail:     "2048x2048 · 4 张",
			RecordID:   "801",
			OriginalID: "",
		},
	}

	expired = []PointsDetailItem{
		{
			ID:             "3001",
			BatchID:        "880",
			Time:           todayStart.Unix(),
			Source:         "login",
			Detail:         "每日登录",
			EffectiveAt:    todayStart.Add(-16 * time.Hour).Unix(),
			OriginalPoints: "20",
			Points:         "8",
		},
		{
			ID:             "3002",
			BatchID:        "871",
			Time:           todayStart.AddDate(0, 0, -5).Unix(),
			Source:         "register",
			Detail:         "注册礼",
			EffectiveAt:    todayStart.AddDate(0, 0, -36).Unix(),
			OriginalPoints: "80",
			Points:         "15",
		},
	}

	return earned, spent, expired
}

func (pm *pointsManager) mockGetPanel(forceRefresh bool) (*PointsPanelData, *PointsUpstreamError) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	scenario := currentPointsMockScenario()
	if scenario == "stale_error" {
		if pm.cachedPanel != nil {
			cp := clonePointsPanel(pm.cachedPanel)
			cp.Stale = true
			cp.MockMode = true
			return cp, nil
		}
		return nil, &PointsUpstreamError{
			Status:  http.StatusServiceUnavailable,
			Code:    "UNAVAILABLE",
			Message: "模拟上游超时：暂无可用积分缓存",
		}
	}

	st := pm.ensureMockStateLocked()
	if forceRefresh {
		st.panel.ServerTime = time.Now().Unix()
	}
	cp := clonePointsPanel(st.panel)
	cp.MockMode = true
	pm.cachedPanel = clonePointsPanel(cp)
	pm.cachedAt = time.Now()
	return cp, nil
}

func (pm *pointsManager) mockSaveOrder(order []string) *PointsOrderData {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	st := pm.ensureMockStateLocked()
	st.panel.Order = append([]string(nil), order...)
	return &PointsOrderData{
		Order: append([]string(nil), st.panel.Order...),
	}
}

func (pm *pointsManager) mockFilterDetailsLocked(query PointsDetailsQuery) ([]PointsDetailItem, *PointsUpstreamError) {
	st := pm.ensureMockStateLocked()
	tab := normalizePointsTab(query.Tab)

	if tab == pointsTabExpired && currentPointsMockScenario() == "expired_pending" {
		return nil, &PointsUpstreamError{
			Status:  http.StatusUnprocessableEntity,
			Code:    "RULE_PENDING",
			Message: "过期明细暂未开放",
		}
	}

	var src []PointsDetailItem
	switch tab {
	case pointsTabSpent:
		src = st.spent
	case pointsTabExpired:
		src = st.expired
	default:
		src = st.earned
	}

	filtered := make([]PointsDetailItem, 0, len(src))
	for _, item := range src {
		if query.From > 0 && item.Time < query.From {
			continue
		}
		if query.Until > 0 && item.Time >= query.Until {
			continue
		}
		if tab == pointsTabSpent {
			if query.TaskType != "" && item.TaskType != query.TaskType {
				continue
			}
			if query.Model != "" && item.Model != query.Model {
				continue
			}
		}
		if tab == pointsTabExpired {
			if query.Source != "" && item.Source != query.Source {
				continue
			}
		}
		filtered = append(filtered, item)
	}
	return filtered, nil
}

func (pm *pointsManager) mockGetDetails(query PointsDetailsQuery) (*PointsDetailsData, *PointsUpstreamError) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	filtered, upErr := pm.mockFilterDetailsLocked(query)
	if upErr != nil {
		return nil, upErr
	}

	page := maxInt(1, query.Page)
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	startIdx := (page - 1) * pageSize
	if startIdx > len(filtered) {
		startIdx = len(filtered)
	}
	endIdx := startIdx + pageSize
	if endIdx > len(filtered) {
		endIdx = len(filtered)
	}
	return &PointsDetailsData{
		Page:     page,
		PageSize: pageSize,
		Total:    int64(len(filtered)),
		Items:    filtered[startIdx:endIdx],
	}, nil
}

func formatShanghaiUnix(sec int64) string {
	if sec <= 0 {
		return ""
	}
	return time.Unix(sec, 0).In(shanghaiLoc).Format("2006-01-02 15:04:05")
}

func (pm *pointsManager) mockExportCSV(query PointsDetailsQuery) ([]byte, *PointsUpstreamError) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	items, upErr := pm.mockFilterDetailsLocked(query)
	if upErr != nil {
		return nil, upErr
	}

	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM
	w := csv.NewWriter(&buf)
	tab := normalizePointsTab(query.Tab)

	switch tab {
	case pointsTabSpent:
		_ = w.Write([]string{"消耗时间", "任务类型", "项目名称", "任务详情", "任务 ID", "消耗积分", "模型", "操作", "流水 ID", "原流水 ID", "批次 ID", "原到期时间"})
		for _, item := range items {
			_ = w.Write([]string{
				sanitizeCSVCell(formatShanghaiUnix(item.Time)),
				sanitizeCSVCell(item.TaskType),
				sanitizeCSVCell(item.Project),
				sanitizeCSVCell(item.Detail),
				sanitizeCSVCell(item.TaskID),
				sanitizeCSVCell(item.Points),
				sanitizeCSVCell(item.Model),
				sanitizeCSVCell(item.Action),
				sanitizeCSVCell(item.RecordID),
				sanitizeCSVCell(item.OriginalID),
				sanitizeCSVCell(item.BatchID),
				sanitizeCSVCell(formatShanghaiUnix(item.ExpiresAt)),
			})
		}
	case pointsTabExpired:
		_ = w.Write([]string{"过期时间", "积分来源", "获取详情", "原始获取时间", "原始到账积分", "本次过期积分", "批次编号"})
		for _, item := range items {
			_ = w.Write([]string{
				sanitizeCSVCell(formatShanghaiUnix(item.Time)),
				sanitizeCSVCell(item.Source),
				sanitizeCSVCell(item.Detail),
				sanitizeCSVCell(formatShanghaiUnix(item.EffectiveAt)),
				sanitizeCSVCell(item.OriginalPoints),
				sanitizeCSVCell(item.Points),
				sanitizeCSVCell(item.BatchID),
			})
		}
	default: // earned
		_ = w.Write([]string{"获取时间", "获取来源", "获取详情", "积分生效时间", "积分到期时间", "积分值"})
		for _, item := range items {
			expSec := item.ExpiresAt
			if item.Source == "login" && expSec > 0 {
				expSec = expSec - 1
			}
			_ = w.Write([]string{
				sanitizeCSVCell(formatShanghaiUnix(item.Time)),
				sanitizeCSVCell(item.Source),
				sanitizeCSVCell(item.Detail),
				sanitizeCSVCell(formatShanghaiUnix(item.EffectiveAt)),
				sanitizeCSVCell(formatShanghaiUnix(expSec)),
				sanitizeCSVCell(item.Points),
			})
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusInternalServerError,
			Message: "生成导出文件失败",
		}
	}
	return buf.Bytes(), nil
}

// resolvePointsCashierPath maps desktop cashier scenes to the real utoken web routes:
// - mall / topup -> /rewards?tab=shop (积分超市)
// - membership   -> /rewards?tab=plans (会员方案)
// - details      -> /rewards?tab=points (积分明细 CanvasDetails)
// - orders       -> /rewards?tab=orders (购买记录；单一配置点，待订阅管理-购买记录路由合入 utoken 后改此处 1 行)
func resolvePointsCashierPath(scene string) (path string, label string) {
	switch strings.ToLower(strings.TrimSpace(scene)) {
	case "membership":
		return "/rewards?tab=plans", "会员方案"
	case "details":
		return "/rewards?tab=points", "积分明细"
	case "orders":
		return "/rewards?tab=orders", "购买记录"
	case "topup":
		return "/rewards?tab=shop", "积分充值"
	default:
		return "/rewards?tab=shop", "积分超市"
	}
}

// buildPointsCashierURL joins baseURL and scenePath safely via net/url so query
// parameters never produce malformed double question marks (?tab=...?).
func buildPointsCashierURL(baseURL string, scenePath string) (string, error) {
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", err
	}
	rel, err := url.Parse(strings.TrimSpace(scenePath))
	if err != nil {
		return "", err
	}
	resolved := base.ResolveReference(rel)
	return resolved.String(), nil
}

func (pm *pointsManager) mockLaunchCashier(scene string) *CashierLaunchData {
	path, label := resolvePointsCashierPath(scene)
	return &CashierLaunchData{
		Scene:       scene,
		Opened:      false,
		CheckoutURL: pm.bridge.apiURL(path),
		TradeNo:     fmt.Sprintf("MOCK_%d", time.Now().Unix()),
		MockMode:    true,
		Message:     fmt.Sprintf("当前为本地积分 Mock 模式，已模拟拉起「%s」收银台", label),
	}
}

func addDecimalString(base string, delta int64) string {
	v, _ := strconv.ParseInt(strings.TrimSpace(base), 10, 64)
	if v+delta < 0 {
		return "0"
	}
	return strconv.FormatInt(v+delta, 10)
}

func (pm *pointsManager) mockTopUp(bucketType string, points int64) *PointsPanelData {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	st := pm.ensureMockStateLocked()
	key := strings.ToLower(strings.TrimSpace(bucketType))
	if !validPointsBuckets[key] {
		key = pointsBucketRecharge
	}
	now := time.Now()
	switch key {
	case pointsBucketFree:
		st.panel.Balance.Free = addDecimalString(st.panel.Balance.Free, points)
	case pointsBucketMember:
		st.panel.Balance.Member = addDecimalString(st.panel.Balance.Member, points)
	default:
		st.panel.Balance.Recharge = addDecimalString(st.panel.Balance.Recharge, points)
	}
	st.panel.Balance.Total = addDecimalString(st.panel.Balance.Total, points)
	st.panel.ServerTime = now.Unix()

	source := "recharge"
	expAt := now.AddDate(2, 0, 0).Unix()
	if key == pointsBucketMember {
		source = "member"
		expAt = now.AddDate(0, 1, 0).Unix()
	} else if key == pointsBucketFree {
		source = "register"
		expAt = now.AddDate(0, 0, 31).Unix()
	}
	st.earned = append([]PointsDetailItem{{
		ID:          fmt.Sprintf("%d", now.UnixNano()),
		Time:        now.Unix(),
		BatchID:     fmt.Sprintf("9%d", now.Unix()%10000),
		EffectiveAt: now.Unix(),
		ExpiresAt:   expAt,
		Points:      strconv.FormatInt(points, 10),
		Source:      source,
		Detail:      "Mock 模拟到账",
	}}, st.earned...)

	cp := clonePointsPanel(st.panel)
	cp.MockMode = true
	pm.cachedPanel = clonePointsPanel(cp)
	pm.cachedAt = time.Now()
	return cp
}

func (pm *pointsManager) launchCashier(ctx context.Context, req CashierLaunchRequest) (*CashierLaunchData, *PointsUpstreamError) {
	scene := strings.ToLower(strings.TrimSpace(req.Scene))
	switch scene {
	case "mall", "membership", "topup", "orders", "details":
	default:
		scene = "mall"
	}
	if isPointsMockEnabled() {
		return pm.mockLaunchCashier(scene), nil
	}

	path, _ := resolvePointsCashierPath(scene)
	targetURL, urlErr := buildPointsCashierURL(pm.bridge.contract.EffectiveBaseURL(), path)
	if urlErr != nil {
		targetURL = pm.bridge.apiURL(path)
	}

	validated, err := validateCashierURL(pm.bridge.contract.EffectiveBaseURL(), targetURL)
	if err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: err.Error(),
		}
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
		Message:     openMsg,
	}, nil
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

func sanitizeCSVCell(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
