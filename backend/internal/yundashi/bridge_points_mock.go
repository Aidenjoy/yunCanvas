package yundashi

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	envPointsMock         = "YUNDASHI_POINTS_MOCK"
	envPointsMockScenario = "YUNDASHI_POINTS_MOCK_SCENARIO"
)

type pointsMockState struct {
	scenario  string
	summary   *PointsSummaryData
	order     []string
	updatedAt string
	ledger    []PointsLedgerItem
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

	now := time.Now().UTC()
	membershipExpire := now.AddDate(0, 1, 0).Format(time.RFC3339)
	rechargeExpire := now.AddDate(2, 0, 0).Format(time.RFC3339) // 通用充值积分 2 年有效期
	freeExpire := now.AddDate(0, 0, 14).Format(time.RFC3339)

	var memBal, recBal, freeBal int64
	var memExpiring, recExpiring, freeExpiring int64
	tierCode, tierName, active := "pro", "专业会员", true
	maxConc := 6
	storageQuota := int64(51200)
	storageUsed := int64(12480)

	switch scenario {
	case "low":
		memBal, recBal, freeBal = 12, 8, 5
		freeExpiring = 5
	case "zero":
		memBal, recBal, freeBal = 0, 0, 0
		tierCode, tierName, active = "free", "免费版", false
		maxConc = 2
		storageQuota = 5120
		storageUsed = 1200
	case "vip":
		memBal, recBal, freeBal = 4800, 3200, 300
		memExpiring, freeExpiring = 600, 100
		tierCode, tierName, active = "studio", "旗舰会员", true
		maxConc = 12
		storageQuota = 204800
		storageUsed = 46800
	default: // normal / stale_error
		memBal, recBal, freeBal = 1200, 680, 150
		memExpiring, freeExpiring = 200, 50
	}

	summary := &PointsSummaryData{
		Stale:     false,
		MockMode:  true,
		FetchedAt: now.Format(time.RFC3339),
		Total:     memBal + recBal + freeBal,
		Buckets: []PointsBucket{
			{
				Type:         pointsBucketMembership,
				Label:        pointsBucketLabels[pointsBucketMembership],
				Balance:      memBal,
				ExpiringSoon: memExpiring,
				NextExpireAt: membershipExpire,
			},
			{
				Type:         pointsBucketRecharge,
				Label:        pointsBucketLabels[pointsBucketRecharge],
				Balance:      recBal,
				ExpiringSoon: recExpiring,
				NextExpireAt: rechargeExpire,
			},
			{
				Type:         pointsBucketFree,
				Label:        pointsBucketLabels[pointsBucketFree],
				Balance:      freeBal,
				ExpiringSoon: freeExpiring,
				NextExpireAt: freeExpire,
			},
		},
		Membership: MembershipEntitlement{
			TierCode:       tierCode,
			TierName:       tierName,
			Active:         active,
			ExpiresAt:      membershipExpire,
			MaxConcurrency: maxConc,
			StorageQuotaMB: storageQuota,
			StorageUsedMB:  storageUsed,
		},
		Links: PointsLinks{
			SupportURL: "https://canvas.yundashi.com/support",
		},
	}

	pm.mockState = &pointsMockState{
		scenario:  scenario,
		summary:   summary,
		order:     append([]string(nil), defaultPointsDeductionOrder...),
		updatedAt: now.Add(-24 * time.Hour).Format(time.RFC3339),
		ledger:    buildMockLedgerSamples(now),
	}
	return pm.mockState
}

