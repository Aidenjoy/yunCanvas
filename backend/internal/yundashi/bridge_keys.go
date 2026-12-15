package yundashi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

type keyPool struct {
	bridge *Bridge
	mu     sync.RWMutex
	cache  map[string]string
}

func newKeyPool(b *Bridge) *keyPool {
	return &keyPool{
		bridge: b,
		cache:  make(map[string]string),
	}
}

func (p *keyPool) clear() {
	p.mu.Lock()
	p.cache = make(map[string]string)
	p.mu.Unlock()
}

// ResolveKeyForRequest returns the real utoken sk- API key for the given route, model, and 4K flag.
func (p *keyPool) ResolveKeyForRequest(ctx context.Context, path, modelName string, is4K bool) (string, error) {
	p.bridge.mu.RLock()
	sess := p.bridge.session
	p.bridge.mu.RUnlock()
	if sess == nil {
		return "", errors.New("not authenticated")
	}

	if isTextRoute(path) && sess.LanguageAPIKey != "" {
		return sess.LanguageAPIKey, nil
	}

	keyType, videoModel, video4K, name := classifyKeySpec(path, modelName, is4K)
	cacheKey := fmt.Sprintf("%s|%s|%v", keyType, videoModel, video4K)

	p.mu.RLock()
	if cached, ok := p.cache[cacheKey]; ok && cached != "" {
		p.mu.RUnlock()
		return cached, nil
	}
	p.mu.RUnlock()

	val, err := p.bridge.sf.Do("key:"+cacheKey, func() (any, error) {
		p.mu.RLock()
		if cached, ok := p.cache[cacheKey]; ok && cached != "" {
			p.mu.RUnlock()
			return cached, nil
		}
		p.mu.RUnlock()

		resolved, err := p.findOrCreateKey(ctx, name, keyType, videoModel, video4K, sess.Group)
		if err != nil {
			return "", err
		}
		p.mu.Lock()
		p.cache[cacheKey] = resolved
		p.mu.Unlock()
		return resolved, nil
	})
	if err != nil {
		return "", err
	}
	return val.(string), nil
}

func isTextRoute(path string) bool {
	return strings.HasPrefix(path, "/v1/chat/completions") ||
		strings.HasPrefix(path, "/v1/responses") ||
		strings.HasPrefix(path, "/v1/messages")
}

func isVideoRequestPath(path string) bool {
	return strings.HasPrefix(path, "/v1/videos") ||
		strings.HasPrefix(path, "/v1/video/generations") ||
		strings.HasPrefix(path, "/api/v1/services/aigc/video-generation/video-synthesis") ||
		strings.HasPrefix(path, "/api/v1/tasks/") ||
		strings.HasPrefix(path, "/api/v3/contents/generations/tasks")
}

func classifyKeySpec(path, modelName string, is4K bool) (keyType, videoModel string, video4K bool, name string) {
	if strings.HasPrefix(path, "/v1/images/") {
		return "image", "", false, "yuncanvas-auto-image"
	}
	if isVideoRequestPath(path) && modelName != "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%v", modelName, is4K)))
		return "video", modelName, is4K, "yuncanvas-auto-vid-" + hex.EncodeToString(sum[:6])
	}
	return "", "", false, "yuncanvas-auto-general"
}

func (p *keyPool) findOrCreateKey(ctx context.Context, name, keyType, videoModel string, video4K bool, group string) (string, error) {
	id, err := p.findTokenIDByName(ctx, name)
	if err != nil {
		return "", err
	}
	if id == 0 {
		id, err = p.createToken(ctx, name, keyType, videoModel, video4K, group)
		if err != nil {
			return "", err
		}
	}
	return p.fetchPlaintextKey(ctx, id)
}

func (p *keyPool) findTokenIDByName(ctx context.Context, name string) (int, error) {
	resp, err := p.bridge.doUserAuthRequest(ctx, http.MethodGet, "/api/token/?p=1&page_size=100", "", nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GET /api/token/ returned %d", resp.StatusCode)
	}
	var body struct {
		Success bool `json:"success"`
		Data    struct {
			Items []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, err
	}
	for _, item := range body.Data.Items {
		if item.Name == name && item.ID > 0 {
			return item.ID, nil
		}
	}
	return 0, nil
}

func (p *keyPool) createToken(ctx context.Context, name, keyType, videoModel string, video4K bool, group string) (int, error) {
	payload := map[string]any{
		"name":            name,
		"expired_time":    -1,
		"unlimited_quota": true,
		"group":           group,
		"key_type":        keyType,
	}
	if keyType == "video" {
		payload["video_model"] = videoModel
		payload["video_4k"] = video4K
	}
	raw, _ := json.Marshal(payload)
	resp, err := p.bridge.doUserAuthRequest(ctx, http.MethodPost, "/api/token/", "application/json", raw)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("POST /api/token/ returned %d", resp.StatusCode)
	}
	var body struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, err
	}
	if !body.Success || body.Data.ID <= 0 {
		return 0, fmt.Errorf("create token failed: %s", body.Message)
	}
	return body.Data.ID, nil
}

func (p *keyPool) fetchPlaintextKey(ctx context.Context, id int) (string, error) {
	resp, err := p.bridge.doUserAuthRequest(ctx, http.MethodPost, fmt.Sprintf("/api/token/%d/key", id), "application/json", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("POST /api/token/%d/key returned %d", id, resp.StatusCode)
	}
	var body struct {
		Success bool `json:"success"`
		Data    struct {
			Key string `json:"key"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	if !body.Success || body.Data.Key == "" {
		return "", errors.New("empty plaintext key returned")
	}
	return body.Data.Key, nil
}
