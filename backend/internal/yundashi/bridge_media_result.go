package yundashi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// mediaSubmitUnconfirmedFileName 是「提交未确认」记录的落盘文件名。它与
// media-task-bindings.json 同级、同一个 dataDir，重启后必须还能按同一个
// task_ref 回放同一句结论，否则记录退回 404 会让桌面端重新提交并重复扣费。
const mediaSubmitUnconfirmedFileName = "media-submit-unconfirmed.json"

// mediaUnconfirmedRecord 是落盘形态：只存回放所需的最小字段，body 直接保存原始
// JSON，重启后无需重新推导。
type mediaUnconfirmedRecord struct {
	TaskRef    string          `json:"task_ref"`
	StatusCode int             `json:"status_code"`
	Body       json.RawMessage `json:"body"`
	CreatedAt  int64           `json:"created_at"`
}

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
	case "failed", "canceled", "cancelled", "expired", "error", "unknown":
		return "failed"
	case "in_progress", "running", "processing":
		return "in_progress"
	case "queued", "submitted", "pending":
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
	if !queryOnly && isLocalKeyUnavailableResult(entry.result) {
		return mediaResult{}, false
	}
	return entry.result, true
}

func (b *Bridge) clearMediaResults() {
	b.mediaStateMu.Lock()
	b.mediaResults = nil
	b.mediaStateMu.Unlock()
}

func (b *Bridge) clearLocalKeyUnavailableResults() {
	b.mediaStateMu.Lock()
	for key, entry := range b.mediaResults {
		if isLocalKeyUnavailableResult(entry.result) {
			delete(b.mediaResults, key)
		}
	}
	b.mediaStateMu.Unlock()
}

func isLocalKeyUnavailableResult(res mediaResult) bool {
	if res.StatusCode != http.StatusBadRequest || len(res.Body) == 0 {
		return false
	}
	var parsed struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(res.Body, &parsed) != nil {
		return false
	}
	return parsed.Error.Code == "local_key_unavailable"
}

// rememberMediaSubmitUnconfirmed 记录「提交返回 5xx/超时、且没拿到上游任务号」的 task_ref。
// 这里存的是查询接口要回放的 200 终态：提交响应本身仍原样透出 5xx，桌面端按同一
// task_ref 查询时才收敛成「结果未确认」，避免 404 无限轮询与自动重新提交。
func (b *Bridge) rememberMediaSubmitUnconfirmed(taskRef, mediaType string, status int) {
	b.storeMediaSubmitUnconfirmed(taskRef, mediaSubmitUnconfirmedResult(taskRef, mediaType, status))
}

func (b *Bridge) rememberMediaSubmitUnconfirmedWithError(taskRef, mediaType string, status int, providerCode, reason string) {
	b.storeMediaSubmitUnconfirmed(taskRef, mediaSubmitUnconfirmedWithErrorResult(taskRef, mediaType, status, providerCode, reason))
}

// rememberMediaSubmitUnconfirmedDetail 记录一类更具体的「未确认」原因（例如上游 2xx
// 但没给任务号），查询时原样回放给桌面端，避免只剩一句通用文案。
func (b *Bridge) rememberMediaSubmitUnconfirmedDetail(taskRef, mediaType, detail string) {
	b.storeMediaSubmitUnconfirmed(taskRef, mediaSubmitUnconfirmedDetailResult(taskRef, mediaType, detail))
}

func (b *Bridge) storeMediaSubmitUnconfirmed(taskRef string, result mediaResult) {
	taskRef = strings.TrimSpace(taskRef)
	if taskRef == "" {
		return
	}
	entry := mediaResultEntry{
		result:    result,
		createdAt: time.Now(),
		queryable: true,
	}
	b.mediaStateMu.Lock()
	defer b.mediaStateMu.Unlock()
	if b.mediaUnconfirmed == nil {
		b.mediaUnconfirmed = make(map[string]mediaResultEntry)
	}
	b.mediaUnconfirmed[taskRef] = entry
	b.pruneMediaSubmitUnconfirmedLocked(time.Now())
	_ = b.writeMediaSubmitUnconfirmedLocked()
}

