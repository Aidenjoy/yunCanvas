package yundashi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (b *Bridge) registerSkillHubRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/catalog", b.handleSkillHubCatalog)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}", b.handleSkillHubDetail)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases", b.handleSkillHubReleases)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}", b.handleSkillHubReleaseDetail)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}/skill-md", b.handleSkillHubSkillMD)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}/files", b.handleSkillHubFiles)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}/archive", b.handleSkillHubArchive)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/updates", b.handleSkillHubUpdates)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/compatibility", b.handleSkillHubCompatibility)
}

func (b *Bridge) skillHubURL(path string) string {
	return b.contract.EffectiveSkillHubBaseURL() + "/api/v2/canvas-skills" + path
}

func (b *Bridge) skillHubAuthToken() string {
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil {
		return ""
	}
	if tok := strings.TrimSpace(sess.DesktopToken); tok != "" {
		return tok
	}
	return strings.TrimSpace(sess.LanguageAPIKey)
}

func (b *Bridge) doSkillHubRequest(ctx context.Context, method, path string) (*http.Response, error) {
	doOnce := func(token string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, b.skillHubURL(path), nil)
		if err != nil {
			return nil, err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return b.tokenHTTPClient().Do(req)
	}

	resp, err := doOnce(b.skillHubAuthToken())
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		b.mu.RLock()
		hasDesktopToken := b.session != nil && strings.TrimSpace(b.session.DesktopToken) != ""
		b.mu.RUnlock()
		if hasDesktopToken {
			if refreshErr := b.refreshSessionCookie(ctx); refreshErr == nil {
				_ = resp.Body.Close()
				return doOnce(b.skillHubAuthToken())
			}
		}
	}
	return resp, nil
}

func writeSkillHubError(w http.ResponseWriter, status int, reason, message string) {
	writeJSON(w, status, map[string]any{
		"success": false,
		"reason":  reason,
		"message": message,
	})
}

func writeSkillHubUpstreamError(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	msg, _ := parsed["message"].(string)
	if msg == "" {
		msg, _ = parsed["error"].(string)
	}
	reason, _ := parsed["reason"].(string)
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		if reason == "" {
			reason = "unauthorized"
		}
		if msg == "" {
			msg = "请先登录后再访问技能市场"
		}
	case http.StatusForbidden:
		if reason == "" {
			reason = "forbidden"
		}
		if msg == "" {
			msg = "当前账号无权访问该技能或技能已被禁用"
		}
	case http.StatusNotFound:
		if reason == "" {
			reason = "not_found"
		}
		if msg == "" {
			msg = "技能未上架或已被删除"
		}
	case http.StatusConflict:
		if reason == "" {
			reason = "conflict"
		}
		if msg == "" {
			msg = "技能尚未通过校验或授权不明确"
		}
	default:
		if reason == "" {
			reason = fmt.Sprintf("upstream_%d", resp.StatusCode)
		}
		if msg == "" {
			msg = fmt.Sprintf("技能市场服务异常（%d）", resp.StatusCode)
		}
	}
	writeSkillHubError(w, resp.StatusCode, reason, msg)
}

func coerceStringID(v any) string {
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case float64:
		return strconv.FormatInt(int64(val), 10)
	case int64:
		return strconv.FormatInt(val, 10)
	case int:
		return strconv.Itoa(val)
	default:
		return ""
	}
}

func rewriteSkillHubRelease(item map[string]any, fallbackSkillID, fallbackReleaseID string) map[string]any {
	out := make(map[string]any, len(item)+2)
	for k, v := range item {
		out[k] = v
	}
	skillID := coerceStringID(out["skillId"])
	if skillID == "" {
		skillID = coerceStringID(out["id"])
	}
	if skillID == "" {
		skillID = fallbackSkillID
	}
	releaseID := coerceStringID(out["releaseId"])
	if releaseID == "" {
		releaseID = coerceStringID(out["latestReleaseId"])
	}
	if releaseID == "" {
		releaseID = fallbackReleaseID
	}
	if skillID != "" {
		out["skillId"] = skillID
	}
	if releaseID != "" {
		out["releaseId"] = releaseID
	}
	// Always ignore upstream downloadUrl to prevent leaking credentials or hitting untrusted hosts.
	if skillID != "" && releaseID != "" {
		out["downloadUrl"] = "skills/" + url.PathEscape(skillID) + "/releases/" + url.PathEscape(releaseID) + "/archive"
	} else {
		delete(out, "downloadUrl")
	}
	return out
}

