package yundashi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	mediaTaskBindingsFileName = "media-task-bindings.json"
	maxMediaTaskBindings      = 500
)

type mediaTaskBinding struct {
	TaskRef        string `json:"task_ref"`
	UpstreamTaskID string `json:"upstream_task_id"`
	MediaType      string `json:"media_type"`
	CreatedAt      int64  `json:"created_at"`
}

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

func (b *Bridge) saveMediaTaskBinding(taskRef, upstreamTaskID, mediaType string) error {
	taskRef = strings.TrimSpace(taskRef)
	upstreamTaskID = strings.TrimSpace(upstreamTaskID)
	if taskRef == "" || upstreamTaskID == "" {
		return nil
	}
	b.mediaTaskMu.Lock()
	if b.mediaTasks == nil {
		b.mediaTasks = make(map[string]mediaTaskBinding)
	}
	b.mediaTasks[taskRef] = mediaTaskBinding{
		TaskRef:        taskRef,
		UpstreamTaskID: upstreamTaskID,
		MediaType:      mediaType,
		CreatedAt:      time.Now().UnixNano(),
	}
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
	list := make([]mediaTaskBinding, 0, len(b.mediaTasks))
	for _, v := range b.mediaTasks {
		list = append(list, v)
	}
	b.mediaTaskMu.Unlock()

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

func (b *Bridge) lookupMediaTaskBinding(taskRef string) (mediaTaskBinding, bool) {
	b.mediaTaskMu.RLock()
	defer b.mediaTaskMu.RUnlock()
	if b.mediaTasks == nil {
		return mediaTaskBinding{}, false
	}
	binding, ok := b.mediaTasks[strings.TrimSpace(taskRef)]
	return binding, ok
}

func normalizeMediaTaskStatus(raw, mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "succeeded":
		return "completed"
	case "failed", "canceled", "cancelled", "error":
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

func (b *Bridge) handleMediaTaskSubmit(w http.ResponseWriter, r *http.Request) {
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
		return
	}
	var req struct {
		TaskRef   string `json:"task_ref"`
		MediaType string `json:"media_type"`
		Model     string `json:"model"`
		Input     struct {
			Prompt     string `json:"prompt"`
			References []struct {
				Kind string `json:"kind"`
				URL  string `json:"url"`
			} `json:"references"`
		} `json:"input"`
		Options map[string]any `json:"options"`
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	targetPath := "/v1/images/generations"
	upstreamBody := map[string]any{
		"model":  req.Model,
		"prompt": req.Input.Prompt,
	}
	for k, v := range req.Options {
		upstreamBody[k] = v
	}
	if len(req.Input.References) > 0 {
		var imgs []string
		for _, ref := range req.Input.References {
			if strings.TrimSpace(ref.URL) != "" {
				imgs = append(imgs, ref.URL)
			}
		}
		if len(imgs) > 0 {
			upstreamBody["image"] = imgs[0]
			if len(imgs) > 1 {
				upstreamBody["images"] = imgs
			}
		}
	}
	if req.MediaType == "video" {
		targetPath = "/v1/videos"
		if sec, ok := upstreamBody["seconds"]; ok {
			if normalized, converted := normalizeDecimalString(sec); converted {
				upstreamBody["seconds"] = normalized
			}
		}
		if sz, ok := upstreamBody["size"]; ok {
			if normalized, converted := normalizeDecimalString(sz); converted {
				upstreamBody["size"] = normalized
			}
		}
	}

	encoded, _ := json.Marshal(upstreamBody)
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, b.utokenURL(targetPath), bytes.NewReader(encoded))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	if b.keys != nil {
		if key, err := b.keys.ResolveKeyForRequest(r.Context(), targetPath, req.Model, false); err == nil && key != "" {
			upReq.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := b.tokenHTTPClient().Do(upReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 400 {
		if resp.StatusCode >= 500 && isUpstreamRequestValidationFailure(respBytes) {
			code, msg := extractUpstreamErrorFields(respBytes)
			if code == "" {
				code = "upstream_invalid_request"
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": map[string]any{
					"code":         code,
					"category":     "upstream",
					"message":      msg,
					"user_message": msg,
				},
			})
			return
		}
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(respBytes)
		return
	}

	// Wrap synchronous/async upstream response into managed-media-v1 MediaTask envelope.
	var parsed map[string]any
	_ = json.Unmarshal(respBytes, &parsed)
	taskID := req.TaskRef
	if id, _ := parsed["id"].(string); strings.TrimSpace(id) != "" {
		taskID = strings.TrimSpace(id)
	} else if id, _ := parsed["task_id"].(string); strings.TrimSpace(id) != "" {
		taskID = strings.TrimSpace(id)
	}
	rawStatus, _ := parsed["status"].(string)
	status := normalizeMediaTaskStatus(rawStatus, req.MediaType)
	if req.MediaType == "video" && taskID != "" && taskID != req.TaskRef {
		_ = b.saveMediaTaskBinding(req.TaskRef, taskID, req.MediaType)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task_ref":   req.TaskRef,
		"task_id":    taskID,
		"id":         taskID,
		"media_type": req.MediaType,
		"status":     status,
		"result":     parsed,
	})
}

func isUpstreamRequestValidationFailure(body []byte) bool {
	lower := strings.ToLower(string(body))
	for _, marker := range []string{
		"convert_to_",
		"_request_failed",
		"duration must be",
		"invalid_",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func extractUpstreamErrorFields(body []byte) (string, string) {
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) == nil {
		if errObj, ok := parsed["error"].(map[string]any); ok && errObj != nil {
			code, _ := errObj["code"].(string)
			msg, _ := errObj["message"].(string)
			if strings.TrimSpace(msg) != "" {
				return strings.TrimSpace(code), strings.TrimSpace(msg)
			}
		}
		code, _ := parsed["code"].(string)
		msg, _ := parsed["message"].(string)
		if strings.TrimSpace(msg) != "" {
			return strings.TrimSpace(code), strings.TrimSpace(msg)
		}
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
	if u, _ := parsed["url"].(string); strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u)
	}
	if u, _ := parsed["video_url"].(string); strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u)
	}
	return ""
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

	targetPath := "/v1/videos/" + url.PathEscape(binding.UpstreamTaskID)
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, b.utokenURL(targetPath), nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if b.keys != nil {
		if key, err := b.keys.ResolveKeyForRequest(r.Context(), "/v1/videos/", "", false); err == nil && key != "" {
			upReq.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := b.tokenHTTPClient().Do(upReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 400 {
		if resp.StatusCode >= 500 && isUpstreamRequestValidationFailure(respBytes) {
			code, msg := extractUpstreamErrorFields(respBytes)
			if code == "" {
				code = "upstream_invalid_request"
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": map[string]any{
					"code":         code,
					"category":     "upstream",
					"message":      msg,
					"user_message": msg,
				},
			})
			return
		}
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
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

	rawStatus, _ := parsed["status"].(string)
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
		out["error"] = map[string]any{
			"code":     code,
			"category": "upstream",
			"message":  msg,
			"task_id":  binding.UpstreamTaskID,
		}
	} else if status == "failed" {
		out["error"] = map[string]any{
			"code":     "media_task_failed",
			"category": "upstream",
			"message":  "视频生成失败",
			"task_id":  binding.UpstreamTaskID,
		}
	}
	writeJSON(w, http.StatusOK, out)
}
