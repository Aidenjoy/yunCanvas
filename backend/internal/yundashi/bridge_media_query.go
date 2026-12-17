package yundashi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

type mediaQueryOnlyFailureEntry struct {
	result    mediaResult
	expiresAt time.Time
}

const mediaQueryOnlyFailureTTL = 30 * time.Minute

var (
	mediaQueryOnlyFailuresMu sync.Mutex
	mediaQueryOnlyFailures   = make(map[*Bridge]map[string]mediaQueryOnlyFailureEntry)
)

func (b *Bridge) storeMediaQueryOnlyFailure(taskRef string, res mediaResult) {
	if strings.TrimSpace(taskRef) == "" {
		return
	}
	now := time.Now()
	mediaQueryOnlyFailuresMu.Lock()
	defer mediaQueryOnlyFailuresMu.Unlock()
	m, ok := mediaQueryOnlyFailures[b]
	if !ok {
		m = make(map[string]mediaQueryOnlyFailureEntry)
		mediaQueryOnlyFailures[b] = m
	}
	for k, v := range m {
		if now.After(v.expiresAt) {
			delete(m, k)
		}
	}
	m[taskRef] = mediaQueryOnlyFailureEntry{
		result:    res,
		expiresAt: now.Add(mediaQueryOnlyFailureTTL),
	}
}

func (b *Bridge) lookupMediaQueryOnlyFailure(taskRef string) (mediaResult, bool) {
	now := time.Now()
	mediaQueryOnlyFailuresMu.Lock()
	defer mediaQueryOnlyFailuresMu.Unlock()
	m := mediaQueryOnlyFailures[b]
	if m == nil {
		return mediaResult{}, false
	}
	entry, ok := m[taskRef]
	if !ok {
		return mediaResult{}, false
	}
	if now.After(entry.expiresAt) {
		delete(m, taskRef)
		return mediaResult{}, false
	}
	return entry.result, true
}

func (b *Bridge) clearMediaQueryOnlyFailure(taskRef string) {
	mediaQueryOnlyFailuresMu.Lock()
	defer mediaQueryOnlyFailuresMu.Unlock()
	if m := mediaQueryOnlyFailures[b]; m != nil {
		delete(m, taskRef)
	}
}

func mediaQueryTerminalFailedResult(taskRef, mediaType, code, category, message string) mediaResult {
	if strings.TrimSpace(mediaType) == "" {
		mediaType = "video"
	}
	payload := map[string]any{
		"task_ref":   taskRef,
		"media_type": mediaType,
		"status":     "failed",
		"error": map[string]any{
			"code":         code,
			"category":     category,
			"message":      message,
			"user_message": message,
		},
	}
	raw, _ := json.Marshal(payload)
	return mediaResult{StatusCode: http.StatusOK, Body: raw}
}

func (b *Bridge) mediaQueryFaultResult(taskRef, mediaType, code, message string) mediaResult {
	if b.bumpMediaQueryFaults(taskRef) >= mediaQueryFaultThreshold {
		b.clearMediaQueryFaults(taskRef)
		return mediaQueryUnknownResult(taskRef, mediaType,
			fmt.Sprintf("连续 %d 次未能取得上游任务状态：%s", mediaQueryFaultThreshold, message))
	}
	return mediaRetryableResult(http.StatusServiceUnavailable, code, "upstream", message, "")
}

// mediaQueryAuthFaultResult 把查询阶段的 401/403 当可重试鉴权故障：桥的会话或
// 上游 Key 可能只是短暂失效，直接判 failed 会把已付费的在途任务永久烧掉。
func (b *Bridge) mediaQueryAuthFaultResult(taskRef, mediaType string, status int, body []byte) mediaResult {
	_, message := mediaStatusMessage(status)
	if _, upstreamMessage, ok := parseUpstreamErrorEnvelope(body); ok && strings.TrimSpace(upstreamMessage) != "" {
		message = upstreamMessage
	}
	if b.bumpMediaQueryFaults(taskRef) >= mediaQueryFaultThreshold {
		b.clearMediaQueryFaults(taskRef)
		return mediaQueryUnknownResult(taskRef, mediaType,
			fmt.Sprintf("连续 %d 次鉴权失败，无法确认任务状态：%s", mediaQueryFaultThreshold, message))
	}
	return mediaRetryableResult(http.StatusServiceUnavailable, "upstream_auth_unavailable", "auth",
		message, "托管服务鉴权暂时不可用，任务仍在处理中，请稍后重试或重新登录")
}

