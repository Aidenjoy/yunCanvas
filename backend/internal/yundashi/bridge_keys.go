package yundashi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type keyPool struct {
	bridge *Bridge
}

func newKeyPool(b *Bridge) *keyPool {
	return &keyPool{bridge: b}
}

// ResolveKeyForRequest returns the real utoken sk- API key from the persisted session
// for the given route, model, and 4K flag. It never falls back to /api/token/*.
func (p *keyPool) ResolveKeyForRequest(_ context.Context, path, modelName string, is4K bool) (string, error) {
	return p.resolveKey(path, modelName, is4K, false)
}

// ResolveKeyForProxy resolves the session key for transparent proxy requests.
// Bodyless video requests (GET/HEAD/DELETE) without a model parameter are allowed
// when VideoAPIKey is configured; explicit ?model= is still whitelist-checked.
func (p *keyPool) ResolveKeyForProxy(_ context.Context, method, path, modelName string, is4K bool) (string, error) {
	allowEmptyVideoModel := method == http.MethodGet || method == http.MethodHead || method == http.MethodDelete
	return p.resolveKey(path, modelName, is4K, allowEmptyVideoModel)
}

func (p *keyPool) resolveKey(path, modelName string, is4K, allowEmptyVideoModel bool) (string, error) {
	p.bridge.mu.RLock()
	sess := p.bridge.session
	p.bridge.mu.RUnlock()
	if sess == nil {
		return "", errors.New("托管服务未登录，请重新登录后重试")
	}

	if isTextRoute(path) {
		key := strings.TrimSpace(sess.LanguageAPIKey)
		if key == "" {
			return "", errors.New("当前账号未配置语言模型密钥，请退出重新登录或检查账号配置")
		}
		return key, nil
	}

	if strings.HasPrefix(path, "/v1/images/") {
		key := strings.TrimSpace(sess.ImageAPIKey)
		if key == "" {
			return "", errors.New("当前账号未配置图片密钥，请退出重新登录或检查账号图片密钥配置")
		}
		return key, nil
	}

	if isVideoRequestPath(path) {
		videoKeys := sess.effectiveVideoKeys()
		if len(videoKeys) == 0 {
			return "", errors.New("当前账号未配置视频密钥，请退出重新登录或检查账号视频密钥配置")
		}
		reqModel := strings.TrimSpace(modelName)
		if reqModel == "" {
			if !allowEmptyVideoModel {
				return "", errors.New("视频请求缺少模型参数，无法校验账号视频权限")
			}
			if is4K {
				for _, vk := range videoKeys {
					if vk.Video4K {
						return vk.APIKey, nil
					}
				}
				return "", errors.New("当前账号未开通 4K 视频权限，请切换为非 4K 分辨率")
			}
			for _, vk := range videoKeys {
				if !vk.Video4K {
					return vk.APIKey, nil
				}
			}
			return videoKeys[0].APIKey, nil
		}

		var matches []DesktopVideoKey
		for _, vk := range videoKeys {
			if vk.Model != "" && strings.EqualFold(vk.Model, reqModel) {
				matches = append(matches, vk)
			}
		}
		if len(matches) == 0 {
			if len(videoKeys) == 1 && videoKeys[0].Model != "" {
				return "", fmt.Errorf("当前账号仅开通视频模型 %s，暂不支持 %s", videoKeys[0].Model, reqModel)
			}
			return "", fmt.Errorf("当前账号未开通视频模型 %s，请检查账号配置", reqModel)
		}
		if is4K {
			for _, vk := range matches {
				if vk.Video4K {
					return vk.APIKey, nil
				}
			}
			return "", errors.New("当前账号未开通 4K 视频权限，请切换为非 4K 分辨率")
		}
		for _, vk := range matches {
			if !vk.Video4K {
				return vk.APIKey, nil
			}
		}
		return matches[0].APIKey, nil
	}

	key := strings.TrimSpace(sess.LanguageAPIKey)
	if key == "" {
		return "", errors.New("当前账号未配置通用密钥，请退出重新登录或检查账号配置")
	}
	return key, nil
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
