package yundashi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type mediaResult struct {
	StatusCode int
	Body       []byte
}

// mediaResultEntry 缓存 task_ref 的响应；queryable 表示查询接口可以直接复用
// （同步生图的终态、视频任务的终态），提交去重不看这个标记。
type mediaResultEntry struct {
	result    mediaResult
	createdAt time.Time
	queryable bool
}

func normalizeMediaTaskStatus(raw, mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "succeeded", "success":
		return "completed"
	case "failed", "canceled", "cancelled", "expired", "error":
		return "failed"
	case "in_progress", "running", "processing":
		return "in_progress"
	case "queued", "submitted", "pending", "unknown":
		return "queued"
	case "":
		if mediaType == "video" {
			return "queued"
		}
		return "completed"
	default:
		return "queued"
	}
}

func normalizeDecimalString(v any) (string, bool) {
	switch val := v.(type) {
	case string:
		return val, true
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return strconv.FormatInt(i, 10), true
		}
		if f, err := val.Float64(); err == nil {
			return strconv.FormatFloat(f, 'f', -1, 64), true
		}
		return val.String(), true
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(val), 'f', -1, 32), true
	case int:
		return strconv.Itoa(val), true
	case int64:
		return strconv.FormatInt(val, 10), true
	case int32:
		return strconv.FormatInt(int64(val), 10), true
	case uint:
		return strconv.FormatUint(uint64(val), 10), true
	case uint64:
		return strconv.FormatUint(val, 10), true
	default:
		return "", false
	}
}

// ---------------------------------------------------------------------------
// task_ref 结果缓存与轮询异常计数
// ---------------------------------------------------------------------------

func (b *Bridge) storeMediaResult(taskRef string, result mediaResult, queryable bool) {
	taskRef = strings.TrimSpace(taskRef)
	if taskRef == "" || result.StatusCode == 0 || len(result.Body) == 0 {
		return
	}
	now := time.Now()
	b.mediaStateMu.Lock()
	defer b.mediaStateMu.Unlock()
	if b.mediaResults == nil {
		b.mediaResults = make(map[string]mediaResultEntry)
	}
	b.mediaResults[taskRef] = mediaResultEntry{result: result, createdAt: now, queryable: queryable}
	if len(b.mediaResults) > maxMediaResults {
		for key, entry := range b.mediaResults {
			if now.Sub(entry.createdAt) > mediaResultTTL {
				delete(b.mediaResults, key)
			}
		}
		if len(b.mediaResults) > maxMediaResults {
			oldestKey := ""
			var oldest time.Time
			for key, entry := range b.mediaResults {
				if oldestKey == "" || entry.createdAt.Before(oldest) {
					oldestKey, oldest = key, entry.createdAt
				}
			}
			if oldestKey != "" {
				delete(b.mediaResults, oldestKey)
			}
		}
	}
}

func (b *Bridge) lookupMediaResult(taskRef string, queryOnly bool) (mediaResult, bool) {
	taskRef = strings.TrimSpace(taskRef)
	if taskRef == "" {
		return mediaResult{}, false
	}
	b.mediaStateMu.Lock()
	defer b.mediaStateMu.Unlock()
	entry, ok := b.mediaResults[taskRef]
	if !ok {
		return mediaResult{}, false
	}
	if time.Since(entry.createdAt) > mediaResultTTL {
		delete(b.mediaResults, taskRef)
		return mediaResult{}, false
	}
	if queryOnly && !entry.queryable {
		return mediaResult{}, false
	}
	return entry.result, true
}

func (b *Bridge) bumpMediaQueryFaults(taskRef string) int {
	b.mediaStateMu.Lock()
	defer b.mediaStateMu.Unlock()
	if b.mediaFaults == nil {
		b.mediaFaults = make(map[string]int)
	}
	b.mediaFaults[taskRef]++
	return b.mediaFaults[taskRef]
}

func (b *Bridge) clearMediaQueryFaults(taskRef string) {
	b.mediaStateMu.Lock()
	defer b.mediaStateMu.Unlock()
	delete(b.mediaFaults, taskRef)
}

func jsonMediaResult(status int, code, category, message string) mediaResult {
	if status == http.StatusOK {
		return mediaResult{StatusCode: status, Body: []byte("{}")}
	}
	if code == "" {
		code = "upstream_error"
	}
	payload := map[string]any{"code": code, "category": category, "message": message, "user_message": message}
	return mediaResult{StatusCode: status, Body: mediaErrorBody(payload)}
}

// mediaOKResult 组装 200 响应体；调用方不再需要手工拼 mediaResult。
func mediaOKResult(payload map[string]any) mediaResult {
	body, err := json.Marshal(payload)
	if err != nil {
		return mediaResult{StatusCode: http.StatusBadGateway, Body: mediaErrorBody(map[string]any{
			"code":     "encode_failed",
			"category": "upstream",
			"message":  "响应编码失败",
		})}
	}
	return mediaResult{StatusCode: http.StatusOK, Body: body}
}

func mediaErrorBody(errFields map[string]any) []byte {
	raw, _ := json.Marshal(map[string]any{"error": errFields})
	return raw
}

func writeRawJSON(w http.ResponseWriter, status int, body []byte) {
	if status == 0 {
		status = http.StatusBadGateway
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func mediaErrorCategory(status int) string {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "auth"
	case http.StatusPaymentRequired, http.StatusTooManyRequests:
		return "quota"
	}
	if status >= 500 {
		return "upstream"
	}
	return "upstream"
}

func mediaStatusMessage(status int) (string, string) {
	switch status {
	case http.StatusUnauthorized:
		return "upstream_unauthorized", "托管服务登录状态已失效，请重新登录后重试"
	case http.StatusPaymentRequired:
		return "insufficient_quota", "账户余额不足，请充值后重试"
	case http.StatusForbidden:
		return "upstream_forbidden", "当前账户无权访问该模型，请检查模型权限后重试"
	case http.StatusTooManyRequests:
		return "rate_limited", "上游限流，请稍后重试"
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, http.StatusInternalServerError:
		return "upstream_unavailable", "上游服务暂时不可用，请稍后重试"
	}
	return "upstream_error", "上游服务返回了错误，请稍后重试"
}

func parseUpstreamErrorEnvelope(body []byte) (string, string, bool) {
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) != nil {
		return "", "", false
	}
	if errObj, ok := parsed["error"].(map[string]any); ok && errObj != nil {
		code, _ := errObj["code"].(string)
		message, _ := errObj["message"].(string)
		if strings.TrimSpace(message) != "" {
			return strings.TrimSpace(code), strings.TrimSpace(message), true
		}
	}
	if errText, ok := parsed["error"].(string); ok && strings.TrimSpace(errText) != "" {
		return "", strings.TrimSpace(errText), true
	}
	code, _ := parsed["code"].(string)
	message, _ := parsed["message"].(string)
	if strings.TrimSpace(message) != "" {
		return strings.TrimSpace(code), strings.TrimSpace(message), true
	}
	return "", "", false
}
