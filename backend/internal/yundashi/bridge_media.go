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
	"sort"
	"strings"
	"sync"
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
	// mediaSubmitUnconfirmedTTL 是「提交未确认」记录的寿命：24 小时内后台恢复
	// 按同一 task_ref 追问都应拿到同一句结论，而不是过一会儿又变成 404。
	mediaSubmitUnconfirmedTTL = 24 * time.Hour
	maxMediaSubmitUnconfirmed = 256
	// mediaQueryFaultThreshold 是轮询阶段连续可重试异常的容忍次数：
	// 偶发 5xx/429 不能单次误杀，连续超过阈值才收敛为失败，避免无限 2.5s 轮询。
	mediaQueryFaultThreshold = 8
)

var errUnsupportedMediaType = errors.New("当前托管模式暂不支持该媒体类型")

// errLocalKeyUnavailable 表示本地没能拿到可用的上游 Key。此时绝不能发出无
// Authorization 的请求：上游会回 401，而 401 在查询阶段（以及提交缓存里）会被
// 当成确定性失败，把一次瞬时鉴权抖动烧成永久的任务失败。
var errLocalKeyUnavailable = errors.New("local upstream key unavailable")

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
		writeRawJSON(w, http.StatusBadRequest, mediaRetryableResult(http.StatusBadRequest,
			"invalid_request_body", "client", "invalid request body", "提交请求体读取失败").Body)
		return
	}
	var req mediaSubmitRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeRawJSON(w, http.StatusBadRequest, mediaRetryableResult(http.StatusBadRequest,
			"invalid_json", "client", "invalid json", "提交请求格式无效").Body)
		return
	}
	req.TaskRef = strings.TrimSpace(req.TaskRef)
	if req.TaskRef == "" {
		writeRawJSON(w, http.StatusBadRequest, mediaRetryableResult(http.StatusBadRequest,
			"missing_task_ref", "client", "缺少 task_ref，无法保证同一次提交只扣费一次",
			"缺少任务编号，本次提交已取消").Body)
		return
	}

	// 桌面端在超时后会按同一个 task_ref 重发，命中缓存就不再向上游提交。
	if cached, ok := b.lookupMediaResult(req.TaskRef, false); ok {
		writeRawJSON(w, cached.StatusCode, cached.Body)
		return
	}
	// 上一次提交可能已经打到上游、只是响应丢了（未确认）：再发一次就是重复生成、
	// 重复扣费。这里直接回放「结果未确认」终态，让桌面端停止重投。
	if unconfirmed, ok := b.lookupMediaSubmitUnconfirmed(req.TaskRef); ok {
		writeRawJSON(w, unconfirmed.StatusCode, unconfirmed.Body)
		return
	}

	value, err := b.sf.Do("media-submit:"+req.TaskRef, func() (any, error) {
		if cached, ok := b.lookupMediaResult(req.TaskRef, false); ok {
			return cached, nil
		}
		if unconfirmed, ok := b.lookupMediaSubmitUnconfirmed(req.TaskRef); ok {
			return unconfirmed, nil
		}
		return b.submitMediaTask(r.Context(), req)
	})
	if err != nil {
		res := mediaSubmitBridgeFailureResult(req, err)
		if errors.Is(err, errLocalKeyUnavailable) {
			res = b.rememberMediaSubmitRejection(req.TaskRef, res)
		}
		writeRawJSON(w, res.StatusCode, res.Body)
		return
	}
	result, _ := value.(mediaResult)
	if result.StatusCode == 0 {
		writeRawJSON(w, http.StatusServiceUnavailable, mediaRetryableResult(http.StatusServiceUnavailable,
			"media_submit_unavailable", "upstream", "媒体提交未返回结果", "").Body)
		return
	}
	writeRawJSON(w, result.StatusCode, result.Body)
}

