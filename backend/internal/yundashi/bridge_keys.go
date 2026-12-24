package yundashi

import (
	"context"
	"errors"
	"strings"
)

type keyPool struct {
	bridge *Bridge
}

func newKeyPool(b *Bridge) *keyPool {
	return &keyPool{bridge: b}
}

// ResolveKeyForRequest returns the unified utoken sk- API key from the persisted session.
// All text, image, video, proxy, and upload routes share this single key.
func (p *keyPool) ResolveKeyForRequest(_ context.Context, _, _ string, _ bool) (string, error) {
	return p.resolveKey()
}

// ResolveKeyForProxy resolves the unified session API key for transparent proxy requests.
func (p *keyPool) ResolveKeyForProxy(_ context.Context, _, _, _ string, _ bool) (string, error) {
	return p.resolveKey()
}

func (p *keyPool) resolveKey() (string, error) {
	p.bridge.mu.RLock()
	sess := p.bridge.session
	p.bridge.mu.RUnlock()
	if sess == nil {
		return "", errors.New("托管服务未登录，请重新登录后重试")
	}
	key := strings.TrimSpace(sess.APIKey)
	if key == "" {
		return "", errors.New("当前账号未配置可用模型密钥，请退出重新登录或检查账号配置")
	}
	return key, nil
}

func isVideoRequestPath(path string) bool {
	return strings.HasPrefix(path, "/v1/videos") ||
		strings.HasPrefix(path, "/v1/video/generations") ||
		strings.HasPrefix(path, "/api/v1/services/aigc/video-generation/video-synthesis") ||
		strings.HasPrefix(path, "/api/v1/tasks/") ||
		strings.HasPrefix(path, "/api/v3/contents/generations/tasks")
}