func buildMockLedgerSamples(now time.Time) []PointsLedgerItem {
	items := []PointsLedgerItem{
		// earned (已获取) - 含 effectiveAt & expireAt
		{
			ID:          "ld_earn_01",
			CreatedAt:   now.Add(-2 * time.Hour).Format(time.RFC3339),
			Tab:         pointsLedgerTabEarned,
			Points:      1200,
			BucketType:  pointsBucketMembership,
			BucketLabel: pointsBucketLabels[pointsBucketMembership],
			SourceType:  "专业会员月度发放",
			EffectiveAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
			ExpireAt:    now.AddDate(0, 1, 0).Format(time.RFC3339),
			OrderNo:     "YD202612210001",
			Remark:      "专业会员月卡自动发放",
		},
		{
			ID:          "ld_earn_02",
			CreatedAt:   now.Add(-48 * time.Hour).Format(time.RFC3339),
			Tab:         pointsLedgerTabEarned,
			Points:      680,
			BucketType:  pointsBucketRecharge,
			BucketLabel: pointsBucketLabels[pointsBucketRecharge],
			SourceType:  "积分超市充值",
			EffectiveAt: now.Add(-48 * time.Hour).Format(time.RFC3339),
			ExpireAt:    now.AddDate(2, 0, -2).Format(time.RFC3339),
			OrderNo:     "YD202612190088",
			Remark:      "通用充值积分（2 年有效）",
		},
		{
			ID:          "ld_earn_03",
			CreatedAt:   now.Add(-96 * time.Hour).Format(time.RFC3339),
			Tab:         pointsLedgerTabEarned,
			Points:      150,
			BucketType:  pointsBucketFree,
			BucketLabel: pointsBucketLabels[pointsBucketFree],
			SourceType:  "新版本体验赠送",
			EffectiveAt: now.Add(-96 * time.Hour).Format(time.RFC3339),
			ExpireAt:    now.AddDate(0, 0, 14).Format(time.RFC3339),
			Remark:      "画布 v1.1 活动赠送",
		},
		// consumed (已消耗) - 含 projectName
		{
			ID:          "ld_use_01",
			CreatedAt:   now.Add(-35 * time.Minute).Format(time.RFC3339),
			Tab:         pointsLedgerTabConsumed,
			Points:      35,
			BucketType:  pointsBucketMembership,
			BucketLabel: pointsBucketLabels[pointsBucketMembership],
			ProjectName: "赛博朋克短片分镜",
			TaskType:    "video",
			Model:       "doubao-seedance-2.5",
			SpecSummary: "1080p · 5s · 16:9",
			TaskID:      "task_vid_9012",
		},
		{
			ID:          "ld_use_02",
			CreatedAt:   now.Add(-3 * time.Hour).Format(time.RFC3339),
			Tab:         pointsLedgerTabConsumed,
			Points:      12,
			BucketType:  pointsBucketFree,
			BucketLabel: pointsBucketLabels[pointsBucketFree],
			ProjectName: "品牌主视觉海报",
			TaskType:    "image",
			Model:       "doubao-seedream-4.0",
			SpecSummary: "2048x2048 · 4 张",
			TaskID:      "task_img_8821",
		},
		{
			ID:          "ld_use_03",
			CreatedAt:   now.Add(-26 * time.Hour).Format(time.RFC3339),
			Tab:         pointsLedgerTabConsumed,
			Points:      20,
			BucketType:  pointsBucketRecharge,
			BucketLabel: pointsBucketLabels[pointsBucketRecharge],
			ProjectName: "产品发布会宣传片",
			TaskType:    "director",
			Model:       "deepseek-v4.1-flash",
			SpecSummary: "云导演 10 步流水线",
			TaskID:      "task_dir_7710",
		},
		// refunded (已返还) - 含 projectName
		{
			ID:          "ld_ref_01",
			CreatedAt:   now.Add(-4 * time.Hour).Format(time.RFC3339),
			Tab:         pointsLedgerTabRefunded,
			Points:      35,
			BucketType:  pointsBucketMembership,
			BucketLabel: pointsBucketLabels[pointsBucketMembership],
			SourceType:  "生成任务失败自动返还",
			ProjectName: "赛博朋克短片分镜",
			TaskType:    "video",
			Model:       "doubao-seedance-2.5",
			TaskID:      "task_vid_8999",
		},
		{
			ID:          "ld_ref_02",
			CreatedAt:   now.Add(-30 * time.Hour).Format(time.RFC3339),
			Tab:         pointsLedgerTabRefunded,
			Points:      6,
			BucketType:  pointsBucketFree,
			BucketLabel: pointsBucketLabels[pointsBucketFree],
			SourceType:  "审核拦截未出图返还",
			ProjectName: "品牌主视觉海报",
			TaskType:    "image",
			Model:       "doubao-seedream-4.0",
			TaskID:      "task_img_8704",
		},
	}

	// 补充更多分页测试数据
	for i := 1; i <= 18; i++ {
		ts := now.Add(-time.Duration(i*5) * time.Hour)
		items = append(items, PointsLedgerItem{
			ID:          fmt.Sprintf("ld_use_extra_%02d", i),
			CreatedAt:   ts.Format(time.RFC3339),
			Tab:         pointsLedgerTabConsumed,
			Points:      int64(4 + (i%5)*3),
			BucketType:  pointsBucketMembership,
			BucketLabel: pointsBucketLabels[pointsBucketMembership],
			ProjectName: fmt.Sprintf("创意画布项目 #%d", (i%4)+1),
			TaskType:    map[int]string{0: "image", 1: "video", 2: "text"}[i%3],
			Model:       map[int]string{0: "doubao-seedream-4.0", 1: "doubao-seedance-2.0", 2: "deepseek-v4.1-flash"}[i%3],
			SpecSummary: map[int]string{0: "1024x1024 · 2 张", 1: "720p · 5s", 2: "文案润色"}[i%3],
			TaskID:      fmt.Sprintf("task_mock_%04d", 1000+i),
		})
	}
	return items
}