func (b *Bridge) handleSkillHubCatalog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit, _ = strconv.Atoi(q.Get("pageSize"))
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	offset := 0
	if rawOffset := q.Get("offset"); rawOffset != "" {
		if parsed, err := strconv.Atoi(rawOffset); err == nil && parsed >= 0 {
			offset = parsed
		}
	} else {
		offset = (page - 1) * limit
	}

	params := url.Values{}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		params.Set("q", v)
	}
	if v := strings.TrimSpace(q.Get("category")); v != "" {
		params.Set("category", v)
	}
	if v := strings.TrimSpace(q.Get("source")); v != "" {
		params.Set("source", v)
	}
	params.Set("limit", strconv.Itoa(limit))
	params.Set("offset", strconv.Itoa(offset))

	resp, err := b.doSkillHubRequest(r.Context(), http.MethodGet, "?"+params.Encode())
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "upstream_unreachable", "无法连接技能市场服务")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeSkillHubUpstreamError(w, resp)
		return
	}
	defer resp.Body.Close()

	var raw struct {
		Items []map[string]any `json:"items"`
		Total int64            `json:"total"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "market_unreadable", "技能市场返回内容无法读取")
		return
	}
	items := make([]map[string]any, 0, len(raw.Items))
	for _, item := range raw.Items {
		items = append(items, rewriteSkillHubRelease(item, "", ""))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"items":    items,
			"total":    raw.Total,
			"page":     page,
			"pageSize": limit,
		},
	})
}

func (b *Bridge) handleSkillHubDetail(w http.ResponseWriter, r *http.Request) {
	id := url.PathEscape(r.PathValue("id"))
	b.proxySkillHubJSON(w, r, "/"+id, func(payload any) any {
		if m, ok := payload.(map[string]any); ok {
			return rewriteSkillHubRelease(m, r.PathValue("id"), "")
		}
		return payload
	})
}

func (b *Bridge) handleSkillHubReleases(w http.ResponseWriter, r *http.Request) {
	id := url.PathEscape(r.PathValue("id"))
	b.proxySkillHubJSON(w, r, "/"+id+"/releases", func(payload any) any {
		if list, ok := payload.([]any); ok {
			out := make([]any, 0, len(list))
			for _, elem := range list {
				if m, ok := elem.(map[string]any); ok {
					out = append(out, rewriteSkillHubRelease(m, r.PathValue("id"), ""))
				} else {
					out = append(out, elem)
				}
			}
			return out
		}
		return payload
	})
}

func (b *Bridge) handleSkillHubReleaseDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	releaseID := r.PathValue("releaseId")
	resp, err := b.doSkillHubRequest(r.Context(), http.MethodGet, "/"+url.PathEscape(id)+"/releases")
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "upstream_unreachable", "无法连接技能市场服务")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeSkillHubUpstreamError(w, resp)
		return
	}
	defer resp.Body.Close()

	var list []map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "market_unreadable", "技能市场返回内容无法读取")
		return
	}
	for _, item := range list {
		rid := coerceStringID(item["releaseId"])
		if rid == "" {
			rid = coerceStringID(item["id"])
		}
		if rid == releaseID {
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    rewriteSkillHubRelease(item, id, releaseID),
			})
			return
		}
	}
	writeSkillHubError(w, http.StatusNotFound, "not_found", "技能版本不存在")
}

func (b *Bridge) handleSkillHubSkillMD(w http.ResponseWriter, r *http.Request) {
	path := "/" + url.PathEscape(r.PathValue("id")) + "/releases/" + url.PathEscape(r.PathValue("releaseId")) + "/skill-md"
	b.proxySkillHubJSON(w, r, path, nil)
}

func (b *Bridge) handleSkillHubFiles(w http.ResponseWriter, r *http.Request) {
	path := "/" + url.PathEscape(r.PathValue("id")) + "/releases/" + url.PathEscape(r.PathValue("releaseId")) + "/files"
	b.proxySkillHubJSON(w, r, path, nil)
}

func (b *Bridge) handleSkillHubUpdates(w http.ResponseWriter, r *http.Request) {
	path := "/" + url.PathEscape(r.PathValue("id")) + "/updates"
	if known := strings.TrimSpace(r.URL.Query().Get("knownReleaseId")); known != "" {
		path += "?knownReleaseId=" + url.QueryEscape(known)
	}
	b.proxySkillHubJSON(w, r, path, nil)
}

func (b *Bridge) handleSkillHubCompatibility(w http.ResponseWriter, r *http.Request) {
	path := "/" + url.PathEscape(r.PathValue("id")) + "/compatibility"
	b.proxySkillHubJSON(w, r, path, nil)
}

func (b *Bridge) proxySkillHubJSON(w http.ResponseWriter, r *http.Request, path string, transform func(any) any) {
	resp, err := b.doSkillHubRequest(r.Context(), http.MethodGet, path)
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "upstream_unreachable", "无法连接技能市场服务")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeSkillHubUpstreamError(w, resp)
		return
	}
	defer resp.Body.Close()

	var payload any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "market_unreadable", "技能市场返回内容无法读取")
		return
	}
	if transform != nil {
		payload = transform(payload)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    payload,
	})
}

func (b *Bridge) handleSkillHubArchive(w http.ResponseWriter, r *http.Request) {
	path := "/" + url.PathEscape(r.PathValue("id")) + "/releases/" + url.PathEscape(r.PathValue("releaseId")) + "/archive"
	resp, err := b.doSkillHubRequest(r.Context(), http.MethodGet, path)
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "upstream_unreachable", "无法连接技能市场服务")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeSkillHubUpstreamError(w, resp)
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/zip"
	}
	w.Header().Set("Content-Type", ct)
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, resp.Body)
}
