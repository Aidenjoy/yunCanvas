package yundashi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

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
	}

	encoded, _ := json.Marshal(upstreamBody)
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, b.utokenURL(targetPath), bytes.NewReader(encoded))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	if key, err := b.keys.ResolveKeyForRequest(r.Context(), targetPath, req.Model, false); err == nil && key != "" {
		upReq.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := b.tokenHTTPClient().Do(upReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 400 {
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
		taskID = id
	}
	status := "succeeded"
	if s, _ := parsed["status"].(string); strings.TrimSpace(s) != "" {
		status = s
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task_ref":   req.TaskRef,
		"id":         taskID,
		"media_type": req.MediaType,
		"status":     status,
		"result":     parsed,
	})
}

func (b *Bridge) handleMediaTaskQuery(w http.ResponseWriter, r *http.Request) {
	taskRef := strings.TrimSpace(r.PathValue("task_ref"))
	if taskRef == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing task_ref"})
		return
	}
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, b.utokenURL("/v1/tasks/"+taskRef), nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if key, err := b.keys.ResolveKeyForRequest(r.Context(), "/v1/tasks/", "", false); err == nil && key != "" {
		upReq.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := b.tokenHTTPClient().Do(upReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
