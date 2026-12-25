package yundashi

import (
	"bytes"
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
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/search", b.handleSkillHubSearch)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}", b.handleSkillHubDetail)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases", b.handleSkillHubReleases)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}", b.handleSkillHubReleaseDetail)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}/skill-md", b.handleSkillHubSkillMD)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}/files", b.handleSkillHubFiles)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}/file", b.handleSkillHubFile)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/releases/{releaseId}/archive", b.handleSkillHubArchive)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/updates", b.handleSkillHubUpdates)
	mux.HandleFunc("GET /api/beeftv/skillhub/v1/skills/{id}/compatibility", b.handleSkillHubCompatibility)
}

func (b *Bridge) skillHubBrandName() string {
	if name := strings.TrimSpace(b.contract.ProductName); name != "" {
		return name
	}
	if name := strings.TrimSpace(ProductName()); name != "" {
		return name
	}
	return "PLAVO"
}

func sanitizeSkillHubBrandText(s, brandName string) string {
	if s == "" {
		return s
	}
	if brandName == "" {
		brandName = strings.TrimSpace(ProductName())
	}
	if brandName == "" {
		brandName = "PLAVO"
	}
	legacyBrand := "Beef" + "TV"
	legacyDomain := "beeftv" + ".cn"
	legacyBuiltin := "builtin://" + "beeftv/"
	s = strings.ReplaceAll(s, legacyBrand+" 官方", brandName+"官方")
	s = strings.ReplaceAll(s, legacyBrand, brandName)
	s = strings.ReplaceAll(s, "https://"+legacyDomain, "")
	s = strings.ReplaceAll(s, "http://"+legacyDomain, "")
	s = strings.ReplaceAll(s, legacyBuiltin, "")
	return s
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
	return strings.TrimSpace(sess.APIKey)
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

func decodeSkillHubItemList(r io.Reader) ([]map[string]any, int64, error) {
	raw, err := io.ReadAll(io.LimitReader(r, 4<<20))
	if err != nil {
		return nil, 0, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, 0, nil
	}
	if trimmed[0] == '[' {
		var list []map[string]any
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, 0, err
		}
		return list, int64(len(list)), nil
	}
	var obj struct {
		Items []map[string]any `json:"items"`
		Total int64            `json:"total"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, 0, err
	}
	total := obj.Total
	if total == 0 && len(obj.Items) > 0 {
		total = int64(len(obj.Items))
	}
	return obj.Items, total, nil
}

func rewriteSkillHubRelease(item map[string]any, fallbackSkillID, fallbackReleaseID, brandName string) map[string]any {
	out := make(map[string]any, len(item)+4)
	for k, v := range item {
		out[k] = v
	}
	skillID := coerceStringID(out["skillId"])
	if skillID == "" && fallbackSkillID != "" {
		skillID = fallbackSkillID
	}
	if skillID == "" {
		skillID = coerceStringID(out["id"])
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
	if v, _ := out["versionLabel"].(string); strings.TrimSpace(v) == "" {
		if ver, _ := out["version"].(string); strings.TrimSpace(ver) != "" {
			out["versionLabel"] = ver
		}
	}
	if _, hasFiles := out["files"]; !hasFiles {
		if manifest, ok := out["fileManifest"]; ok && manifest != nil {
			out["files"] = manifest
		}
	}
	for _, field := range []string{"author", "description", "name", "sourceUrl"} {
		if val, ok := out[field].(string); ok {
			out[field] = sanitizeSkillHubBrandText(val, brandName)
		}
	}
	// Always ignore upstream downloadUrl to prevent leaking credentials or hitting untrusted hosts.
	if skillID != "" && releaseID != "" {
		out["downloadUrl"] = "skills/" + url.PathEscape(skillID) + "/releases/" + url.PathEscape(releaseID) + "/archive"
	} else {
		delete(out, "downloadUrl")
	}
	return out
}

func (b *Bridge) fetchSkillHubList(w http.ResponseWriter, r *http.Request) ([]map[string]any, int64, int, int, bool) {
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
		return nil, 0, page, limit, false
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeSkillHubUpstreamError(w, resp)
		return nil, 0, page, limit, false
	}
	defer resp.Body.Close()

	rawItems, total, err := decodeSkillHubItemList(resp.Body)
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "market_unreadable", "技能市场返回内容无法读取")
		return nil, 0, page, limit, false
	}
	brand := b.skillHubBrandName()
	items := make([]map[string]any, 0, len(rawItems))
	for _, item := range rawItems {
		items = append(items, rewriteSkillHubRelease(item, "", "", brand))
	}
	return items, total, page, limit, true
}

func (b *Bridge) handleSkillHubCatalog(w http.ResponseWriter, r *http.Request) {
	items, total, page, limit, ok := b.fetchSkillHubList(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"items":    items,
			"total":    total,
			"page":     page,
			"pageSize": limit,
		},
	})
}

func (b *Bridge) handleSkillHubSearch(w http.ResponseWriter, r *http.Request) {
	items, total, page, limit, ok := b.fetchSkillHubList(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"items":    items,
			"total":    total,
			"page":     page,
			"pageSize": limit,
			"target":   "beeftv",
		},
	})
}

func (b *Bridge) handleSkillHubDetail(w http.ResponseWriter, r *http.Request) {
	id := url.PathEscape(r.PathValue("id"))
	brand := b.skillHubBrandName()
	b.proxySkillHubJSON(w, r, "/"+id, func(payload any) any {
		if m, ok := payload.(map[string]any); ok {
			return rewriteSkillHubRelease(m, r.PathValue("id"), "", brand)
		}
		return payload
	})
}

func (b *Bridge) handleSkillHubReleases(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	resp, err := b.doSkillHubRequest(r.Context(), http.MethodGet, "/"+url.PathEscape(skillID)+"/releases")
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "upstream_unreachable", "无法连接技能市场服务")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeSkillHubUpstreamError(w, resp)
		return
	}
	defer resp.Body.Close()

	rawItems, total, err := decodeSkillHubItemList(resp.Body)
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "market_unreadable", "技能市场返回内容无法读取")
		return
	}
	brand := b.skillHubBrandName()
	items := make([]map[string]any, 0, len(rawItems))
	for _, item := range rawItems {
		items = append(items, rewriteSkillHubRelease(item, skillID, "", brand))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"items": items,
			"total": total,
		},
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

	list, _, err := decodeSkillHubItemList(resp.Body)
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "market_unreadable", "技能市场返回内容无法读取")
		return
	}
	var matched map[string]any
	for _, item := range list {
		rid := coerceStringID(item["releaseId"])
		if rid == "" {
			rid = coerceStringID(item["id"])
		}
		if rid == releaseID {
			matched = item
			break
		}
	}
	if matched == nil {
		writeSkillHubError(w, http.StatusNotFound, "not_found", "技能版本不存在")
		return
	}
	// Best-effort merge of skill detail metadata into release detail.
	if detailResp, detailErr := b.doSkillHubRequest(r.Context(), http.MethodGet, "/"+url.PathEscape(id)); detailErr == nil {
		defer detailResp.Body.Close()
		if detailResp.StatusCode >= 200 && detailResp.StatusCode < 300 {
			var detail map[string]any
			if json.NewDecoder(io.LimitReader(detailResp.Body, 1<<20)).Decode(&detail) == nil {
				for _, key := range []string{"name", "description", "author", "license", "sourceUrl", "tags", "requirements"} {
					if cur, exists := matched[key]; !exists || cur == nil || cur == "" {
						if val, ok := detail[key]; ok && val != nil {
							matched[key] = val
						}
					}
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    rewriteSkillHubRelease(matched, id, releaseID, b.skillHubBrandName()),
	})
}

func (b *Bridge) handleSkillHubSkillMD(w http.ResponseWriter, r *http.Request) {
	path := "/" + url.PathEscape(r.PathValue("id")) + "/releases/" + url.PathEscape(r.PathValue("releaseId")) + "/skill-md"
	brand := b.skillHubBrandName()
	b.proxySkillHubJSON(w, r, path, func(payload any) any {
		if m, ok := payload.(map[string]any); ok {
			if c, ok := m["content"].(string); ok {
				m["content"] = sanitizeSkillHubBrandText(c, brand)
			}
		}
		return payload
	})
}

func (b *Bridge) handleSkillHubFiles(w http.ResponseWriter, r *http.Request) {
	path := "/" + url.PathEscape(r.PathValue("id")) + "/releases/" + url.PathEscape(r.PathValue("releaseId")) + "/files"
	b.proxySkillHubJSON(w, r, path, nil)
}

func (b *Bridge) handleSkillHubFile(w http.ResponseWriter, r *http.Request) {
	skillID := url.PathEscape(r.PathValue("id"))
	releaseID := url.PathEscape(r.PathValue("releaseId"))
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	if filePath == "" {
		writeSkillHubError(w, http.StatusBadRequest, "missing_path", "缺少文件路径参数")
		return
	}

	var resp *http.Response
	var err error
	if filePath == "SKILL.md" {
		resp, err = b.doSkillHubRequest(r.Context(), http.MethodGet, "/"+skillID+"/releases/"+releaseID+"/skill-md")
		if err == nil && resp.StatusCode == http.StatusNotFound {
			_ = resp.Body.Close()
			resp, err = b.doSkillHubRequest(r.Context(), http.MethodGet, "/"+skillID+"/releases/"+releaseID+"/files/"+filePath)
		}
	} else {
		resp, err = b.doSkillHubRequest(r.Context(), http.MethodGet, "/"+skillID+"/releases/"+releaseID+"/files/"+filePath)
	}
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "upstream_unreachable", "无法连接技能市场服务")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeSkillHubUpstreamError(w, resp)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		writeSkillHubError(w, http.StatusBadGateway, "market_unreadable", "技能市场返回内容无法读取")
		return
	}
	rawBytes := body
	ct := resp.Header.Get("Content-Type")
	if strings.Contains(strings.ToLower(ct), "application/json") {
		var obj map[string]any
		if json.Unmarshal(body, &obj) == nil {
			if c, ok := obj["content"].(string); ok {
				rawBytes = []byte(c)
				ct = "text/markdown; charset=utf-8"
			} else if c, ok := obj["text"].(string); ok {
				rawBytes = []byte(c)
				ct = "text/markdown; charset=utf-8"
			}
		}
	}
	if ct == "" {
		ct = "text/markdown; charset=utf-8"
	}
	// Do NOT apply brand text replacement to raw file bytes, otherwise size/SHA-256 verification fails.
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(rawBytes)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(rawBytes)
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