func (b *Bridge) submitMediaTask(ctx context.Context, req mediaSubmitRequest) (mediaResult, error) {
	if strings.EqualFold(strings.TrimSpace(req.MediaType), "video") && isSeedanceVideoModel(req.Model) {
		refs := make([]mediaSubmitReference, len(req.Input.References))
		copy(refs, req.Input.References)
		for i := range refs {
			if uri := b.ResolveActiveArkAssetURI(req.Model, refs[i].URL); uri != "" {
				refs[i].URL = uri
			}
		}
		req.Input.References = refs
	}
	spec, validationErr := buildMediaUpstreamSpec(req)
	if validationErr != nil {
		return jsonMediaResult(http.StatusBadRequest, "invalid_request_parameters", "client", validationErr.Error()), nil
	}
	targetPath, upstreamBody, is4K := spec.TargetPath, spec.Body, spec.Is4K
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
	for k, v := range spec.ExtraHeaders {
		upReq.Header.Set(k, v)
	}
	// 把 task_ref 作为幂等键透传：utoken 侧按它识别「同一次提交的重发」，避免
	// 桥在断连后重投时被上游当成两次独立请求重复生成。注意 utoken 的幂等中间件
	// 只接受 UUID，这里要求桌面端生成的 task_ref 保持 UUID 形态。
	upReq.Header.Set("Idempotency-Key", req.TaskRef)
	if b.keys != nil {
		key, keyErr := b.keys.ResolveKeyForRequest(ctx, targetPath, req.Model, is4K)
		if keyErr != nil {
			log.Printf("[yundashi] media submit key unavailable: model=%s task_ref=%s err=%v", req.Model, req.TaskRef, keyErr)
			return mediaResult{}, wrapLocalKeyUnavailable(keyErr)
		}
		if strings.TrimSpace(key) == "" {
			log.Printf("[yundashi] media submit key empty: model=%s task_ref=%s", req.Model, req.TaskRef)
			return mediaResult{}, errLocalKeyUnavailable
		}
		upReq.Header.Set("Authorization", "Bearer "+key)
	}
	// 视频提交也走 240s 的媒体客户端：异步受理本身很快，但上游排队/网关抖动时
	// 30s 的会话超时会在上游已经建单后掐断连接，留下一个永远查不到的编号。
	httpClient := b.mediaHTTPClient()
	resp, err := httpClient.Do(upReq)
	if err != nil {
		// 超时/连接中断时请求可能已经到达上游，只是响应丢了；没有 binding 就
		// 必须留下「提交未确认」记录，否则后续查询只能一直 404。
		b.rememberMediaSubmitUnconfirmed(req.TaskRef, req.MediaType, 0)
		return mediaResult{}, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))

	if resp.StatusCode >= 400 {
		return b.mediaSubmitFailure(req, resp, respBytes), nil
	}
	b.clearMediaQueryOnlyFailure(req.TaskRef)

	// Wrap synchronous/async upstream response into managed-media-v1 MediaTask envelope.
	var parsed map[string]any
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		if req.MediaType != "video" {
			return jsonMediaResult(http.StatusBadRequest, "invalid_upstream_response", "upstream", "上游返回了无效的生图响应"), nil
		}
	}
	// upstreamID 只取上游真正给出的任务号；缺省填 task_ref 只是为了让响应里始终有
	// 一个编号，不能当成可用 binding（按它查询只会 404）。
	upstreamID := ""
	if id, _ := parsed["id"].(string); strings.TrimSpace(id) != "" {
		upstreamID = strings.TrimSpace(id)
	} else if id, _ := parsed["task_id"].(string); strings.TrimSpace(id) != "" {
		upstreamID = strings.TrimSpace(id)
	} else if output, ok := parsed["output"].(map[string]any); ok {
		if id, _ := output["task_id"].(string); strings.TrimSpace(id) != "" {
			upstreamID = strings.TrimSpace(id)
		}
	}
	taskID := upstreamID
	if taskID == "" {
		taskID = req.TaskRef
	}
	rawStatus := extractVideoStatus(parsed)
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

	if upstreamID != "" {
		// wan3 提交时分辨率已被归一成 480P/720P/1080P，绑定必须存归一后的档位，
		// 否则查询会按原始 "4k" 去选 4K Key，与提交时实际使用的 Key 不一致。
		bindingResolution := mediaStringOption(req.Options, "resolution")
		if isWan3VideoModel(req.Model) {
			bindingResolution = normalizeWan3ResolutionTier(req.Options)
		}
		binding := mediaTaskBinding{
			TaskRef:        req.TaskRef,
			UpstreamTaskID: upstreamID,
			MediaType:      req.MediaType,
			QueryPrefix:    spec.QueryPrefix,
			Model:          req.Model,
			Resolution:     bindingResolution,
		}
		_ = b.saveMediaTaskBinding(binding)
		b.clearMediaSubmitUnconfirmed(req.TaskRef)
	} else {
		// 上游回了 2xx 却没给任务号（或回包根本不是 JSON）：受理结论不可知，
		// 按原编号追问只能 404，必须记成「未确认」让查询立刻收敛。
		b.rememberMediaSubmitUnconfirmedDetail(req.TaskRef, req.MediaType,
			"上游已返回受理响应但未提供任务编号，结果尚未确认")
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
		// 这是一条确定的结论，之前留下的「未确认」标记必须让位，否则用户充值或
		// 重新登录后按原编号查询还会读到旧的未知结论。
		b.clearMediaSubmitUnconfirmed(req.TaskRef)
		return b.rememberMediaSubmitRejection(req.TaskRef, jsonMediaResult(resp.StatusCode, code, mediaErrorCategory(resp.StatusCode), message))
	case http.StatusTooManyRequests:
		if explicit {
			if code == "" {
				code = "rate_limit_rejected"
			}
			b.clearMediaSubmitUnconfirmed(req.TaskRef)
			return b.rememberMediaSubmitRejection(req.TaskRef, jsonMediaResult(http.StatusBadRequest, code, mediaErrorCategory(resp.StatusCode), message))
		}
		// 没有 JSON 信封的 429（网关限流页）无法判断请求是否被受理，按未确认处理：
		// 原样回 429 会让桌面端继续轮询，而查询侧没有 binding 只能一路 404。
		b.rememberMediaSubmitUnconfirmed(req.TaskRef, req.MediaType, resp.StatusCode)
		return mediaRetryableResult(http.StatusTooManyRequests, "rate_limited", "quota",
			"上游限流，提交结果尚未确认", "上游限流，提交结果尚未确认，请勿立即重试以免重复生成")
	case http.StatusNotFound:
		userMessage := "当前模型或上游接口不可用，请检查模型名称与渠道配置"
		if strings.TrimSpace(code) == "" || strings.EqualFold(strings.TrimSpace(code), "media_task_not_found") {
			code = "upstream_model_or_endpoint_not_found"
		}
		b.clearMediaSubmitUnconfirmed(req.TaskRef)
		b.storeMediaQueryOnlyFailure(req.TaskRef, mediaQueryTerminalFailedResult(req.TaskRef, req.MediaType, code, "upstream", userMessage))
		return jsonMediaResult(http.StatusBadRequest, code, "upstream", userMessage)
	}
	if resp.StatusCode >= 500 && isUpstreamRequestValidationFailure(body) {
		upstreamCode, upstreamMessage := extractUpstreamErrorFields(body)
		if upstreamCode == "" {
			upstreamCode = "upstream_invalid_request"
		}
		b.clearMediaSubmitUnconfirmed(req.TaskRef)
		return b.rememberMediaSubmitRejection(req.TaskRef, jsonMediaResult(http.StatusBadRequest, upstreamCode, "upstream", upstreamMessage))
	}
	// 504/502 这类网关错误不是「拒单」：上游可能已经受理，只是响应没回来。
	// 单独记未确认，查询时收敛为 submission_unknown，绝不写进 4xx 拒单缓存。
	if resp.StatusCode >= 500 {
		upstreamCode, upstreamMessage := extractUpstreamErrorFields(body)
		b.rememberMediaSubmitUnconfirmedWithError(req.TaskRef, req.MediaType, resp.StatusCode, upstreamCode, upstreamMessage)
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

// isCacheableMediaSubmitRejection 只缓存「请求内容本身不成立」的确定性拒单。
//
// 401/402/403 被刻意排除：它们描述的是提交那一刻的鉴权与余额状态（会话过期、
// 没有模型权限、余额暂时不足），用户充值或重新登录后同一个 task_ref 应当能
// 真正重发；缓存 30 分钟会让补交一直回放旧 401/402，被 Layer 2 判成「无法取回」。
func isCacheableMediaSubmitRejection(status int) bool {
	switch status {
	case http.StatusBadRequest,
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

// isUpstreamRequestValidationFailure 判断 5xx 是不是其实由请求参数引起的。
// 只对合法的 JSON 错误信封做识别：ALB/nginx 的 HTML 错误页里常常带 invalid_
// 之类的词，按子串命中会把 504 误降级成 400（确定性拒绝），让桌面端直接放弃
// 一个可能仍在生成的任务。
func isUpstreamRequestValidationFailure(body []byte) bool {
	if _, _, ok := parseUpstreamErrorEnvelope(body); !ok {
		return false
	}
	lower := strings.ToLower(string(body))
	for _, marker := range []string{
		"convert_to_",
		"_request_failed",
		"duration must be",
		"invalid_",
		"model_not_found",
		"get_channel_failed",
		"invalid_api_key",
		"permission_denied",
		"channel_not_found",
		"model_not_allowed",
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
	case strings.Contains(combined, "get_channel_failed") ||
		strings.Contains(combined, "channel_not_found") ||
		strings.Contains(combined, "无可用渠道") ||
		strings.Contains(combined, "no available channel"):
		return "当前模型暂无可用上游渠道，请稍后重试或联系管理员"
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
		key, keyErr := b.keys.ResolveKeyForRequest(r.Context(), prefix, model, is4K)
		if keyErr != nil {
			// 拿不到 Key 时绝不发无鉴权请求：上游的 401 会被误判成任务结论。
			return 0, nil, nil, wrapLocalKeyUnavailable(keyErr)
		}
		if strings.TrimSpace(key) == "" {
			return 0, nil, nil, fmt.Errorf("%w: 查询密钥为空", errLocalKeyUnavailable)
		}
		upReq.Header.Set("Authorization", "Bearer "+key)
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

// mediaQueryFaultResult 处理查询阶段的可重试异常（传输错误、200 非 JSON、
// completed 却没有结果地址）。连续达到阈值后收敛为「结论未知」：用
// 200 + failed + media_result_unknown 让桌面端立刻结束 2.5s 轮询，同时保留
// 「可能仍在生成」的语义，不诱导用户重新提交。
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
		out["outputs"] = []map[string]any{
			{
				"kind": mediaType,
				"url":  videoURL,
			},
		}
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
