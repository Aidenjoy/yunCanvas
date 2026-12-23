package yundashi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

var (
	errUpstreamAuthExpired = errors.New("登录状态已过期，请重新登录")
	errNoModelKeys         = errors.New("当前账号暂未配置可用模型密钥")
)

func writeAuthExpired(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]any{
		"error": map[string]any{
			"code":    "auth_expired",
			"type":    "authentication_error",
			"message": "登录状态已过期，请重新登录",
		},
	})
}

func (b *Bridge) clearCatalogCache() {
	if b.catalog == nil {
		return
	}
	b.catalog.mu.Lock()
	b.catalog.modelsRaw = nil
	b.catalog.etag = ""
	b.catalog.expiresAt = time.Time{}
	b.catalog.mu.Unlock()
}

func (b *Bridge) invalidateExpiredSession(expected *persistedSession) {
	b.mu.Lock()
	if expected != nil {
		if b.session == nil || (b.session != expected && b.session.BridgeAPIKey != expected.BridgeAPIKey) {
			b.mu.Unlock()
			return
		}
	}
	b.session = nil
	b.mu.Unlock()
	b.clearCatalogCache()
}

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

	keys := collectSessionCatalogKeys(sess)
	if len(keys) == 0 && sess != nil && strings.TrimSpace(sess.DesktopToken) != "" {
		if err := c.bridge.refreshSessionCookie(ctx); err == nil {
			c.bridge.mu.RLock()
			sess = c.bridge.session
			c.bridge.mu.RUnlock()
			keys = collectSessionCatalogKeys(sess)
		}
	}
	if len(keys) == 0 {
		if sess == nil {
			return nil, errUpstreamAuthExpired
		}
		return nil, errNoModelKeys
	}

	var merged []rawCatalogModel
	seenID := make(map[string]struct{})
	succeededCount := 0
	saw404 := false
	saw401 := false
	var lastErr error
	runKeys := func(candidateKeys []string) {
		for _, k := range candidateKeys {
			items, status, err := fetchWithKey("/v1/modelsinfo/canvas?type=all", k)
			if err != nil {
				if status == http.StatusNotFound {
					saw404 = true
				} else {
					if status == http.StatusUnauthorized {
						saw401 = true
					}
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
	}
	runKeys(keys)
	if succeededCount == 0 && saw401 && sess != nil && strings.TrimSpace(sess.DesktopToken) != "" {
		if err := c.bridge.refreshSessionCookie(ctx); err == nil {
			c.bridge.mu.RLock()
			sess = c.bridge.session
			c.bridge.mu.RUnlock()
			if refreshedKeys := collectSessionCatalogKeys(sess); len(refreshedKeys) > 0 {
				runKeys(refreshedKeys)
			}
		} else {
			log.Printf("[yundashi] catalog 401 session refresh failed: err=%v", redactGatewayText(err.Error()))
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
	if succeededCount == 0 && saw401 {
		c.bridge.invalidateExpiredSession(sess)
		return nil, fmt.Errorf("%w: %v", errUpstreamAuthExpired, lastErr)
	}
	return nil, lastErr
}

func collectSessionCatalogKeys(sess *persistedSession) []string {
	if sess == nil {
		return nil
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
	appendKey(sess.LanguageAPIKey)
	appendKey(sess.ImageAPIKey)
	appendKey(sess.VideoAPIKey)
	for _, vk := range sess.effectiveVideoKeys() {
		appendKey(vk.APIKey)
	}
	return keys
}

func (b *Bridge) apiURL(path string) string {
	return b.utokenURL(path)
}

func productLabel() string {
	return "云大师"
}

func loginRequiredMessage() string {
	return "请先登录云大师账号"
}
