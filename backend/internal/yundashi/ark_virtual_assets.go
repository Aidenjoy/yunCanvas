package yundashi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	arkVirtualAssetsFileName = "yundashi-ark-assets.json"
	arkDefaultVideoModel     = "doubao-seedance-2.0"
	arkLazyRefreshTimeout    = 3 * time.Second
	arkStatusRefreshThrottle = 4 * time.Second

	arkOriginDesktopUpload = "desktop_upload"
	arkOriginServerChannel = "server_channel"
)

var (
	errArkUnauthenticated = errors.New("unauthenticated")
	errArkBadRequest      = errors.New("bad request")
	errArkNotFound        = errors.New("ark asset not found")
	errArkAssetFailed     = errors.New("参考图方舟审核未通过，请在方舟素材库重新审核或更换图片后再试")
)

type arkVirtualAssetRecord struct {
	UserID        int    `json:"userId"`
	Model         string `json:"model,omitempty"`
	Origin        string `json:"origin,omitempty"`
	Key           string `json:"key"`
	SHA256        string `json:"sha256,omitempty"`
	SourceAssetID string `json:"sourceAssetId,omitempty"`
	SourceURL     string `json:"sourceUrl"`
	ArkAssetID    string `json:"arkAssetId"`
	GroupID       string `json:"groupId,omitempty"`
	Name          string `json:"name"`
	AssetType     string `json:"assetType"`
	Status        string `json:"status"`
	Error         string `json:"error,omitempty"`
	UpdatedAt     int64  `json:"updatedAt"`
}

type syncVirtualArkAssetRequest struct {
	URL           string `json:"url"`
	SHA256        string `json:"sha256,omitempty"`
	SourceAssetID string `json:"sourceAssetId,omitempty"`
	Name          string `json:"name,omitempty"`
	AssetType     string `json:"assetType,omitempty"`
	Model         string `json:"model,omitempty"`
	ForceRetry    bool   `json:"forceRetry,omitempty"`
}

type arkSyncInFlight struct {
	done chan struct{}
	rec  *arkVirtualAssetRecord
	err  error
}

func (b *Bridge) currentUserID() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.session == nil {
		return 0
	}
	return b.session.UserID
}

func isArkSignatureQueryParam(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(lower, "x-tos-") ||
		strings.HasPrefix(lower, "x-amz-") ||
		strings.HasPrefix(lower, "x-oss-") ||
		strings.HasPrefix(lower, "q-sign-") {
		return true
	}
	switch lower {
	case "ossaccesskeyid", "expires", "signature", "security-token",
		"q-ak", "q-key-time", "q-signature", "q-header-list", "q-url-param-list",
		"token":
		return true
	default:
		return false
	}
}

func normalizeArkSourceURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err == nil && u.Scheme != "" && u.Host != "" {
		kept := url.Values{}
		for k, vals := range u.Query() {
			if isArkSignatureQueryParam(k) {
				continue
			}
			for _, v := range vals {
				kept.Add(k, v)
			}
		}
		base := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + u.EscapedPath()
		if encoded := kept.Encode(); encoded != "" {
			return base + "?" + encoded
		}
		return base
	}
	return trimmed
}

func arkRecordMapKey(userID int, _ string, key string) string {
	return strconv.Itoa(userID) + ":" + strings.TrimSpace(key)
}

func normalizeArkAssetStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "active", "succeeded", "ready":
		return "Active"
	case "failed", "error", "rejected":
		return "Failed"
	case "pending", "processing", "creating", "":
		return "Processing"
	default:
		return "Processing"
	}
}