func (pm *pointsManager) mockGetSummary(forceRefresh bool) (*PointsSummaryData, int, string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	scenario := currentPointsMockScenario()
	if scenario == "stale_error" {
		if pm.cachedSummary != nil {
			cp := clonePointsSummary(pm.cachedSummary)
			cp.Stale = true
			cp.MockMode = true
			return cp, http.StatusOK, ""
		}
		return nil, http.StatusBadGateway, "模拟上游超时：暂无可用积分缓存"
	}

	st := pm.ensureMockStateLocked()
	if forceRefresh {
		st.summary.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	}
	cp := clonePointsSummary(st.summary)
	cp.MockMode = true
	pm.cachedSummary = clonePointsSummary(cp)
	pm.cachedAt = time.Now()
	return cp, http.StatusOK, ""
}

func (pm *pointsManager) mockGetDeductionOrder() *DeductionOrderData {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	st := pm.ensureMockStateLocked()
	return &DeductionOrderData{
		Order:        append([]string(nil), st.order...),
		DefaultOrder: append([]string(nil), defaultPointsDeductionOrder...),
		UpdatedAt:    st.updatedAt,
	}
}

func (pm *pointsManager) mockSaveDeductionOrder(order []string) *DeductionOrderData {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	st := pm.ensureMockStateLocked()
	st.order = append([]string(nil), order...)
	st.updatedAt = time.Now().UTC().Format(time.RFC3339)
	return &DeductionOrderData{
		Order:        append([]string(nil), st.order...),
		DefaultOrder: append([]string(nil), defaultPointsDeductionOrder...),
		UpdatedAt:    st.updatedAt,
	}
}

func (pm *pointsManager) mockResetDeductionOrder() *DeductionOrderData {
	return pm.mockSaveDeductionOrder(defaultPointsDeductionOrder)
}