// pruneMediaSubmitUnconfirmedLocked 先清过期记录，再按最旧优先压到上限以内。
// 调用方必须持有 mediaStateMu。
func (b *Bridge) pruneMediaSubmitUnconfirmedLocked(now time.Time) {
	if len(b.mediaUnconfirmed) > maxMediaSubmitUnconfirmed {
		for key, item := range b.mediaUnconfirmed {
			if now.Sub(item.createdAt) > mediaSubmitUnconfirmedTTL {
				delete(b.mediaUnconfirmed, key)
			}
		}
	}
	if len(b.mediaUnconfirmed) <= maxMediaSubmitUnconfirmed {
		return
	}
	oldestKey := ""
	var oldest time.Time
	for key, item := range b.mediaUnconfirmed {
		if oldestKey == "" || item.createdAt.Before(oldest) {
			oldestKey, oldest = key, item.createdAt
		}
	}
	if oldestKey != "" {
		delete(b.mediaUnconfirmed, oldestKey)
	}
}

func (b *Bridge) lookupMediaSubmitUnconfirmed(taskRef string) (mediaResult, bool) {
	taskRef = strings.TrimSpace(taskRef)
	if taskRef == "" {
		return mediaResult{}, false
	}
	b.mediaStateMu.Lock()
	defer b.mediaStateMu.Unlock()
	entry, ok := b.mediaUnconfirmed[taskRef]
	if !ok {
		return mediaResult{}, false
	}
	if time.Since(entry.createdAt) > mediaSubmitUnconfirmedTTL {
		delete(b.mediaUnconfirmed, taskRef)
		return mediaResult{}, false
	}
	return entry.result, true
}

// clearMediaSubmitUnconfirmed 在拿到上游任务号（binding 建立）或已经给出确定结论后丢弃
// 未确认标记，避免迟到的标记盖住后续真实的查询结果。
func (b *Bridge) clearMediaSubmitUnconfirmed(taskRef string) {
	taskRef = strings.TrimSpace(taskRef)
	if taskRef == "" {
		return
	}
	b.mediaStateMu.Lock()
	defer b.mediaStateMu.Unlock()
	if _, ok := b.mediaUnconfirmed[taskRef]; !ok {
		return
	}
	delete(b.mediaUnconfirmed, taskRef)
	_ = b.writeMediaSubmitUnconfirmedLocked()
}

func (b *Bridge) mediaSubmitUnconfirmedPath() string {
	if strings.TrimSpace(b.dataDir) == "" {
		return ""
	}
	return filepath.Join(b.dataDir, mediaSubmitUnconfirmedFileName)
}

// loadMediaSubmitUnconfirmed 在启动时把落盘的未确认记录读回内存，并丢弃已过 TTL
// 的条目（Layer 2 的冻结窗口是 24h，与 mediaSubmitUnconfirmedTTL 一致）。
func (b *Bridge) loadMediaSubmitUnconfirmed() error {
	path := b.mediaSubmitUnconfirmedPath()
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var list []mediaUnconfirmedRecord
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	now := time.Now()
	b.mediaStateMu.Lock()
	defer b.mediaStateMu.Unlock()
	if b.mediaUnconfirmed == nil {
		b.mediaUnconfirmed = make(map[string]mediaResultEntry, len(list))
	}
	for _, item := range list {
		ref := strings.TrimSpace(item.TaskRef)
		if ref == "" || item.StatusCode == 0 || len(item.Body) == 0 || item.CreatedAt <= 0 {
			continue
		}
		created := time.Unix(0, item.CreatedAt)
		if now.Sub(created) > mediaSubmitUnconfirmedTTL {
			continue
		}
		b.mediaUnconfirmed[ref] = mediaResultEntry{
			result:    mediaResult{StatusCode: item.StatusCode, Body: item.Body},
			createdAt: created,
			queryable: true,
		}
	}
	return nil
}