func (b *Bridge) resolveArkVideoAPIKey(ctx context.Context, model string) (string, string, error) {
	if !b.isAuthenticated() {
		return "", "", errArkUnauthenticated
	}
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil {
		return "", "", errArkUnauthenticated
	}

	targetModel := strings.TrimSpace(model)
	if targetModel != "" {
		if !isSeedanceVideoModel(targetModel) {
			return "", targetModel, fmt.Errorf("%w: 方舟素材库仅支持 Seedance 系列视频模型", errArkBadRequest)
		}
		if b.keys == nil {
			return "", targetModel, fmt.Errorf("%w: 当前账号未配置视频密钥，请退出重新登录或检查账号视频密钥配置", errArkBadRequest)
		}
		key, err := b.keys.ResolveKeyForRequest(ctx, "/api/v3/contents/generations/tasks", targetModel, false)
		if err != nil {
			return "", targetModel, fmt.Errorf("%w: %v", errArkBadRequest, err)
		}
		return key, targetModel, nil
	}

	videoKeys := sess.effectiveVideoKeys()
	for _, vk := range videoKeys {
		if strings.EqualFold(vk.Model, arkDefaultVideoModel) && vk.APIKey != "" {
			return vk.APIKey, vk.Model, nil
		}
	}
	for _, vk := range videoKeys {
		if isSeedanceVideoModel(vk.Model) && vk.APIKey != "" {
			return vk.APIKey, vk.Model, nil
		}
	}
	return "", "", fmt.Errorf("%w: 当前账号未开通 Seedance 系列视频模型，无法使用方舟素材库", errArkBadRequest)
}

func (b *Bridge) doArkVideoKeyJSON(ctx context.Context, method, path, apiKey string, reqBody any) (int, map[string]any, error) {
	return b.doArkVideoKeyJSONWithClient(ctx, nil, method, path, apiKey, reqBody)
}

func (b *Bridge) doArkVideoKeyJSONWithClient(ctx context.Context, client *http.Client, method, path, apiKey string, reqBody any) (int, map[string]any, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.apiURL(path), bodyReader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if client == nil {
		client = b.tokenHTTPClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	var parsed map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &parsed)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return resp.StatusCode, parsed, errArkUnauthenticated
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return resp.StatusCode, parsed, errors.New("提交审核过于频繁，请稍后再试")
	}
	if codeVal, hasCode := parsed["code"].(float64); hasCode && codeVal != 0 {
		msg := arkStringField(parsed, "message", "msg")
		if msg == "" {
			msg = fmt.Sprintf("方舟素材库请求失败（code=%d）", int(codeVal))
		}
		if strings.Contains(msg, "QuotaWriteQPMExceeded") {
			return resp.StatusCode, parsed, errors.New("提交审核过于频繁，请稍后再试")
		}
		if resp.StatusCode == http.StatusNotFound || strings.Contains(strings.ToLower(msg), "not found") || strings.Contains(msg, "不存在") {
			return resp.StatusCode, parsed, fmt.Errorf("%w: %s", errArkNotFound, msg)
		}
		return resp.StatusCode, parsed, errors.New(msg)
	}
	if resp.StatusCode >= 400 {
		msg := ""
		errCode := ""
		if parsed != nil {
			if m, ok := parsed["message"].(string); ok && strings.TrimSpace(m) != "" {
				msg = strings.TrimSpace(m)
			} else if errObj, ok := parsed["error"].(map[string]any); ok {
				if m, ok := errObj["message"].(string); ok && strings.TrimSpace(m) != "" {
					msg = strings.TrimSpace(m)
				}
				if c, ok := errObj["code"].(string); ok {
					errCode = strings.TrimSpace(c)
				}
			} else if errObj, ok := parsed["Error"].(map[string]any); ok {
				if m, ok := errObj["Message"].(string); ok && strings.TrimSpace(m) != "" {
					msg = strings.TrimSpace(m)
				}
				if c, ok := errObj["Code"].(string); ok {
					errCode = strings.TrimSpace(c)
				}
			}
		}
		if strings.Contains(errCode, "QuotaWriteQPMExceeded") || strings.Contains(msg, "QuotaWriteQPMExceeded") {
			return resp.StatusCode, parsed, errors.New("提交审核过于频繁，请稍后再试")
		}
		if resp.StatusCode == http.StatusNotFound || strings.Contains(strings.ToLower(errCode), "notfound") || strings.Contains(strings.ToLower(msg), "not found") || strings.Contains(msg, "不存在") {
			if msg == "" {
				msg = "方舟素材不存在"
			}
			return resp.StatusCode, parsed, fmt.Errorf("%w: %s", errArkNotFound, msg)
		}
		if msg == "" {
			msg = fmt.Sprintf("方舟素材库请求失败（HTTP %d）", resp.StatusCode)
		}
		return resp.StatusCode, parsed, errors.New(msg)
	}
	if parsed == nil {
		parsed = map[string]any{}
	}
	if data, ok := parsed["data"].(map[string]any); ok {
		return resp.StatusCode, data, nil
	}
	if res, ok := parsed["Result"].(map[string]any); ok {
		return resp.StatusCode, res, nil
	}
	return resp.StatusCode, parsed, nil
}

func arkStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		case float64:
			if v != 0 {
				return strconv.FormatInt(int64(v), 10)
			}
		case int64:
			if v != 0 {
				return strconv.FormatInt(v, 10)
			}
		}
	}
	return ""
}

func (b *Bridge) SyncVirtualArkAsset(ctx context.Context, req syncVirtualArkAssetRequest) (*arkVirtualAssetRecord, error) {
	if !b.isAuthenticated() {
		return nil, errArkUnauthenticated
	}
	sourceURL := strings.TrimSpace(req.URL)
	if sourceURL == "" {
		return nil, fmt.Errorf("%w: 请提供公网可访问的素材地址", errArkBadRequest)
	}
	videoKey, model, err := b.resolveArkVideoAPIKey(ctx, req.Model)
	if err != nil {
		return nil, err
	}
	normURL := normalizeArkSourceURL(sourceURL)
	sourceAssetID := strings.TrimSpace(req.SourceAssetID)
	shaStart := time.Now()
	sha := strings.ToLower(strings.TrimSpace(req.SHA256))
	if sha == "" && sourceAssetID != "" {
		sha = b.lookupSourceAssetSHA256(sourceAssetID)
	}
	if sha == "" && (strings.HasPrefix(strings.ToLower(sourceURL), "http://") || strings.HasPrefix(strings.ToLower(sourceURL), "https://")) {
		if imgBytes, _, _, dlErr := b.DownloadSourceAsset(ctx, sourceURL, ""); dlErr == nil && len(imgBytes) > 0 {
			sum := sha256.Sum256(imgBytes)
			sha = hex.EncodeToString(sum[:])
			if sourceAssetID != "" {
				b.rememberSourceAssetSHA256(sourceAssetID, sha)
			}
		} else if dlErr != nil {
			log.Printf("[yundashi] auto-compute sha256 for ark sync failed (non-fatal): %v", dlErr)
		}
	}
	shaDur := time.Since(shaStart)
	key := sha
	if key == "" && sourceAssetID != "" {
		key = "src:" + sourceAssetID
	}
	if key == "" {
		key = normURL
	}
	userID := b.currentUserID()
	mapKey := arkRecordMapKey(userID, model, key)

	st := b.arkStore()
	st.mu.Lock()
	b.ensureArkStoreLoadedLocked(st)
	existing, hasExisting := st.records[mapKey]
	if !hasExisting {
		for _, rec := range st.records {
			if rec.UserID != userID {
				continue
			}
			if (sourceAssetID != "" && rec.SourceAssetID == sourceAssetID) ||
				(sha != "" && strings.EqualFold(rec.SHA256, sha)) ||
				(normURL != "" && normalizeArkSourceURL(rec.SourceURL) == normURL) {
				existing = rec
				hasExisting = true
				if strings.TrimSpace(rec.Key) != "" {
					key = rec.Key
					mapKey = arkRecordMapKey(userID, model, key)
				}
				break
			}
		}
	}
	if !hasExisting && !req.ForceRetry && sha != "" {
		for _, rec := range st.records {
			if rec.UserID == userID && rec.Status == "Active" && rec.ArkAssetID != "" && strings.EqualFold(rec.SHA256, sha) {
				existing = rec
				hasExisting = true
				if strings.TrimSpace(rec.Key) != "" {
					key = rec.Key
					mapKey = arkRecordMapKey(userID, model, key)
				}
				break
			}
		}
	}
	if hasExisting && existing.ArkAssetID != "" {
		changed := false
		if sourceAssetID != "" && existing.SourceAssetID == "" {
			existing.SourceAssetID = sourceAssetID
			changed = true
		}
		if sha != "" && existing.SHA256 == "" {
			existing.SHA256 = sha
			changed = true
		}
		if changed {
			existing.UpdatedAt = time.Now().Unix()
			st.records[mapKey] = existing
			if err := b.persistArkStoreLocked(st); err != nil {
				log.Printf("[yundashi] persist ark virtual assets failed: %v", err)
			}
		}
		switch existing.Status {
		case "Active":
			st.mu.Unlock()
			checked, checkErr := b.GetArkVirtualAssetStatus(ctx, existing.ArkAssetID)
			if checkErr == nil && checked != nil {
				return checked, nil
			}
			if !errors.Is(checkErr, errArkNotFound) {
				return &existing, nil
			}
			b.deleteArkRecordByAssetID(userID, existing.ArkAssetID)
			st.mu.Lock()
		case "Processing":
			st.mu.Unlock()
			return b.GetArkVirtualAssetStatus(ctx, existing.ArkAssetID)
		case "Failed":
			if !req.ForceRetry {
				st.mu.Unlock()
				return &existing, nil
			}
		}
	}
	if flight, ok := st.inFlight[mapKey]; ok {
		st.mu.Unlock()
		select {
		case <-flight.done:
			return flight.rec, flight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	flight := &arkSyncInFlight{done: make(chan struct{})}
	st.inFlight[mapKey] = flight
	st.mu.Unlock()

	defer func() {
		st.mu.Lock()
		delete(st.inFlight, mapKey)
		st.mu.Unlock()
		close(flight.done)
	}()

	assetType := strings.TrimSpace(req.AssetType)
	if assetType == "" {
		assetType = "Image"
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		shortKey := key
		if len(shortKey) > 16 {
			shortKey = shortKey[:16]
		}
		name = "desktop-asset-" + shortKey
	}

	uploadStart := time.Now()
	_, data, err := b.doArkVideoKeyJSONWithClient(ctx, b.uploadHTTPClient(), http.MethodPost, "/v1/api/assets/upload", videoKey, map[string]any{
		"url":        sourceURL,
		"asset_type": assetType,
		"name":       name,
	})
	uploadDur := time.Since(uploadStart)
	if err != nil {
		flight.err = err
		return nil, err
	}
	assetID := arkStringField(data, "AssetId", "asset_id", "Id", "id")
	if assetID == "" {
		if nested, ok := data["asset"].(map[string]any); ok {
			assetID = arkStringField(nested, "AssetId", "asset_id", "Id", "id")
		}
	}
	if assetID == "" {
		keys := make([]string, 0, len(data))
		for k := range data {
			keys = append(keys, k)
		}
		log.Printf("[yundashi] ark upload missing asset id, response keys=%v", keys)
		flight.err = errors.New("方舟素材库未返回素材 ID")
		return nil, flight.err
	}
	assetStatus := normalizeArkAssetStatus(arkStringField(data, "Status", "status"))
	log.Printf("[yundashi] ark sync timing: sha=%dms upload=%dms status=%s", shaDur.Milliseconds(), uploadDur.Milliseconds(), assetStatus)

	rec := arkVirtualAssetRecord{
		UserID:        userID,
		Model:         model,
		Origin:        arkOriginDesktopUpload,
		Key:           key,
		SHA256:        sha,
		SourceAssetID: sourceAssetID,
		SourceURL:     sourceURL,
		ArkAssetID:    assetID,
		Name:          name,
		AssetType:     assetType,
		Status:        assetStatus,
	}
	b.upsertArkRecord(rec)
	flight.rec = &rec
	return &rec, nil
}

func (b *Bridge) GetArkVirtualAssetStatus(ctx context.Context, arkAssetID string) (*arkVirtualAssetRecord, error) {
	if !b.isAuthenticated() {
		return nil, errArkUnauthenticated
	}
	arkAssetID = strings.TrimSpace(arkAssetID)
	if arkAssetID == "" {
		return nil, fmt.Errorf("%w: 缺少方舟素材 ID", errArkBadRequest)
	}

	userID := b.currentUserID()
	targetModel := ""
	st := b.arkStore()
	st.mu.Lock()
	b.ensureArkStoreLoadedLocked(st)
	for _, rec := range st.records {
		if rec.UserID == userID && rec.ArkAssetID == arkAssetID && strings.TrimSpace(rec.Model) != "" {
			targetModel = strings.TrimSpace(rec.Model)
			break
		}
	}
	st.mu.Unlock()

	videoKey, model, err := b.resolveArkVideoAPIKey(ctx, targetModel)
	if err != nil {
		return nil, err
	}
	_, data, err := b.doArkVideoKeyJSON(ctx, http.MethodGet, "/v1/api/assets/"+url.PathEscape(arkAssetID), videoKey, nil)
	if err != nil {
		return nil, err
	}

	assetStatus := normalizeArkAssetStatus(arkStringField(data, "Status", "status"))
	errMsg := arkStringField(data, "ErrorMessage", "error_message", "error_msg", "Message", "message")
	if errMsg == "" {
		if errObj, ok := data["Error"].(map[string]any); ok {
			errMsg = arkStringField(errObj, "Message", "message")
		} else if errObj, ok := data["error"].(map[string]any); ok {
			errMsg = arkStringField(errObj, "Message", "message")
		}
	}
	sourceURL := arkStringField(data, "URL", "url", "source_url")
	name := arkStringField(data, "Name", "name")
	assetType := arkStringField(data, "AssetType", "asset_type")

	st.mu.Lock()
	b.ensureArkStoreLoadedLocked(st)
	var matched *arkVirtualAssetRecord
	for k, rec := range st.records {
		if rec.UserID == userID && rec.ArkAssetID == arkAssetID {
			rec.Status = assetStatus
			rec.Error = errMsg
			if sourceURL != "" {
				rec.SourceURL = sourceURL
			}
			if rec.Model == "" {
				rec.Model = model
			}
			rec.UpdatedAt = time.Now().Unix()
			st.records[k] = rec
			copyRec := rec
			matched = &copyRec
			break
		}
	}
	if matched == nil {
		rec := arkVirtualAssetRecord{
			UserID:     userID,
			Model:      model,
			Key:        arkAssetID,
			SourceURL:  sourceURL,
			ArkAssetID: arkAssetID,
			Name:       name,
			AssetType:  assetType,
			Status:     assetStatus,
			Error:      errMsg,
			UpdatedAt:  time.Now().Unix(),
		}
		if strings.TrimSpace(sourceURL) == "" {
			st.mu.Unlock()
			return &rec, nil
		}
		st.records[arkRecordMapKey(userID, model, rec.Key)] = rec
		matched = &rec
	}
	if err := b.persistArkStoreLocked(st); err != nil {
		log.Printf("[yundashi] persist ark virtual assets failed: %v", err)
	}
	st.mu.Unlock()
	return matched, nil
}

func (b *Bridge) reconcileArkStoreAgainstSourceAssets(ctx context.Context) error {
	if !b.isAuthenticated() {
		return errArkUnauthenticated
	}
	userID := b.currentUserID()
	if userID == 0 {
		return errArkUnauthenticated
	}

	validSourceIDs := make(map[string]struct{})
	validArkIDs := make(map[string]struct{})
	const maxPages = 20
	incomplete := false
	for page := 0; page < maxPages; page++ {
		startIdx := page * sourceAssetsPageSize
		reqPath := "/pg/source-assets?start_idx=" + strconv.Itoa(startIdx)
		resp, err := b.doUserAuthRequest(ctx, http.MethodGet, reqPath, "", nil)
		if err != nil {
			return err
		}
		rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("utoken source-assets returned %d", resp.StatusCode)
		}
		var parsed utokenSourceAssetsResponse
		if err := json.Unmarshal(rawBody, &parsed); err != nil {
			return err
		}
		for _, a := range parsed.Assets {
			sid := strconv.FormatInt(a.ID, 10)
			validSourceIDs[sid] = struct{}{}
			for _, ch := range a.Channels {
				aid := strings.TrimSpace(ch.AssetID)
				if aid != "" && normalizeArkAssetStatus(ch.Status) != "Failed" {
					validArkIDs[aid] = struct{}{}
				}
			}
		}
		if len(parsed.Assets) < sourceAssetsPageSize {
			break
		}
		if page == maxPages-1 {
			incomplete = true
		}
	}
	if incomplete {
		log.Printf("[yundashi] source-assets reconciliation reached maxPages=%d; skipping local pruning", maxPages)
		return nil
	}

	st := b.arkStore()
	st.mu.Lock()
	defer st.mu.Unlock()
	b.ensureArkStoreLoadedLocked(st)
	changed := false
	for k, rec := range st.records {
		if rec.UserID != userID {
			continue
		}
		if rec.SourceAssetID != "" {
			if _, ok := validSourceIDs[rec.SourceAssetID]; !ok {
				delete(st.records, k)
				changed = true
				continue
			}
		}
		if rec.Origin == arkOriginServerChannel && rec.ArkAssetID != "" && rec.Status == "Active" {
			if _, ok := validArkIDs[strings.TrimSpace(rec.ArkAssetID)]; !ok {
				delete(st.records, k)
				changed = true
			}
		}
	}
	if changed {
		if err := b.persistArkStoreLocked(st); err != nil {
			log.Printf("[yundashi] persist ark virtual assets failed: %v", err)
		}
	}
	return nil
}

func (b *Bridge) VerifyActiveArkVirtualAssets(ctx context.Context) error {
	if !b.isAuthenticated() {
		return errArkUnauthenticated
	}
	_ = b.reconcileArkStoreAgainstSourceAssets(ctx)
	userID := b.currentUserID()
	st := b.arkStore()
	st.mu.Lock()
	b.ensureArkStoreLoadedLocked(st)
	var ids []string
	for _, rec := range st.records {
		if rec.UserID != userID || normalizeArkAssetStatus(rec.Status) != "Active" {
			continue
		}
		if id := strings.TrimSpace(rec.ArkAssetID); id != "" {
			ids = append(ids, id)
		}
	}
	st.mu.Unlock()

	if len(ids) == 0 {
		return nil
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(assetID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if _, err := b.GetArkVirtualAssetStatus(ctx, assetID); errors.Is(err, errArkNotFound) {
				b.deleteArkRecordByAssetID(userID, assetID)
			}
		}(id)
	}
	wg.Wait()
	return nil
}

func (b *Bridge) RefreshProcessingArkVirtualAssets(ctx context.Context) error {
	if !b.isAuthenticated() {
		return errArkUnauthenticated
	}
	userID := b.currentUserID()
	userPrefix := strconv.Itoa(userID) + ":"
	now := time.Now()
	st := b.arkStore()
	st.mu.Lock()
	b.ensureArkStoreLoadedLocked(st)
	if st.lastRefreshAt == nil {
		st.lastRefreshAt = make(map[string]time.Time)
	}
	processingKeys := make(map[string]struct{})
	var ids []string
	for _, rec := range st.records {
		if rec.UserID != userID || normalizeArkAssetStatus(rec.Status) != "Processing" {
			continue
		}
		id := strings.TrimSpace(rec.ArkAssetID)
		if id == "" {
			continue
		}
		scoped := arkUserScopedKey(userID, id)
		processingKeys[scoped] = struct{}{}
		if last, ok := st.lastRefreshAt[scoped]; ok && now.Sub(last) < arkStatusRefreshThrottle {
			continue
		}
		st.lastRefreshAt[scoped] = now
		ids = append(ids, id)
	}
	for k := range st.lastRefreshAt {
		if strings.HasPrefix(k, userPrefix) {
			if _, ok := processingKeys[k]; !ok {
				delete(st.lastRefreshAt, k)
			}
		}
	}
	st.mu.Unlock()

	if len(ids) == 0 {
		return nil
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(assetID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if updated, err := b.GetArkVirtualAssetStatus(ctx, assetID); err == nil && updated != nil && updated.Status != "Processing" {
				st.mu.Lock()
				delete(st.lastRefreshAt, arkUserScopedKey(userID, assetID))
				st.mu.Unlock()
			}
		}(id)
	}
	wg.Wait()
	return nil
}

func (b *Bridge) ListArkVirtualAssets(_ context.Context, pageNumber, pageSize int) ([]map[string]any, error) {
	if !b.isAuthenticated() {
		return nil, errArkUnauthenticated
	}
	if pageNumber <= 0 {
		pageNumber = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	userID := b.currentUserID()
	st := b.arkStore()
	st.mu.Lock()
	b.ensureArkStoreLoadedLocked(st)
	userRecs := make([]arkVirtualAssetRecord, 0)
	for _, rec := range st.records {
		if rec.UserID == userID {
			userRecs = append(userRecs, rec)
		}
	}
	st.mu.Unlock()

	sort.Slice(userRecs, func(i, j int) bool {
		return userRecs[i].UpdatedAt > userRecs[j].UpdatedAt
	})
	start := (pageNumber - 1) * pageSize
	if start >= len(userRecs) {
		return []map[string]any{}, nil
	}
	end := start + pageSize
	if end > len(userRecs) {
		end = len(userRecs)
	}

	items := make([]map[string]any, 0, end-start)
	for _, rec := range userRecs[start:end] {
		item := map[string]any{
			"Id":        rec.ArkAssetID,
			"Name":      rec.Name,
			"AssetType": rec.AssetType,
			"URL":       rec.SourceURL,
			"Model":     rec.Model,
			"Status":    rec.Status,
			"UpdatedAt": rec.UpdatedAt,
		}
		if rec.SourceAssetID != "" {
			item["SourceAssetId"] = rec.SourceAssetID
		}
		if rec.Error != "" {
			item["Error"] = map[string]any{"Message": rec.Error}
		}
		items = append(items, item)
	}
	return items, nil
}

func (b *Bridge) ResolveActiveArkAssetURI(model, rawURL string) string {
	uri, _ := b.ResolveActiveArkAssetURIWithCheck(model, rawURL)
	return uri
}

func (b *Bridge) ResolveActiveArkAssetURIWithCheck(model, rawURL string) (string, error) {
	if !isSeedanceVideoModel(model) {
		return "", nil
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "asset://") {
		return trimmed, nil
	}
	normTarget := normalizeArkSourceURL(trimmed)
	uploadSHA := b.lookupUploadURLSHA256(trimmed)
	userID := b.currentUserID()
	st := b.arkStore()
	st.mu.Lock()
	b.ensureArkStoreLoadedLocked(st)
	var activeID string
	var processingID string
	hasFailed := false
	for _, rec := range st.records {
		if rec.UserID != userID || strings.TrimSpace(rec.ArkAssetID) == "" {
			continue
		}
		urlMatched := rec.SourceURL == trimmed || (normTarget != "" && normalizeArkSourceURL(rec.SourceURL) == normTarget)
		shaMatched := uploadSHA != "" && strings.EqualFold(rec.SHA256, uploadSHA)
		if !urlMatched && !shaMatched {
			continue
		}
		if rec.Status == "Active" {
			activeID = strings.TrimSpace(rec.ArkAssetID)
			break
		}
		if rec.Status == "Processing" && processingID == "" {
			processingID = strings.TrimSpace(rec.ArkAssetID)
		}
		if rec.Status == "Failed" {
			hasFailed = true
		}
	}
	st.mu.Unlock()

	if activeID != "" {
		return "asset://" + activeID, nil
	}
	if processingID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), arkLazyRefreshTimeout)
		defer cancel()
		if updated, err := b.GetArkVirtualAssetStatus(ctx, processingID); err == nil && updated != nil {
			if updated.Status == "Active" && strings.TrimSpace(updated.ArkAssetID) != "" {
				return "asset://" + strings.TrimSpace(updated.ArkAssetID), nil
			}
			if updated.Status == "Failed" {
				return "", errArkAssetFailed
			}
		}
	}
	if hasFailed && processingID == "" {
		return "", errArkAssetFailed
	}
	return "", nil
}