func (pm *pointsManager) mockGetLedger(query PointsLedgerQuery) *PointsLedgerData {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	st := pm.ensureMockStateLocked()

	tab := normalizeLedgerTab(query.Tab)
	var startT, endT time.Time
	if query.StartDate != "" {
		if t, err := time.Parse("2006-01-02", query.StartDate); err == nil {
			startT = t
		}
	}
	if query.EndDate != "" {
		if t, err := time.Parse("2006-01-02", query.EndDate); err == nil {
			endT = t.Add(24*time.Hour - time.Nanosecond)
		}
	}

	taskTypeFilter := strings.ToLower(strings.TrimSpace(query.TaskType))
	modelFilter := strings.ToLower(strings.TrimSpace(query.Model))

	filtered := make([]PointsLedgerItem, 0, len(st.ledger))
	var sumPoints int64
	for _, item := range st.ledger {
		if item.Tab != tab {
			continue
		}
		if !startT.IsZero() || !endT.IsZero() {
			if ts, err := time.Parse(time.RFC3339, item.CreatedAt); err == nil {
				if !startT.IsZero() && ts.Before(startT) {
					continue
				}
				if !endT.IsZero() && ts.After(endT) {
					continue
				}
			}
		}
		if taskTypeFilter != "" && taskTypeFilter != "all" && strings.ToLower(item.TaskType) != taskTypeFilter {
			continue
		}
		if modelFilter != "" && !strings.Contains(strings.ToLower(item.Model), modelFilter) {
			continue
		}
		filtered = append(filtered, item)
		sumPoints += item.Points
	}

	page := maxInt(1, query.Page)
	pageSize := maxInt(1, query.PageSize)
	startIdx := (page - 1) * pageSize
	if startIdx > len(filtered) {
		startIdx = len(filtered)
	}
	endIdx := startIdx + pageSize
	if endIdx > len(filtered) {
		endIdx = len(filtered)
	}

	return &PointsLedgerData{
		Tab:      tab,
		Items:    filtered[startIdx:endIdx],
		Total:    int64(len(filtered)),
		Page:     page,
		PageSize: pageSize,
		Summary: PointsLedgerSummary{
			TotalPoints: sumPoints,
		},
	}
}

func (pm *pointsManager) mockLaunchCashier(scene string) *CashierLaunchData {
	path := "/h5/points-mall"
	label := "积分超市"
	if scene == "membership" {
		path = "/h5/membership"
		label = "会员方案"
	} else if scene == "topup" {
		path = "/h5/points-mall?scene=topup"
		label = "积分充值"
	}
	return &CashierLaunchData{
		Scene:       scene,
		Opened:      false,
		CheckoutURL: pm.bridge.apiURL(path),
		TradeNo:     fmt.Sprintf("MOCK_%d", time.Now().Unix()),
		MockMode:    true,
		Message:     fmt.Sprintf("当前为本地积分 Mock 模式，已模拟拉起「%s」H5 收银台", label),
	}
}

func (pm *pointsManager) mockTopUp(bucketType string, points int64) *PointsSummaryData {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	st := pm.ensureMockStateLocked()
	key := strings.ToLower(strings.TrimSpace(bucketType))
	if _, ok := pointsBucketLabels[key]; !ok {
		key = pointsBucketRecharge
	}
	now := time.Now().UTC()
	for i := range st.summary.Buckets {
		if st.summary.Buckets[i].Type == key {
			st.summary.Buckets[i].Balance += points
			break
		}
	}
	st.summary.Total += points
	st.summary.FetchedAt = now.Format(time.RFC3339)

	expireAt := now.AddDate(2, 0, 0).Format(time.RFC3339)
	if key == pointsBucketMembership {
		expireAt = now.AddDate(0, 1, 0).Format(time.RFC3339)
	} else if key == pointsBucketFree {
		expireAt = now.AddDate(0, 0, 30).Format(time.RFC3339)
	}
	st.ledger = append([]PointsLedgerItem{{
		ID:          fmt.Sprintf("ld_mock_topup_%d", now.UnixNano()),
		CreatedAt:   now.Format(time.RFC3339),
		Tab:         pointsLedgerTabEarned,
		Points:      points,
		BucketType:  key,
		BucketLabel: pointsBucketLabels[key],
		SourceType:  "Mock 模拟充值到账",
		EffectiveAt: now.Format(time.RFC3339),
		ExpireAt:    expireAt,
		OrderNo:     fmt.Sprintf("MOCK%d", now.Unix()),
		Remark:      "本地联调模拟到账",
	}}, st.ledger...)

	cp := clonePointsSummary(st.summary)
	cp.MockMode = true
	pm.cachedSummary = clonePointsSummary(cp)
	pm.cachedAt = time.Now()
	return cp
}