// writeMediaSubmitUnconfirmedLocked 原子落盘（临时文件 + rename）。调用方必须持有
// mediaStateMu；dataDir 为空（例如未启用运行目录）时静默跳过。
func (b *Bridge) writeMediaSubmitUnconfirmedLocked() error {
	path := b.mediaSubmitUnconfirmedPath()
	if path == "" {
		return nil
	}
	list := make([]mediaUnconfirmedRecord, 0, len(b.mediaUnconfirmed))
	for key, item := range b.mediaUnconfirmed {
		if len(item.result.Body) == 0 || item.result.StatusCode == 0 {
			continue
		}
		list = append(list, mediaUnconfirmedRecord{
			TaskRef:    key,
			StatusCode: item.result.StatusCode,
			Body:       json.RawMessage(item.result.Body),
			CreatedAt:  item.createdAt.UnixNano(),
		})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, "media-submit-unconfirmed-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(raw); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}

// mediaSubmitUnconfirmedResult 组装查询侧的终态：status=failed + 未确认错误码。
// 错误码用 media_result_unknown（beeftv.MediaTaskError.Pending 认可），桌面端会把它
// 落成 submission_unknown：既不自动重提，也不把「可能仍在处理」写成确定失败。
func mediaSubmitUnconfirmedResult(taskRef, mediaType string, status int) mediaResult {
	return mediaSubmitUnconfirmedWithErrorResult(taskRef, mediaType, status, "", "")
}

func mediaSubmitUnconfirmedWithErrorResult(taskRef, mediaType string, status int, providerCode, reason string) mediaResult {
	detail := "提交请求超时或连接中断"
	switch {
	case status == http.StatusGatewayTimeout:
		detail = "提交请求超时（HTTP 504）"
	case status > 0:
		detail = fmt.Sprintf("提交请求未获上游确认（HTTP %d）", status)
	}
	providerCode = strings.TrimSpace(providerCode)
	reason = strings.TrimSpace(reason)
	if len(reason) > 120 {
		reason = reason[:120]
	}
	if reason != "" {
		detail = fmt.Sprintf("%s：%s", detail, reason)
	}
	userMessage := detail + "，上游可能仍在处理。请先核对任务记录，确认未生成后再重试，避免重复扣费"
	if strings.TrimSpace(mediaType) == "" {
		mediaType = "video"
	}
	payload := map[string]any{
		"task_ref":   taskRef,
		"media_type": mediaType,
		"status":     "failed",
		"error": map[string]any{
			"code":         "media_result_unknown",
			"category":     "upstream",
			"message":      detail,
			"user_message": userMessage,
		},
	}
	if providerCode != "" {
		payload["error"].(map[string]any)["provider_code"] = providerCode
	}
	return mediaOKResult(payload)
}

func mediaSubmitUnconfirmedDetailResult(taskRef, mediaType, detail string) mediaResult {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = "提交结果尚未确认"
	}
	userMessage := detail + "。请先核对任务记录，确认未生成后再重试，避免重复扣费"
	if strings.TrimSpace(mediaType) == "" {
		mediaType = "video"
	}
	return mediaUnknownResult(taskRef, mediaType, detail, userMessage)
}

// mediaQueryUnknownResult 组装「查询阶段结论未知」的终态。用于上游 501（不支持状态查询）、
// 连续传输故障等场景：任务可能仍在生成，不能写 failed 诱导用户重新生成。
func mediaQueryUnknownResult(taskRef, mediaType, detail string) mediaResult {
	userMessage := detail + "。请先核对上游任务记录，确认已结束或未生成后再决定是否重新生成，避免重复扣费"
	if strings.TrimSpace(mediaType) == "" {
		mediaType = "video"
	}
	return mediaUnknownResult(taskRef, mediaType, detail, userMessage)
}

// mediaUnknownResult 是 Layer 2 唯一能立刻结束 2.5s 轮询、又不会把在途任务判死的形态：
// HTTP 200 + status=failed + code=media_result_unknown。beeftv 的 wait 只在 200 的
// completed/failed 上退出（media.go:580-586），504 会继续轮询；而 Pending()
// （media.go:107-109）只认 media_result_unknown / media_delivery_pending，
// 上层据此落到 submission_unknown，而不是「确定失败、可以重新生成」。
func mediaUnknownResult(taskRef, mediaType, detail, userMessage string) mediaResult {
	if strings.TrimSpace(mediaType) == "" {
		mediaType = "video"
	}
	payload := map[string]any{
		"task_ref":   taskRef,
		"media_type": mediaType,
		"status":     "failed",
		"error": map[string]any{
			"code":         "media_result_unknown",
			"category":     "upstream",
			"message":      detail,
			"user_message": userMessage,
		},
	}
	return mediaOKResult(payload)
}

// mediaErrorResult 生成桥接层自己的结构化错误响应：统一 {error:{code,category,message,user_message}} 信封。
func mediaErrorResult(status int, code, category, message, userMessage string) mediaResult {
	if status < 400 {
		status = http.StatusServiceUnavailable
	}
	if code == "" {
		code = "upstream_unavailable"
	}
	if category == "" {
		category = "upstream"
	}
	if strings.TrimSpace(userMessage) == "" {
		userMessage = message
	}
	return mediaResult{StatusCode: status, Body: mediaErrorBody(map[string]any{
		"code":         code,
		"category":     category,
		"message":      message,
		"user_message": userMessage,
	})}
}

// mediaRetryableResult 兼容旧调用方，实际构造交由 mediaErrorResult。
func mediaRetryableResult(status int, code, category, message, userMessage string) mediaResult {
	return mediaErrorResult(status, code, category, message, userMessage)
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
	w.Header().Set("Content-Type", rawBodyContentType(body))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// rawBodyContentType 只在响应体确实是 JSON 时才声明 application/json。网关
// （ALB / nginx）的 502/504 是 HTML 错误页，原样透传时如果贴成 JSON，桌面端会
// 按媒体协议去解析，错误信息退化成「媒体服务请求未能确认」甚至解析报错。
func rawBodyContentType(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || json.Valid(trimmed) {
		return "application/json; charset=utf-8"
	}
	return http.DetectContentType(body)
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
		return "insufficient_points", "可用积分不足，请先获取积分"
	case http.StatusUnprocessableEntity:
		return "price_unavailable", "当前模型或规格暂未配置积分定价，请切换其他模型或稍后重试"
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

type localKeyUnavailableError struct {
	msg string
}

func (e localKeyUnavailableError) Error() string {
	return e.msg
}

func (e localKeyUnavailableError) Is(target error) bool {
	return target == errLocalKeyUnavailable
}

func wrapLocalKeyUnavailable(err error) error {
	if err == nil {
		return errLocalKeyUnavailable
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return errLocalKeyUnavailable
	}
	return localKeyUnavailableError{msg: msg}
}

func localKeyUnavailableMessage(err error, fallback string) string {
	var structured localKeyUnavailableError
	if errors.As(err, &structured) && strings.TrimSpace(structured.msg) != "" {
		return strings.TrimSpace(structured.msg)
	}
	return fallback
}

func mediaSubmitBridgeFailureResult(_ mediaSubmitRequest, err error) mediaResult {
	switch {
	case errors.Is(err, errUnsupportedMediaType):
		return mediaErrorResult(http.StatusBadRequest, "capability_not_available", "client",
			errUnsupportedMediaType.Error(), errUnsupportedMediaType.Error())
	case errors.Is(err, errLocalKeyUnavailable):
		msg := localKeyUnavailableMessage(err, "托管服务密钥暂时不可用，请退出重新登录或检查账号配置")
		return mediaErrorResult(http.StatusBadRequest, "local_key_unavailable", "auth", msg, msg)
	default:
		return mediaRetryableResult(http.StatusServiceUnavailable, "media_submit_unconfirmed", "upstream",
			"提交请求超时或连接中断，结果尚未确认", "提交结果尚未确认，请稍后按同一任务编号查询，避免重复生成")
	}
}

func mediaQueryKeyUnavailableResult(err error) mediaResult {
	msg := localKeyUnavailableMessage(err, "托管服务查询密钥不可用，请退出重新登录或检查账号配置")
	return mediaErrorResult(http.StatusBadRequest, "local_key_unavailable", "auth", msg, msg)
}

func extractVideoFailureDetails(parsed map[string]any) (string, string) {
	if output, ok := parsed["output"].(map[string]any); ok {
		code, _ := output["code"].(string)
		msg, _ := output["message"].(string)
		if strings.TrimSpace(code) != "" || strings.TrimSpace(msg) != "" {
			return strings.TrimSpace(code), strings.TrimSpace(msg)
		}
	}
	code, _ := parsed["code"].(string)
	msg, _ := parsed["message"].(string)
	return strings.TrimSpace(code), strings.TrimSpace(msg)
}