func (b *Bridge) handleMediaTaskQuery(w http.ResponseWriter, r *http.Request) {
	taskRef := strings.TrimSpace(r.PathValue("task_ref"))
	if taskRef == "" {
		writeRawJSON(w, http.StatusBadRequest, mediaRetryableResult(http.StatusBadRequest,
			"missing_task_ref", "client", "missing task_ref", "缺少任务编号").Body)
		return
	}
	// 终态结果（同步生图 / 已完成的视频）直接复用，避免重复查询与重复计异常。
	if cached, ok := b.lookupMediaResult(taskRef, true); ok {
		if cached.StatusCode == http.StatusNotFound {
			code, _, _ := parseUpstreamErrorEnvelope(cached.Body)
			if strings.TrimSpace(code) == "" || strings.EqualFold(strings.TrimSpace(code), "media_task_not_found") {
				code = "upstream_model_or_endpoint_not_found"
			}
			writeRawJSON(w, http.StatusOK, mediaQueryTerminalFailedResult(taskRef, strings.TrimSpace(r.URL.Query().Get("media_type")), code, "upstream", "当前模型或上游接口不可用，请检查模型名称与渠道配置").Body)
			return
		}
		writeRawJSON(w, cached.StatusCode, cached.Body)
		return
	}
	if failed, ok := b.lookupMediaQueryOnlyFailure(taskRef); ok {
		writeRawJSON(w, failed.StatusCode, failed.Body)
		return
	}
	binding, ok := b.lookupMediaTaskBinding(taskRef)
	if !ok || strings.TrimSpace(binding.UpstreamTaskID) == "" {
		// 提交阶段 5xx/超时且没拿到任务号：这里必须收敛，不能回 404。
		// 桌面端只会把 200 + status=failed 当成终态，404 会让它每 2.5s 无限轮询。
		if unconfirmed, found := b.lookupMediaSubmitUnconfirmed(taskRef); found {
			writeRawJSON(w, unconfirmed.StatusCode, unconfirmed.Body)
			return
		}
		writeRawJSON(w, http.StatusNotFound, mediaRetryableResult(http.StatusNotFound,
			"media_task_not_found", "upstream", "未找到对应的上游媒体任务",
			"查不到这个编号的提交记录").Body)
		return
	}
	mediaType := strings.TrimSpace(binding.MediaType)
	if mediaType == "" {
		mediaType = strings.TrimSpace(r.URL.Query().Get("media_type"))
	}
	if mediaType == "" {
		mediaType = "video"
	}

	model, is4K := binding.queryKeySpec()
	if model == "" {
		model = strings.TrimSpace(r.URL.Query().Get("model"))
	}
	prefix := strings.TrimSpace(binding.QueryPrefix)
	if prefix == "" {
		switch {
		case isWanVideoModel(model):
			prefix = "/api/v1/tasks/"
		case isSeedanceVideoModel(model):
			prefix = "/api/v3/contents/generations/tasks/"
		case strings.HasPrefix(binding.UpstreamTaskID, "cgt-"):
			prefix = "/api/v3/contents/generations/tasks/"
		default:
			prefix = "/v1/videos/"
		}
	}
	statusCode, respHeader, respBytes, err := b.doVideoQuery(r, prefix, binding.UpstreamTaskID, model, is4K)
	if err != nil {
		if errors.Is(err, errLocalKeyUnavailable) {
			log.Printf("[yundashi] media query key unavailable: model=%s task_ref=%s err=%v", model, taskRef, err)
			res := mediaQueryKeyUnavailableResult(err)
			writeRawJSON(w, res.StatusCode, res.Body)
			return
		}
		res := b.mediaQueryFaultResult(taskRef, mediaType, "upstream_query_unavailable", "查询上游任务状态失败：连接超时或中断")
		writeRawJSON(w, res.StatusCode, res.Body)
		return
	}
	if prefix == "/v1/videos/" && statusCode == http.StatusNotImplemented {
		fbStatus, fbHeader, fbBytes, fbErr := b.doVideoQuery(r, "/v1/video/generations/", binding.UpstreamTaskID, model, is4K)
		if fbErr != nil {
			if errors.Is(fbErr, errLocalKeyUnavailable) {
				log.Printf("[yundashi] media query fallback key unavailable: model=%s task_ref=%s err=%v", model, taskRef, fbErr)
				res := mediaQueryKeyUnavailableResult(fbErr)
				writeRawJSON(w, res.StatusCode, res.Body)
				return
			}
			res := b.mediaQueryFaultResult(taskRef, mediaType, "upstream_query_unavailable", "查询上游任务状态失败：连接超时或中断")
			writeRawJSON(w, res.StatusCode, res.Body)
			return
		}
		statusCode, respHeader, respBytes = fbStatus, fbHeader, fbBytes
		if statusCode < 400 {
			_ = b.updateMediaTaskQueryPrefix(taskRef, "/v1/video/generations/")
		}
	}

	if statusCode == http.StatusNotImplemented || (statusCode >= 400 && strings.Contains(strings.ToLower(string(respBytes)), "not_implemented")) {
		_, msg := extractUpstreamErrorFields(respBytes)
		if strings.TrimSpace(msg) == "" || strings.EqualFold(strings.TrimSpace(msg), "not_implemented") {
			msg = "当前模型或接口暂不支持查询任务状态（not_implemented）"
		}
		// 501 只说明「查不到状态」，不代表任务失败：写成 failed 会让用户重新生成，
		// 而原任务可能仍在跑并照常扣费。这里收敛为「结论未知」，由人工核对。
		b.clearMediaQueryFaults(taskRef)
		res := mediaQueryUnknownResult(taskRef, mediaType, msg)
		writeRawJSON(w, res.StatusCode, res.Body)
		return
	}

	if statusCode >= 400 {
		// 401/403 可能只是桥的会话或上游 Key 短暂失效：直接收敛成 failed 会把
		// 已付费的在途任务永久判死，所以按可重试鉴权故障计数。
		if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
			res := b.mediaQueryAuthFaultResult(taskRef, mediaType, statusCode, respBytes)
			writeRawJSON(w, res.StatusCode, res.Body)
			return
		}
		// 402 是明确结论（余额不足），原样收敛成 failed 并带上可操作文案。
		if statusCode == http.StatusPaymentRequired {
			code, msg := mediaStatusMessage(statusCode)
			if _, upstreamMessage, ok := parseUpstreamErrorEnvelope(respBytes); ok && strings.TrimSpace(upstreamMessage) != "" {
				msg = upstreamMessage
			}
			b.finishMediaTask(w, taskRef, binding, mediaType, code, mediaErrorCategory(statusCode), msg)
			return
		}
		// 429/5xx 多为瞬时抖动：先放行让桌面端重试，连续超阈值再收敛为失败。
		if statusCode == http.StatusTooManyRequests || statusCode >= 500 {
			if b.bumpMediaQueryFaults(taskRef) >= mediaQueryFaultThreshold {
				code, msg := mediaStatusMessage(statusCode)
				b.finishMediaTask(w, taskRef, binding, mediaType, code, mediaErrorCategory(statusCode), msg)
				return
			}
		}
		if ct := respHeader.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(statusCode)
		_, _ = w.Write(respBytes)
		return
	}

	var parsed map[string]any
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		// 200 却不是 JSON（WAF 拦截页、登录页）：以前这里每次回 502 且不计数，
		// 桌面端会以 2.5s 间隔永远轮询下去。纳入故障阈值后才会真正收敛。
		res := b.mediaQueryFaultResult(taskRef, mediaType, "invalid_upstream_response", "上游返回了无效的 JSON 响应")
		writeRawJSON(w, res.StatusCode, res.Body)
		return
	}
	rawStatus := extractVideoStatus(parsed)
	status := normalizeMediaTaskStatus(rawStatus, mediaType)
	if status == "completed" && extractVideoURL(parsed) == "" {
		// 「已完成但没有结果地址」不能当终态：既不能写 usage_state=completed，
		// 也不能缓存 30 分钟，否则桌面端会在同一个空结果上打转到缓存过期。
		res := b.mediaQueryFaultResult(taskRef, mediaType, "media_result_incomplete", "上游已标记完成但尚未返回结果地址")
		writeRawJSON(w, res.StatusCode, res.Body)
		return
	}
	b.clearMediaQueryFaults(taskRef)
	b.clearMediaSubmitUnconfirmed(taskRef)

	out := map[string]any{
		"task_ref":   taskRef,
		"task_id":    binding.UpstreamTaskID,
		"media_type": mediaType,
		"status":     status,
	}
	if progress, ok := parsed["progress"]; ok {
		out["progress"] = progress
	}
	if meta, ok := parsed["metadata"].(map[string]any); ok {
		out["metadata"] = meta
	}
	if usage, ok := parsed["usage"]; ok && usage != nil {
		out["usage"] = usage
	}
	if videoURL := extractVideoURL(parsed); videoURL != "" && status == "completed" {
		out["usage_state"] = "completed"
		outputItem := map[string]any{
			"kind": mediaType,
			"url":  videoURL,
		}
		if lastFrameURL := extractLastFrameURL(parsed); lastFrameURL != "" {
			out["last_frame_url"] = lastFrameURL
			outputItem["metadata"] = map[string]any{"last_frame_url": lastFrameURL}
			meta, _ := out["metadata"].(map[string]any)
			if meta == nil {
				meta = map[string]any{}
			}
			meta["last_frame_url"] = lastFrameURL
			out["metadata"] = meta
		}
		out["outputs"] = []map[string]any{outputItem}
	}
	if errObj, ok := parsed["error"].(map[string]any); ok && errObj != nil {
		code, _ := errObj["code"].(string)
		msg, _ := errObj["message"].(string)
		if strings.TrimSpace(code) == "" {
			code = "upstream_error"
		}
		if strings.TrimSpace(msg) == "" {
			msg = "视频生成失败"
		}
		out["status"] = "failed"
		out["usage_state"] = "failed"
		out["error"] = map[string]any{
			"code":         code,
			"category":     "upstream",
			"message":      msg,
			"user_message": friendlyMediaErrorMessage(code, msg),
			"task_id":      binding.UpstreamTaskID,
		}
	} else if status == "failed" {
		code, msg := extractVideoFailureDetails(parsed)
		if code == "" {
			code = "media_task_failed"
		}
		if msg == "" {
			msg = "视频生成失败"
		}
		out["usage_state"] = "failed"
		out["error"] = map[string]any{
			"code":         code,
			"category":     "upstream",
			"message":      msg,
			"user_message": friendlyMediaErrorMessage(code, msg),
			"task_id":      binding.UpstreamTaskID,
		}
	}
	result := mediaOKResult(out)
	if status == "completed" || status == "failed" {
		b.storeMediaResult(taskRef, result, true)
	}
	writeRawJSON(w, result.StatusCode, result.Body)
}

