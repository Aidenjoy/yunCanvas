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
	if b.points != nil {
		b.points.clearCache()
	}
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

	if sess == nil {
		return nil, errUpstreamAuthExpired
	}
	apiKey := strings.TrimSpace(sess.APIKey)
	if apiKey == "" && strings.TrimSpace(sess.DesktopToken) != "" {
		if err := c.bridge.refreshSessionCookie(ctx); err == nil {
			c.bridge.mu.RLock()
			sess = c.bridge.session
			c.bridge.mu.RUnlock()
			if sess != nil {
				apiKey = strings.TrimSpace(sess.APIKey)
			}
		}
	}
	if apiKey == "" {
		return nil, errNoModelKeys
	}

	items, status, err := fetchWithKey("/v1/modelsinfo/canvas?type=all", apiKey)
	if err == nil {
		return items, nil
	}
	if status == http.StatusUnauthorized {
		log.Printf("[yundashi] catalog fetch /v1/modelsinfo/canvas failed: status=%d err=%v", status, err)
		if strings.TrimSpace(sess.DesktopToken) != "" {
			if refErr := c.bridge.refreshSessionCookie(ctx); refErr == nil {
				c.bridge.mu.RLock()
				refreshed := c.bridge.session
				c.bridge.mu.RUnlock()
				if refreshed != nil && strings.TrimSpace(refreshed.APIKey) != "" {
					sess = refreshed
					items, status, err = fetchWithKey("/v1/modelsinfo/canvas?type=all", strings.TrimSpace(refreshed.APIKey))
					if err == nil {
						return items, nil
					}
				}
			} else {
				log.Printf("[yundashi] catalog 401 session refresh failed: err=%v", redactGatewayText(refErr.Error()))
			}
		}
		if status == http.StatusUnauthorized {
			c.bridge.invalidateExpiredSession(sess)
			return nil, fmt.Errorf("%w: %v", errUpstreamAuthExpired, err)
		}
	}
	// 仅在 404（旧版 utoken 尚未挂载 /v1/modelsinfo/canvas）时降级 /v1/models
	if status == http.StatusNotFound {
		fbItems, _, fbErr := fetchWithKey("/v1/models", apiKey)
		if fbErr != nil {
			return nil, fbErr
		}
		return fbItems, nil
	}
	log.Printf("[yundashi] catalog fetch /v1/modelsinfo/canvas failed: status=%d err=%v", status, err)
	return nil, err
}

func (b *Bridge) apiURL(path string) string {
	return b.utokenURL(path)
}

func productLabel() string {
	if c, ok := Contract(); ok {
		if name := strings.TrimSpace(c.ShortName); name != "" {
			return name
		}
		if name := strings.TrimSpace(c.ProductName); name != "" {
			return name
		}
	}
	return "PLAVO"
}

func loginRequiredMessage() string {
	return fmt.Sprintf("请先登录%s账号", productLabel())
}
