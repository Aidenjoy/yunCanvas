package yundashi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
)

type rawCatalogModel struct {
	ID              string   `json:"id"`
	Object          string   `json:"object"`
	Created         int64    `json:"created"`
	OwnedBy         string   `json:"owned_by"`
	Type            string   `json:"type"`
	InputModalities []string `json:"input_modalities"`
}

func (c *catalogCache) fetchCatalogModels(ctx context.Context, sess *persistedSession) ([]rawCatalogModel, error) {
	fetchWithKey := func(path, apiKey string) ([]rawCatalogModel, int, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.bridge.apiURL(path), nil)
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
		resp, err := c.bridge.tokenHTTPClient().Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, resp.StatusCode, fmt.Errorf("GET %s returned %d", strings.Split(path, "?")[0], resp.StatusCode)
		}
		var body struct {
			Data []rawCatalogModel `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return nil, resp.StatusCode, err
		}
		return body.Data, resp.StatusCode, nil
	}

	keys := make([]string, 0, 6)
	seenKey := make(map[string]struct{}, 6)
	appendKey := func(raw string) {
		k := strings.TrimSpace(raw)
		if k == "" {
			return
		}
		if _, ok := seenKey[k]; ok {
			return
		}
		seenKey[k] = struct{}{}
		keys = append(keys, k)
	}
	if sess != nil {
		appendKey(sess.LanguageAPIKey)
		appendKey(sess.ImageAPIKey)
		appendKey(sess.VideoAPIKey)
		for _, vk := range sess.effectiveVideoKeys() {
			appendKey(vk.APIKey)
		}
	}
	if len(keys) == 0 {
		keys = append(keys, "")
	}

	var merged []rawCatalogModel
	seenID := make(map[string]struct{})
	succeededCount := 0
	saw404 := false
	var lastErr error
	for _, k := range keys {
		items, status, err := fetchWithKey("/v1/modelsinfo/canvas?type=all", k)
		if err != nil {
			if status == http.StatusNotFound {
				saw404 = true
			} else {
				log.Printf("[yundashi] catalog fetch /v1/modelsinfo/canvas failed: status=%d err=%v", status, err)
			}
			lastErr = err
			continue
		}
		succeededCount++
		for _, item := range items {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				continue
			}
			if _, ok := seenID[id]; ok {
				continue
			}
			seenID[id] = struct{}{}
			merged = append(merged, item)
		}
	}
	if succeededCount > 0 {
		return merged, nil
	}
	// 仅在 404（旧版 utoken 尚未挂载 /v1/modelsinfo/canvas）时降级 /v1/models；
	// 5xx/401/403 不回退，避免 /v1/models 暴露无对应 Key 权限、实际调不通的模型。
	if saw404 {
		langKey := ""
		if sess != nil {
			langKey = strings.TrimSpace(sess.LanguageAPIKey)
		}
		items, _, fbErr := fetchWithKey("/v1/models", langKey)
		if fbErr != nil {
			return nil, fbErr
		}
		return items, nil
	}
	return nil, lastErr
}
