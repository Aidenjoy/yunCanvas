package yundashi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	mediaTaskBindingsFileName = "media-task-bindings.json"
	maxMediaTaskBindings      = 500

	// mediaUpstreamTimeout 必须小于桌面端媒体请求总超时（5 分钟），
	// 留出桥接层回写响应的余量，否则桥先断开会让桌面端只看到传输失败。
	mediaUpstreamTimeout = 240 * time.Second
	// mediaUploadTimeout 给参考素材上传用：几十 MB 的文件不能按 30s 会话超时算。
	mediaUploadTimeout = 180 * time.Second

	// mediaResultTTL 是 task_ref → 提交/终态结果的短时缓存寿命。
	mediaResultTTL  = 30 * time.Minute
	maxMediaResults = 256
	// mediaQueryFaultThreshold 是轮询阶段连续可重试异常的容忍次数：
	// 偶发 5xx/429 不能单次误杀，连续超过阈值才收敛为失败，避免无限 2.5s 轮询。
	mediaQueryFaultThreshold = 8
)

var errUnsupportedMediaType = errors.New("当前托管模式暂不支持该媒体类型")

type mediaTaskBinding struct {
	TaskRef        string `json:"task_ref"`
	UpstreamTaskID string `json:"upstream_task_id"`
	MediaType      string `json:"media_type"`
	QueryPrefix    string `json:"query_prefix,omitempty"`
	// Model/Resolution 让查询沿用提交时的视频 Key 规格（模型 + 4K 档位），
	// 不再落到通用 Key 上。
	Model      string `json:"model,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	CreatedAt  int64  `json:"created_at"`
}

// mediaResult 是一次提交/查询已经确定的响应。

func (b *Bridge) mediaTaskBindingsPath() string {
	if strings.TrimSpace(b.dataDir) == "" {
		return ""
	}
	return filepath.Join(b.dataDir, mediaTaskBindingsFileName)
}

func (b *Bridge) loadMediaTaskBindings() error {
	path := b.mediaTaskBindingsPath()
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
	var list []mediaTaskBinding
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	b.mediaTaskMu.Lock()
	defer b.mediaTaskMu.Unlock()
	if b.mediaTasks == nil {
		b.mediaTasks = make(map[string]mediaTaskBinding, len(list))
	}
	for _, item := range list {
		if strings.TrimSpace(item.TaskRef) != "" && strings.TrimSpace(item.UpstreamTaskID) != "" {
			b.mediaTasks[item.TaskRef] = item
		}
	}
	return nil
}

func (b *Bridge) writeMediaTaskBindingsLocked() error {
	list := make([]mediaTaskBinding, 0, len(b.mediaTasks))
	for _, v := range b.mediaTasks {
		list = append(list, v)
	}
	path := b.mediaTaskBindingsPath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(path), "media-task-bindings-*.tmp")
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

func (b *Bridge) saveMediaTaskBinding(binding mediaTaskBinding) error {
	binding.TaskRef = strings.TrimSpace(binding.TaskRef)
	binding.UpstreamTaskID = strings.TrimSpace(binding.UpstreamTaskID)
	if binding.TaskRef == "" || binding.UpstreamTaskID == "" {
		return nil
	}
	b.mediaTaskMu.Lock()
	if b.mediaTasks == nil {
		b.mediaTasks = make(map[string]mediaTaskBinding)
	}
	existing := b.mediaTasks[binding.TaskRef]
	if binding.QueryPrefix == "" {
		binding.QueryPrefix = existing.QueryPrefix
	}
	if binding.Model == "" {
		binding.Model = existing.Model
	}
	if binding.Resolution == "" {
		binding.Resolution = existing.Resolution
	}
	binding.CreatedAt = time.Now().UnixNano()
	b.mediaTasks[binding.TaskRef] = binding
	if len(b.mediaTasks) > maxMediaTaskBindings {
		list := make([]mediaTaskBinding, 0, len(b.mediaTasks))
		for _, v := range b.mediaTasks {
			list = append(list, v)
		}
		sort.Slice(list, func(i, j int) bool {
			return list[i].CreatedAt > list[j].CreatedAt
		})
		trimmed := make(map[string]mediaTaskBinding, maxMediaTaskBindings)
		for _, v := range list[:maxMediaTaskBindings] {
			trimmed[v.TaskRef] = v
		}
		b.mediaTasks = trimmed
	}
	err := b.writeMediaTaskBindingsLocked()
	b.mediaTaskMu.Unlock()
	return err
}

func (b *Bridge) updateMediaTaskQueryPrefix(taskRef, queryPrefix string) error {
	taskRef = strings.TrimSpace(taskRef)
	queryPrefix = strings.TrimSpace(queryPrefix)
	if taskRef == "" || queryPrefix == "" {
		return nil
	}
	b.mediaTaskMu.Lock()
	defer b.mediaTaskMu.Unlock()
	if b.mediaTasks == nil {
		return nil
	}
	binding, ok := b.mediaTasks[taskRef]
	if !ok || binding.QueryPrefix == queryPrefix {
		return nil
	}
	binding.QueryPrefix = queryPrefix
	b.mediaTasks[taskRef] = binding
	return b.writeMediaTaskBindingsLocked()
}

func (b *Bridge) lookupMediaTaskBinding(taskRef string) (mediaTaskBinding, bool) {
	b.mediaTaskMu.RLock()
	defer b.mediaTaskMu.RUnlock()
	if b.mediaTasks == nil {
		return mediaTaskBinding{}, false
	}
	binding, ok := b.mediaTasks[strings.TrimSpace(taskRef)]
	return binding, ok
}

// queryKeySpec 让查询沿用提交时的视频 Key 规格（模型 + 4K 档位），
// 而不是传空 model 落回通用 Key。
func (binding mediaTaskBinding) queryKeySpec() (string, bool) {
	return strings.TrimSpace(binding.Model), normalizeVideoResolutionTier(binding.Resolution) == "4k"
}

// ---------------------------------------------------------------------------
// 提交
// ---------------------------------------------------------------------------

func (b *Bridge) handleMediaTaskSubmit(w http.ResponseWriter, r *http.Request) {
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
		return
	}
	var req mediaSubmitRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	req.TaskRef = strings.TrimSpace(req.TaskRef)
	if req.TaskRef == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"code":     "missing_task_ref",
			"category": "client",
			"message":  "缺少 task_ref，无法保证同一次提交只扣费一次",
		}})
		return
	}

	// 桌面端在超时后会按同一个 task_ref 重发，命中缓存就不再向上游提交。
	if cached, ok := b.lookupMediaResult(req.TaskRef, false); ok {
		writeRawJSON(w, cached.StatusCode, cached.Body)
		return
	}

	value, err := b.sf.Do("media-submit:"+req.TaskRef, func() (any, error) {
		if cached, ok := b.lookupMediaResult(req.TaskRef, false); ok {
			return cached, nil
		}
		return b.submitMediaTask(r.Context(), req)
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	result, _ := value.(mediaResult)
	if result.StatusCode == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "媒体提交未返回结果"})
		return
	}
	writeRawJSON(w, result.StatusCode, result.Body)
}

func (b *Bridge) submitMediaTask(ctx context.Context, req mediaSubmitRequest) (mediaResult, error) {
	targetPath, upstreamBody, is4K := buildMediaUpstreamBody(req)
	if targetPath == "" {
		// 目录已不再声明 audio，这里只做兜底提示，不再把音频塞进图片接口。
		return mediaResult{}, errUnsupportedMediaType
	}

	encoded, err := json.Marshal(upstreamBody)
	if err != nil {
		return mediaResult{}, err
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, b.utokenURL(targetPath), bytes.NewReader(encoded))
	if err != nil {
		return mediaResult{}, err
	}
	upReq.Header.Set("Content-Type", "application/json")
	if b.keys != nil {
		if key, keyErr := b.keys.ResolveKeyForRequest(ctx, targetPath, req.Model, is4K); keyErr == nil && key != "" {
			upReq.Header.Set("Authorization", "Bearer "+key)
		}
	}
	httpClient := b.tokenHTTPClient()
	if req.MediaType != "video" {
		httpClient = b.mediaHTTPClient()
	}
	resp, err := httpClient.Do(upReq)
	if err != nil {
		return mediaResult{}, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))

	if resp.StatusCode >= 400 {
		return b.mediaSubmitFailure(req, resp, respBytes), nil
	}

	// Wrap synchronous/async upstream response into managed-media-v1 MediaTask envelope.
	var parsed map[string]any
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		if req.MediaType != "video" {
			return jsonMediaResult(http.StatusBadRequest, "invalid_upstream_response", "upstream", "上游返回了无效的生图响应"), nil
		}
	}
	taskID := req.TaskRef
	if id, _ := parsed["id"].(string); strings.TrimSpace(id) != "" {
		taskID = strings.TrimSpace(id)
	} else if id, _ := parsed["task_id"].(string); strings.TrimSpace(id) != "" {
		taskID = strings.TrimSpace(id)
	}
	rawStatus, _ := parsed["status"].(string)
	status := normalizeMediaTaskStatus(rawStatus, req.MediaType)

	if req.MediaType == "image" {
		if errObj, ok := parsed["error"].(map[string]any); ok && errObj != nil {
			code, msg := extractUpstreamErrorFields(respBytes)
			if code == "" {
				code = "upstream_image_error"
			}
			return jsonMediaResult(http.StatusBadRequest, code, "upstream", msg), nil
		}
		outputs := extractImageOutputs(parsed)
		if len(outputs) == 0 {
			return jsonMediaResult(http.StatusBadRequest, "empty_image_outputs", "upstream", "上游未返回有效的图片结果"), nil
		}
		out := map[string]any{
			"task_ref":    req.TaskRef,
			"task_id":     taskID,
			"id":          taskID,
			"media_type":  req.MediaType,
			"status":      "completed",
			"usage_state": "completed",
			"outputs":     outputs,
			"result":      parsed,
		}
		if usage, ok := parsed["usage"]; ok && usage != nil {
			out["usage"] = usage
		}
		result := mediaOKResult(out)
		// 生图是同步的：结果落进 task_ref 缓存，客户端超时后重发或补查都能拿到，
		// 不会落到「图片任务只能按原编号查询」的 404 死路。
		b.storeMediaResult(req.TaskRef, result, true)
		return result, nil
	}

	if taskID != "" && taskID != req.TaskRef {
		// wan3 提交时分辨率已被归一成 480P/720P/1080P，绑定必须存归一后的档位，
		// 否则查询会按原始 "4k" 去选 4K Key，与提交时实际使用的 Key 不一致。
		bindingResolution := mediaStringOption(req.Options, "resolution")
		if isWan3VideoModel(req.Model) {
			bindingResolution = normalizeWan3ResolutionTier(req.Options)
		}
		binding := mediaTaskBinding{
			TaskRef:        req.TaskRef,
			UpstreamTaskID: taskID,
			MediaType:      req.MediaType,
			Model:          req.Model,
			Resolution:     bindingResolution,
		}
		_ = b.saveMediaTaskBinding(binding)
	}
	submitPayload := map[string]any{
		"task_ref":   req.TaskRef,
		"task_id":    taskID,
		"id":         taskID,
		"media_type": req.MediaType,
		"status":     status,
		"result":     parsed,
	}
	if status == "completed" {
		submitPayload["usage_state"] = "completed"
	} else if status == "failed" {
		submitPayload["usage_state"] = "failed"
	}
	result := mediaOKResult(submitPayload)
	// 视频提交只做去重缓存，不能标记成可查询终态，否则轮询会一直读到 queued。
	b.storeMediaResult(req.TaskRef, result, false)
	return result, nil
}

// mediaSubmitFailure 把提交阶段的失败映射成桌面端能判定的确定性拒绝。
// 401/402/403 本来就是确定性 4xx；明确的 429（限流/额度拒绝）如果原样回 429，
// 桌面端会认为「可能已受理」而进入 2.5s 无限轮询，所以收敛成 400 + 原始错误信息。
func (b *Bridge) mediaSubmitFailure(req mediaSubmitRequest, resp *http.Response, body []byte) mediaResult {
	code, message, explicit := parseUpstreamErrorEnvelope(body)
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden:
		if !explicit {
			code, message = mediaStatusMessage(resp.StatusCode)
		}
		if code == "" {
			code, _ = mediaStatusMessage(resp.StatusCode)
		}
		return b.rememberMediaSubmitRejection(req.TaskRef, jsonMediaResult(resp.StatusCode, code, mediaErrorCategory(resp.StatusCode), message))
	case http.StatusTooManyRequests:
		if explicit {
			if code == "" {
				code = "rate_limit_rejected"
			}
			return b.rememberMediaSubmitRejection(req.TaskRef, jsonMediaResult(http.StatusBadRequest, code, mediaErrorCategory(resp.StatusCode), message))
		}
	}
	if resp.StatusCode >= 500 && isUpstreamRequestValidationFailure(body) {
		upstreamCode, upstreamMessage := extractUpstreamErrorFields(body)
		if upstreamCode == "" {
			upstreamCode = "upstream_invalid_request"
		}
		return b.rememberMediaSubmitRejection(req.TaskRef, jsonMediaResult(http.StatusBadRequest, upstreamCode, "upstream", upstreamMessage))
	}
	if len(body) == 0 {
		code, message = mediaStatusMessage(resp.StatusCode)
		return b.rememberMediaSubmitRejection(req.TaskRef, jsonMediaResult(resp.StatusCode, code, mediaErrorCategory(resp.StatusCode), message))
	}
	return b.rememberMediaSubmitRejection(req.TaskRef, mediaResult{StatusCode: resp.StatusCode, Body: body})
}

// rememberMediaSubmitRejection 把确定性拒单按 task_ref 记进终态缓存。
//
// 没有这条记录时，提交阶段被 4xx 拒掉的任务在后续「查询上游状态」里既没有
// binding 也没有结果缓存，会被当成「查不到这个编号的提交记录」，把真实的
// 参数错误（例如 wan3.0 分辨率）掩盖成一句误导性的 404；自动取回也会因为
// 分类不到终态而反复重扫。写入后查询直接回放原始 4xx，桌面端据此判成
// 确定性拒绝并停止轮询。5xx 不写缓存：它不代表上游拒绝，同 task_ref 重发
// 仍应重新提交。
func (b *Bridge) rememberMediaSubmitRejection(taskRef string, result mediaResult) mediaResult {
	if isCacheableMediaSubmitRejection(result.StatusCode) {
		b.storeMediaResult(taskRef, result, true)
	}
	return result
}

func isCacheableMediaSubmitRejection(status int) bool {
	switch status {
	case http.StatusBadRequest,
		http.StatusUnauthorized,
		http.StatusPaymentRequired,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusMethodNotAllowed,
		http.StatusUnprocessableEntity:
		return true
	}
	return false
}

func extractImageOutputs(parsed map[string]any) []map[string]any {
	rawData, ok := parsed["data"].([]any)
	if !ok || len(rawData) == 0 {
		return nil
	}
	outputs := make([]map[string]any, 0, len(rawData))
	for _, entry := range rawData {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		u, _ := item["url"].(string)
		u = strings.TrimSpace(u)
		b64, _ := item["b64_json"].(string)
		b64 = strings.TrimSpace(b64)
		if u == "" && b64 == "" {
			continue
		}
		if u == "" && b64 != "" {
			u = "data:image/png;base64," + b64
		}
		meta := make(map[string]any)
		for k, v := range item {
			if k != "url" {
				meta[k] = v
			}
		}
		outItem := map[string]any{
			"kind": "image",
			"url":  u,
		}
		if len(meta) > 0 {
			outItem["metadata"] = meta
		}
		outputs = append(outputs, outItem)
	}
	return outputs
}

func isUpstreamRequestValidationFailure(body []byte) bool {
	lower := strings.ToLower(string(body))
	for _, marker := range []string{
		"convert_to_",
		"_request_failed",
		"duration must be",
		"invalid_",
		"model_not_found",
		"无可用渠道",
		"no available channel",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func friendlyMediaErrorMessage(code, message string) string {
	combined := strings.ToLower(strings.TrimSpace(code) + " " + strings.TrimSpace(message))
	switch {
	case strings.Contains(combined, "datainspectionfailed") ||
		strings.Contains(combined, "green net check rejected") ||
		strings.Contains(combined, "content_policy") ||
		strings.Contains(combined, "content_filter") ||
		strings.Contains(combined, "safety") ||
		strings.Contains(combined, "sensitive") ||
		strings.Contains(combined, "moderation") ||
		strings.Contains(combined, "审核") ||
		strings.Contains(combined, "违规"):
		return "生成结果未通过内容安全审核，请调整提示词或参考图后重试"
	case strings.Contains(combined, "insufficient_quota") ||
		strings.Contains(combined, "insufficient_balance") ||
		strings.Contains(combined, "quota") ||
		strings.Contains(combined, "余额不足") ||
		strings.Contains(combined, "额度不足"):
		return "账户余额不足，请充值后重试"
	case strings.Contains(combined, "timeout") ||
		strings.Contains(combined, "deadline exceeded") ||
		strings.Contains(combined, "timed out"):
		return "上游模型响应超时，请稍后重试"
	case strings.Contains(combined, "cancelled") ||
		strings.Contains(combined, "canceled") ||
		strings.Contains(combined, "expired"):
		return "任务已取消或已过期，请重新生成"
	case strings.Contains(combined, "invalid_") ||
		strings.Contains(combined, "duration must be") ||
		strings.Contains(combined, "convert_to_") ||
		strings.Contains(combined, "bad_request") ||
		strings.Contains(combined, "unsupported"):
		if strings.TrimSpace(message) != "" {
			return strings.TrimSpace(message)
		}
		return "请求参数不符合当前模型要求，请调整参数后重试"
	}
	if strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message)
	}
	return "视频生成失败，请稍后重试"
}

func extractUpstreamErrorFields(body []byte) (string, string) {
	if code, message, ok := parseUpstreamErrorEnvelope(body); ok {
		return code, message
	}
	raw := strings.TrimSpace(string(body))
	if raw == "" {
		raw = "上游请求参数校验失败"
	}
	return "", raw
}

func extractVideoURL(parsed map[string]any) string {
	if meta, ok := parsed["metadata"].(map[string]any); ok {
		if u, _ := meta["url"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	if content, ok := parsed["content"].(map[string]any); ok {
		if u, _ := content["video_url"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	if data, ok := parsed["data"].(map[string]any); ok {
		if content, ok := data["content"].(map[string]any); ok {
			if u, _ := content["video_url"].(string); strings.TrimSpace(u) != "" {
				return strings.TrimSpace(u)
			}
		}
		if u, _ := data["video_url"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	if output, ok := parsed["output"].(map[string]any); ok {
		if u, _ := output["video_url"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	if u, _ := parsed["video_url"].(string); strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u)
	}
	if u, _ := parsed["url"].(string); strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u)
	}
	return ""
}

func extractVideoStatus(parsed map[string]any) string {
	if s, _ := parsed["status"].(string); strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	if output, ok := parsed["output"].(map[string]any); ok {
		if s, _ := output["task_status"].(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if data, ok := parsed["data"].(map[string]any); ok {
		if s, _ := data["status"].(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func (b *Bridge) doVideoQuery(r *http.Request, prefix, upstreamTaskID, model string, is4K bool) (int, http.Header, []byte, error) {
	targetPath := prefix + url.PathEscape(upstreamTaskID)
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, b.utokenURL(targetPath), nil)
	if err != nil {
		return 0, nil, nil, err
	}
	if b.keys != nil {
		// 查询沿用提交时的视频 Key 规格（模型 + 4K），不要落回通用 Key。
		if key, keyErr := b.keys.ResolveKeyForRequest(r.Context(), prefix, model, is4K); keyErr == nil && key != "" {
			upReq.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := b.tokenHTTPClient().Do(upReq)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, resp.Header, respBytes, nil
}

// handleUnsupportedTool 给上游未实现的工具能力一个明确的中文结论。
func (b *Bridge) handleUnsupportedTool(w http.ResponseWriter, r *http.Request) {
	message := "当前托管模式暂不支持该工具能力（超分 / 智能擦除），请在本地处理或改用其他工具"
	writeJSON(w, http.StatusNotImplemented, map[string]any{
		"error": map[string]any{
			"code":         "capability_not_available",
			"category":     "upstream",
			"message":      message,
			"user_message": message,
		},
	})
}

func (b *Bridge) handleMediaTaskQuery(w http.ResponseWriter, r *http.Request) {
	taskRef := strings.TrimSpace(r.PathValue("task_ref"))
	if taskRef == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"code":     "missing_task_ref",
			"category": "client",
			"message":  "missing task_ref",
		}})
		return
	}
	// 终态结果（同步生图 / 已完成的视频）直接复用，避免重复查询与重复计异常。
	if cached, ok := b.lookupMediaResult(taskRef, true); ok {
		writeRawJSON(w, cached.StatusCode, cached.Body)
		return
	}
	binding, ok := b.lookupMediaTaskBinding(taskRef)
	if !ok || strings.TrimSpace(binding.UpstreamTaskID) == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{
			"code":     "media_task_not_found",
			"category": "upstream",
			"message":  "未找到对应的上游媒体任务",
		}})
		return
	}
	mediaType := strings.TrimSpace(binding.MediaType)
	if mediaType == "" {
		mediaType = strings.TrimSpace(r.URL.Query().Get("media_type"))
	}
	if mediaType == "" {
		mediaType = "video"
	}

	prefix := strings.TrimSpace(binding.QueryPrefix)
	if prefix == "" {
		if strings.HasPrefix(binding.UpstreamTaskID, "cgt-") {
			prefix = "/v1/video/generations/"
		} else {
			prefix = "/v1/videos/"
		}
	}
	model, is4K := binding.queryKeySpec()
	statusCode, respHeader, respBytes, err := b.doVideoQuery(r, prefix, binding.UpstreamTaskID, model, is4K)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if prefix == "/v1/videos/" && statusCode == http.StatusNotImplemented {
		fbStatus, fbHeader, fbBytes, fbErr := b.doVideoQuery(r, "/v1/video/generations/", binding.UpstreamTaskID, model, is4K)
		if fbErr != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": fbErr.Error()})
			return
		}
		statusCode, respHeader, respBytes = fbStatus, fbHeader, fbBytes
		if statusCode < 400 {
			_ = b.updateMediaTaskQueryPrefix(taskRef, "/v1/video/generations/")
		}
	}

	if statusCode == http.StatusNotImplemented || (statusCode >= 400 && strings.Contains(strings.ToLower(string(respBytes)), "not_implemented")) {
		_, msg := extractUpstreamErrorFields(respBytes)
		if strings.TrimSpace(msg) == "" {
			msg = "当前模型或接口暂不支持查询任务状态 (not_implemented)"
		}
		b.finishMediaTask(w, taskRef, binding, mediaType, "not_implemented", "upstream", msg)
		return
	}

	if statusCode >= 400 {
		// 401/402/403 是确定性失败：继续轮询只会让桌面端一直转。
		if statusCode == http.StatusUnauthorized || statusCode == http.StatusPaymentRequired || statusCode == http.StatusForbidden {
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
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{
			"code":     "invalid_upstream_response",
			"category": "upstream",
			"message":  "上游返回了无效的 JSON 响应",
		}})
		return
	}
	b.clearMediaQueryFaults(taskRef)

	rawStatus := extractVideoStatus(parsed)
	status := normalizeMediaTaskStatus(rawStatus, mediaType)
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
	if videoURL := extractVideoURL(parsed); videoURL != "" && status == "completed" {
		out["usage_state"] = "completed"
		out["outputs"] = []map[string]any{
			{
				"kind": mediaType,
				"url":  videoURL,
			},
		}
	} else if status == "completed" {
		out["usage_state"] = "completed"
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
		out["usage_state"] = "failed"
		out["error"] = map[string]any{
			"code":         "media_task_failed",
			"category":     "upstream",
			"message":      "视频生成失败",
			"user_message": friendlyMediaErrorMessage(rawStatus, ""),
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
