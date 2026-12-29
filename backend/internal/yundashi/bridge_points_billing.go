package yundashi

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const pointsRatesFreshTTL = 30 * time.Second

var yhTaskIDPattern = regexp.MustCompile(`^yh_[1-9][0-9]*$`)

// PointsRateItem represents a single model+spec multiplier entry.
type PointsRateItem struct {
	Model      string `json:"model"`
	Spec       string `json:"spec"`
	Multiplier string `json:"multiplier"`
}

// PointsRatesData represents GET /api/canvas/points/rates data payload.
type PointsRatesData struct {
	Revision int64            `json:"revision"`
	Items    []PointsRateItem `json:"items"`
}

// PointsUsage represents the 6-column integer usage payload for quote/estimate.
type PointsUsage struct {
	Input             int64 `json:"input"`
	Output            int64 `json:"output"`
	CacheRead         int64 `json:"cache_read"`
	CacheWrite        int64 `json:"cache_write"`
	VideoWithInput    int64 `json:"video_with_input"`
	VideoWithoutInput int64 `json:"video_without_input"`
}

// PointsQuoteRequest represents POST /api/canvas/points/quote request body.
type PointsQuoteRequest struct {
	Model string      `json:"model"`
	Spec  string      `json:"spec"`
	Usage PointsUsage `json:"usage"`
}

// PointsEstimateData represents POST /api/canvas/points/quote data payload.
type PointsEstimateData struct {
	Revision        int64       `json:"revision"`
	Model           string      `json:"model"`
	Spec            string      `json:"spec"`
	Usage           PointsUsage `json:"usage"`
	Multiplier      string      `json:"multiplier"`
	Amount          string      `json:"amount"`
	Points          string      `json:"points"`
	EstimatedPoints string      `json:"estimated_points,omitempty"`
	AvailablePoints string      `json:"available_points,omitempty"`
	Sufficient      bool        `json:"sufficient"`
}

// PointsChargeData represents GET /api/canvas/points/charges/{id} data payload.
type PointsChargeData struct {
	TaskID         string             `json:"task_id"`
	Status         string             `json:"status"` // frozen | settled | refunded | partial | review
	ChargedPoints  string             `json:"charged_points"`
	ReturnedPoints string             `json:"returned_points"`
	Estimate       PointsEstimateData `json:"estimate"`
}

func registerPointsBillingRoutes(api gin.IRouter, pm *pointsManager) {
	if api == nil || pm == nil {
		return
	}

	api.GET("/yundashi/points/rates", func(c *gin.Context) {
		forceRefresh := strings.TrimSpace(c.Query("refresh")) == "1" || strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true")
		data, upErr := pm.getRates(c.Request.Context(), forceRefresh)
		if data == nil {
			writePointsError(c, upErr)
			return
		}
		writePointsSuccess(c, data)
	})

	api.POST("/yundashi/points/quote", func(c *gin.Context) {
		var req PointsQuoteRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: "参数或筛选条件不合法",
			})
			return
		}
		req.Model = strings.TrimSpace(req.Model)
		req.Spec = strings.TrimSpace(req.Spec)
		if req.Model == "" {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: "缺少模型名称",
			})
			return
		}
		if errMsg := validatePointsUsage(req.Usage); errMsg != "" {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: errMsg,
			})
			return
		}
		data, upErr := pm.quotePoints(c.Request.Context(), req)
		if data == nil {
			writePointsError(c, upErr)
			return
		}
		writePointsSuccess(c, data)
	})

	api.GET("/yundashi/points/charges/:id", func(c *gin.Context) {
		taskID := strings.TrimSpace(c.Param("id"))
		if !yhTaskIDPattern.MatchString(taskID) {
			writePointsError(c, &PointsUpstreamError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: "任务号格式不合法",
			})
			return
		}
		data, upErr := pm.getCharge(c.Request.Context(), taskID)
		if data == nil {
			writePointsError(c, upErr)
			return
		}
		writePointsSuccess(c, data)
	})
}

func validatePointsUsage(u PointsUsage) string {
	if u.Input < 0 || u.Output < 0 || u.CacheRead < 0 || u.CacheWrite < 0 || u.VideoWithInput < 0 || u.VideoWithoutInput < 0 {
		return "用量列不能为负数"
	}
	if u.VideoWithInput > 0 && u.VideoWithoutInput > 0 {
		return "视频有输入与无输入用量不能同时大于 0"
	}
	if u.Input+u.Output+u.CacheRead+u.CacheWrite+u.VideoWithInput+u.VideoWithoutInput <= 0 {
		return "至少需要一项大于 0 的用量"
	}
	return ""
}