func arkHTTPStatusForError(err error) int {
	switch {
	case errors.Is(err, errArkUnauthenticated):
		return http.StatusUnauthorized
	case errors.Is(err, errArkNotFound):
		return http.StatusNotFound
	case errors.Is(err, errArkBadRequest):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

func arkErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errArkUnauthenticated) {
		return "请先登录账号后再使用方舟素材库"
	}
	if errors.Is(err, errArkNotFound) {
		return "方舟素材不存在，请重新提交审核"
	}
	msg := strings.TrimSpace(err.Error())
	lower := strings.ToLower(msg)
	for _, prefix := range []string{"bad request:", "bad request", "unauthenticated:", "unauthenticated"} {
		if strings.HasPrefix(lower, prefix) {
			msg = strings.TrimSpace(msg[len(prefix):])
			break
		}
	}
	if msg == "" {
		return "请求参数有误"
	}
	return msg
}

func registerArkVirtualAssetRoutes(api gin.IRouter, b *Bridge) {
	api.POST("/yundashi/ark/assets/sync", func(c *gin.Context) {
		var req syncVirtualArkAssetRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "请求参数格式错误"})
			return
		}
		rec, err := b.SyncVirtualArkAsset(c.Request.Context(), req)
		if err != nil {
			status := arkHTTPStatusForError(err)
			c.JSON(status, gin.H{"code": status, "msg": arkErrorMessage(err)})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": rec, "msg": "ok"})
	})

	api.GET("/yundashi/ark/assets/status", func(c *gin.Context) {
		rec, err := b.GetArkVirtualAssetStatus(c.Request.Context(), c.Query("id"))
		if err != nil {
			status := arkHTTPStatusForError(err)
			c.JSON(status, gin.H{"code": status, "msg": arkErrorMessage(err)})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": rec, "msg": "ok"})
	})

	api.GET("/yundashi/ark/assets/list", func(c *gin.Context) {
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "50"))
		refresh := strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true") || c.Query("refresh") == "1"
		verifyActive := strings.EqualFold(strings.TrimSpace(c.Query("verifyActive")), "true") || c.Query("verifyActive") == "1"
		if refresh {
			_ = b.RefreshProcessingArkVirtualAssets(c.Request.Context())
		}
		if verifyActive {
			_ = b.VerifyActiveArkVirtualAssets(c.Request.Context())
		}
		items, err := b.ListArkVirtualAssets(c.Request.Context(), page, pageSize)
		if err != nil {
			status := arkHTTPStatusForError(err)
			c.JSON(status, gin.H{"code": status, "msg": arkErrorMessage(err)})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"items": items}, "msg": "ok"})
	})

	api.DELETE("/yundashi/ark/assets/:id", func(c *gin.Context) {
		if !b.isAuthenticated() {
			c.JSON(http.StatusUnauthorized, gin.H{"code": http.StatusUnauthorized, "msg": "请先登录账号后再使用方舟素材库"})
			return
		}
		deleted := b.deleteArkRecordByAssetID(b.currentUserID(), c.Param("id"))
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"deleted": deleted}, "msg": "ok"})
	})
}