// finishMediaTask 输出一个确定的 failed 终态，并缓存下来避免重复判定。
func (b *Bridge) finishMediaTask(w http.ResponseWriter, taskRef string, binding mediaTaskBinding, mediaType, code, category, message string) {
	b.clearMediaQueryFaults(taskRef)
	userMsg := friendlyMediaErrorMessage(code, message)
	out := map[string]any{
		"task_ref":    taskRef,
		"task_id":     binding.UpstreamTaskID,
		"media_type":  mediaType,
		"status":      "failed",
		"usage_state": "failed",
		"error": map[string]any{
			"code":         code,
			"category":     category,
			"message":      message,
			"user_message": userMsg,
			"task_id":      binding.UpstreamTaskID,
		},
	}
	result := mediaOKResult(out)
	b.storeMediaResult(taskRef, result, true)
	writeRawJSON(w, result.StatusCode, result.Body)
}

func extractLastFrameURL(parsed map[string]any) string {
	if content, ok := parsed["content"].(map[string]any); ok {
		if u, _ := content["last_frame_url"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	if u, _ := parsed["last_frame_url"].(string); strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u)
	}
	if meta, ok := parsed["metadata"].(map[string]any); ok {
		if u, _ := meta["last_frame_url"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	if data, ok := parsed["data"].(map[string]any); ok {
		if u, _ := data["last_frame_url"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	return ""
}