func (pm *pointsManager) getRates(ctx context.Context, forceRefresh bool) (*PointsRatesData, *PointsUpstreamError) {
	if isPointsMockEnabled() {
		return pm.mockGetRates(), nil
	}

	if !forceRefresh {
		pm.mu.RLock()
		cached := pm.cachedRates
		fetchedAt := pm.cachedRatesAt
		pm.mu.RUnlock()
		if cached != nil && !fetchedAt.IsZero() && time.Since(fetchedAt) < pointsRatesFreshTTL {
			return clonePointsRates(cached), nil
		}
	}

	resp, err := pm.doCanvasPointsUpstream(ctx, http.MethodGet, "/api/canvas/points/rates", nil)
	if err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusServiceUnavailable,
			Code:    "UNAVAILABLE",
			Message: "暂时无法获取模型倍率，请稍后重试",
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, parseUpstreamPointsError(resp, "获取模型倍率失败")
	}
	var env struct {
		Success bool             `json:"success"`
		Message string           `json:"message"`
		Code    string           `json:"code"`
		Data    *PointsRatesData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&env); err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Message: "解析模型倍率响应失败",
		}
	}
	if !env.Success || env.Data == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "获取模型倍率失败"
		}
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Code:    strings.TrimSpace(env.Code),
			Message: msg,
		}
	}
	if env.Data.Items == nil {
		env.Data.Items = []PointsRateItem{}
	}

	pm.mu.Lock()
	pm.cachedRates = clonePointsRates(env.Data)
	pm.cachedRatesAt = time.Now()
	pm.mu.Unlock()
	return clonePointsRates(env.Data), nil
}

func clonePointsRates(src *PointsRatesData) *PointsRatesData {
	if src == nil {
		return nil
	}
	cp := &PointsRatesData{
		Revision: src.Revision,
		Items:    make([]PointsRateItem, len(src.Items)),
	}
	copy(cp.Items, src.Items)
	return cp
}

func (pm *pointsManager) quotePoints(ctx context.Context, req PointsQuoteRequest) (*PointsEstimateData, *PointsUpstreamError) {
	if isPointsMockEnabled() {
		return pm.mockQuotePoints(req)
	}
	resp, err := pm.doCanvasPointsUpstream(ctx, http.MethodPost, "/api/canvas/points/quote", req)
	if err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusServiceUnavailable,
			Code:    "UNAVAILABLE",
			Message: "暂时无法连接积分试算服务",
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, parseUpstreamPointsError(resp, "预计积分试算失败")
	}
	var env struct {
		Success bool                `json:"success"`
		Message string              `json:"message"`
		Code    string              `json:"code"`
		Data    *PointsEstimateData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Message: "解析预计积分响应失败",
		}
	}
	if !env.Success || env.Data == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "预计积分试算失败"
		}
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Code:    strings.TrimSpace(env.Code),
			Message: msg,
		}
	}
	return env.Data, nil
}

func (pm *pointsManager) getCharge(ctx context.Context, taskID string) (*PointsChargeData, *PointsUpstreamError) {
	if isPointsMockEnabled() {
		return pm.mockGetCharge(taskID)
	}
	resp, err := pm.doCanvasPointsUpstream(ctx, http.MethodGet, "/api/canvas/points/charges/"+taskID, nil)
	if err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusServiceUnavailable,
			Code:    "UNAVAILABLE",
			Message: "暂时无法查询任务扣费状态",
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, parseUpstreamPointsError(resp, "查询任务扣费状态失败")
	}
	var env struct {
		Success bool              `json:"success"`
		Message string            `json:"message"`
		Code    string            `json:"code"`
		Data    *PointsChargeData `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil {
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Message: "解析任务扣费状态失败",
		}
	}
	if !env.Success || env.Data == nil {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "查询任务扣费状态失败"
		}
		return nil, &PointsUpstreamError{
			Status:  http.StatusBadGateway,
			Code:    strings.TrimSpace(env.Code),
			Message: msg,
		}
	}
	return env.Data, nil
}

func (pm *pointsManager) mockGetRates() *PointsRatesData {
	return &PointsRatesData{
		Revision: 1,
		Items: []PointsRateItem{
			{Model: "doubao-seedance-2.5", Spec: "1080p", Multiplier: "1.5"},
			{Model: "doubao-seedance-2.5", Spec: "720p", Multiplier: "1.2"},
			{Model: "doubao-seedance-2.5", Spec: "", Multiplier: "1"},
			{Model: "doubao-seedance-2.0", Spec: "720p", Multiplier: "1"},
			{Model: "doubao-seedream-4.0", Spec: "2K", Multiplier: "1.2"},
			{Model: "doubao-seedream-4.0", Spec: "", Multiplier: "1"},
			{Model: "wan3.0-video", Spec: "720p", Multiplier: "1"},
		},
	}
}

func (pm *pointsManager) mockQuotePoints(req PointsQuoteRequest) (*PointsEstimateData, *PointsUpstreamError) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	st := pm.ensureMockStateLocked()

	if currentPointsMockScenario() == "zero" {
		return nil, &PointsUpstreamError{
			Status:  http.StatusUnprocessableEntity,
			Code:    "INSUFFICIENT_POINTS",
			Message: "可用积分不足",
		}
	}

	units := req.Usage.Output
	if units <= 0 {
		units = req.Usage.VideoWithInput
	}
	if units <= 0 {
		units = req.Usage.VideoWithoutInput
	}
	if units <= 0 {
		units = 1
	}

	perUnit := int64(8)
	if strings.Contains(strings.ToLower(req.Model), "seedance") || strings.Contains(strings.ToLower(req.Model), "video") {
		perUnit = 16
	}
	pts := units * perUnit
	if pts < 1 {
		pts = 1
	}

	avail, _ := strconv.ParseInt(st.panel.Balance.Total, 10, 64)
	return &PointsEstimateData{
		Revision:   1,
		Model:      req.Model,
		Spec:       req.Spec,
		Usage:      req.Usage,
		Multiplier: "1",
		Amount:     strconv.FormatFloat(float64(pts)*0.03, 'f', 8, 64),
		Points:     strconv.FormatInt(pts, 10),
		Sufficient: avail >= pts,
	}, nil
}

func (pm *pointsManager) mockGetCharge(taskID string) (*PointsChargeData, *PointsUpstreamError) {
	return &PointsChargeData{
		TaskID:         taskID,
		Status:         "settled",
		ChargedPoints:  "80",
		ReturnedPoints: "0",
		Estimate: PointsEstimateData{
			Revision:   1,
			Model:      "doubao-seedance-2.5",
			Spec:       "720p",
			Usage:      PointsUsage{Output: 5},
			Multiplier: "1.2",
			Amount:     "2.40000000",
			Points:     "80",
			Sufficient: true,
		},
	}, nil
}

// filterPointsDetailsDataByRange enforces strict [from, until) filtering on item.Time
// so upstream DB timezone drift (e.g. naive DATETIME vs UTC bound) never leaks out-of-range rows.
func filterPointsDetailsDataByRange(data *PointsDetailsData, q PointsDetailsQuery) *PointsDetailsData {
	if data == nil || (q.From <= 0 && q.Until <= 0) {
		return data
	}
	rawCount := len(data.Items)
	filtered := make([]PointsDetailItem, 0, rawCount)
	for _, item := range data.Items {
		if q.From > 0 && item.Time < q.From {
			continue
		}
		if q.Until > 0 && item.Time >= q.Until {
			continue
		}
		filtered = append(filtered, item)
	}
	dropped := int64(rawCount - len(filtered))
	if dropped == 0 {
		return data
	}
	nextTotal := data.Total - dropped
	if q.Page <= 1 && (q.PageSize <= 0 || rawCount < q.PageSize) {
		nextTotal = int64(len(filtered))
	}
	if nextTotal < int64(len(filtered)) {
		nextTotal = int64(len(filtered))
	}
	return &PointsDetailsData{
		Page:     data.Page,
		PageSize: data.PageSize,
		Total:    nextTotal,
		Items:    filtered,
	}
}

// filterPointsCSVByRange filters upstream CSV data rows by the first column timestamp
// (Asia/Shanghai "YYYY-MM-DD HH:MM:SS" or Unix seconds) when from/until is active.
func filterPointsCSVByRange(raw []byte, q PointsDetailsQuery) []byte {
	if len(raw) == 0 || (q.From <= 0 && q.Until <= 0) {
		return raw
	}
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	hasBOM := len(trimmed) != len(raw)
	reader := csv.NewReader(bytes.NewReader(trimmed))
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil || len(records) <= 1 {
		return raw
	}
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	var out bytes.Buffer
	if hasBOM {
		out.Write([]byte{0xEF, 0xBB, 0xBF})
	}
	w := csv.NewWriter(&out)
	_ = w.Write(records[0])
	for _, row := range records[1:] {
		if len(row) == 0 {
			continue
		}
		ts, ok := parsePointsCSVTimestamp(row[0], shanghai)
		if ok {
			if q.From > 0 && ts < q.From {
				continue
			}
			if q.Until > 0 && ts >= q.Until {
				continue
			}
		}
		_ = w.Write(row)
	}
	w.Flush()
	if w.Error() != nil {
		return raw
	}
	return out.Bytes()
}

func parsePointsCSVTimestamp(raw string, loc *time.Location) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "—" || s == "-" {
		return 0, false
	}
	if sec, err := strconv.ParseInt(s, 10, 64); err == nil && sec > 0 {
		return sec, true
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006/01/02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if layout == time.RFC3339 {
			if t, err := time.Parse(layout, s); err == nil {
				return t.Unix(), true
			}
		} else if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t.Unix(), true
		}
	}
	return 0, false
}
