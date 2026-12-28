package yundashi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	sourceAssetsPageSize   = 100
	maxSourceAssetDownload = 100 << 20 // 100 MB
	maxSourceAssetUpload   = 100 << 20 // 100 MB
)

type SourceAssetItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MediaType    string `json:"mediaType"`
	ThumbnailURL string `json:"thumbnailUrl"`
	SourceURL    string `json:"sourceUrl"`
	FileSize     int64  `json:"fileSize"`
	Status       string `json:"status"`
	CreatedAt    string `json:"createdAt"`
	ArkAssetID   string `json:"arkAssetId,omitempty"`
	ArkStatus    string `json:"arkStatus,omitempty"`
	ArkError     string `json:"arkError,omitempty"`
}

type SourceAssetsListResult struct {
	Authenticated bool              `json:"authenticated"`
	Reason        string            `json:"reason,omitempty"`
	Items         []SourceAssetItem `json:"items"`
	HasMore       bool              `json:"hasMore"`
	NextStartIdx  int               `json:"nextStartIdx"`
}

type flexTimeString string

func (f *flexTimeString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexTimeString(s)
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(data, &num); err != nil {
		return err
	}
	*f = flexTimeString(num.String())
	return nil
}

type utokenSourceAssetChannel struct {
	ChannelID int    `json:"channel_id"`
	AssetID   string `json:"asset_id"`
	Status    string `json:"status"`
	ErrorMsg  string `json:"error_msg"`
}

type utokenSourceAsset struct {
	ID        int64                      `json:"id"`
	Name      string                     `json:"name"`
	AssetType string                     `json:"asset_type"`
	SourceURL string                     `json:"source_url"`
	FileSize  int64                      `json:"file_size"`
	Status    string                     `json:"status"`
	CreatedAt flexTimeString             `json:"created_at"`
	Channels  []utokenSourceAssetChannel `json:"channels"`
}

func pickBestArkChannel(channels []utokenSourceAssetChannel) (arkAssetID, arkStatus, arkError string) {
	var procID, failErr string
	for _, ch := range channels {
		st := normalizeArkAssetStatus(ch.Status)
		aid := strings.TrimSpace(ch.AssetID)
		if st == "Active" && aid != "" {
			return aid, "Active", ""
		}
		if st == "Processing" && aid != "" && procID == "" {
			procID = aid
		}
		if st == "Failed" && failErr == "" {
			failErr = strings.TrimSpace(ch.ErrorMsg)
		}
	}
	if procID != "" {
		return procID, "Processing", ""
	}
	if failErr != "" {
		return "", "Failed", failErr
	}
	return "", "", ""
}

type utokenSourceAssetsResponse struct {
	Assets []utokenSourceAsset `json:"assets"`
}

func normalizeSourceAssetMediaType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "video":
		return "video"
	case "audio":
		return "audio"
	default:
		return "image"
	}
}

func toUtokenAssetType(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "video":
		return "Video"
	case "audio":
		return "Audio"
	default:
		return "Image"
	}
}

func (b *Bridge) ListSourceAssets(ctx context.Context, startIdx int, mediaType, keyword string) (*SourceAssetsListResult, error) {
	if startIdx < 0 {
		startIdx = 0
	}
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil {
		return &SourceAssetsListResult{
			Authenticated: false,
			Reason:        "unauthenticated",
			Items:         []SourceAssetItem{},
			HasMore:       false,
			NextStartIdx:  0,
		}, nil
	}

	reqPath := "/pg/source-assets?start_idx=" + strconv.Itoa(startIdx)
	resp, err := b.doUserAuthRequest(ctx, http.MethodGet, reqPath, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return &SourceAssetsListResult{
			Authenticated: false,
			Reason:        "unauthenticated",
			Items:         []SourceAssetItem{},
			HasMore:       false,
			NextStartIdx:  0,
		}, nil
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("read source assets response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("utoken source-assets returned %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}

	var parsed utokenSourceAssetsResponse
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode source assets: %w", err)
	}

	wantType := strings.ToLower(strings.TrimSpace(mediaType))
	wantKW := strings.ToLower(strings.TrimSpace(keyword))
	items := make([]SourceAssetItem, 0, len(parsed.Assets))
	for _, raw := range parsed.Assets {
		mt := normalizeSourceAssetMediaType(raw.AssetType)
		sid := strconv.FormatInt(raw.ID, 10)
		arkAssetID, arkStatus, arkError := pickBestArkChannel(raw.Channels)
		b.reconcileSourceAssetArkChannel(sess.UserID, sid, raw.SourceURL, raw.Name, toUtokenAssetType(mt), arkAssetID, arkStatus, arkError)
		if wantType != "" && wantType != "all" && mt != wantType {
			continue
		}
		if wantKW != "" && !strings.Contains(strings.ToLower(raw.Name), wantKW) {
			continue
		}
		items = append(items, SourceAssetItem{
			ID:           sid,
			Name:         raw.Name,
			MediaType:    mt,
			ThumbnailURL: raw.SourceURL,
			SourceURL:    raw.SourceURL,
			FileSize:     raw.FileSize,
			Status:       raw.Status,
			CreatedAt:    string(raw.CreatedAt),
			ArkAssetID:   arkAssetID,
			ArkStatus:    arkStatus,
			ArkError:     arkError,
		})
	}

	hasMore := len(parsed.Assets) >= sourceAssetsPageSize
	nextIdx := startIdx + len(parsed.Assets)
	return &SourceAssetsListResult{
		Authenticated: true,
		Items:         items,
		HasMore:       hasMore,
		NextStartIdx:  nextIdx,
	}, nil
}

func (b *Bridge) UploadSourceAsset(ctx context.Context, filename, mediaType, name string, data []byte) (*SourceAssetItem, error) {
	if len(data) == 0 {
		return nil, errors.New("empty file")
	}
	if len(data) > maxSourceAssetUpload {
		return nil, errors.New("文件大小超过 100MB 限制，请压缩后重试")
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(data); err != nil {
		return nil, err
	}
	if err := mw.WriteField("asset_type", toUtokenAssetType(mediaType)); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) != "" {
		if err := mw.WriteField("name", strings.TrimSpace(name)); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	resp, err := b.doUserAuthRequestWithClient(ctx, b.uploadHTTPClient(), http.MethodPost, "/pg/source-assets/upload", mw.FormDataContentType(), buf.Bytes())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("utoken upload source-asset returned %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}

	var created utokenSourceAsset
	if err := json.Unmarshal(rawBody, &created); err != nil {
		return nil, fmt.Errorf("decode uploaded source asset: %w", err)
	}
	return &SourceAssetItem{
		ID:           strconv.FormatInt(created.ID, 10),
		Name:         created.Name,
		MediaType:    normalizeSourceAssetMediaType(created.AssetType),
		ThumbnailURL: created.SourceURL,
		SourceURL:    created.SourceURL,
		FileSize:     created.FileSize,
		Status:       created.Status,
		CreatedAt:    string(created.CreatedAt),
	}, nil
}

func (b *Bridge) DownloadSourceAsset(ctx context.Context, sourceURL, preferredName string) ([]byte, string, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, "", "", errors.New("invalid sourceUrl")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", "", err
	}
	resp, err := b.tokenHTTPClient().Do(req)
	if err != nil {
		return nil, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("download source asset returned %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSourceAssetDownload+1))
	if err != nil {
		return nil, "", "", err
	}
	if len(data) > maxSourceAssetDownload {
		return nil, "", "", errors.New("云端源素材大小超过 100MB 限制，无法导入")
	}

	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	filename := strings.TrimSpace(preferredName)
	if filename == "" {
		filename = path.Base(parsed.Path)
	}
	if filename == "" || filename == "." || filename == "/" {
		exts, _ := mime.ExtensionsByType(contentType)
		ext := ""
		if len(exts) > 0 {
			ext = exts[0]
		}
		filename = "source-asset" + ext
	}
	return data, contentType, filename, nil
}

func isLoopbackHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return false
	}
	hostname, _, err := net.SplitHostPort(trimmed)
	if err != nil {
		hostname = strings.TrimPrefix(strings.TrimSuffix(trimmed, "]"), "[")
	}
	if strings.EqualFold(hostname, "localhost") {
		return true
	}
	ip := net.ParseIP(hostname)
	return ip != nil && ip.IsLoopback()
}

func isAllowedSourceImageMediaType(mediaType string) bool {
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func normalizeLocalResourcePath(raw string) (string, bool) {
	if strings.Contains(raw, "..") {
		return "", false
	}
	cleaned := path.Clean(raw)
	if strings.HasPrefix(cleaned, "/api/resources/") {
		return cleaned, true
	}
	if strings.HasPrefix(cleaned, "/beeftv/app/api/resources/") {
		if idx := strings.Index(cleaned, "/api/resources/"); idx > 0 {
			return cleaned[idx:], true
		}
	}
	return "", false
}

// RegisterSourceAssetRoutes mounts /api/yundashi/source-assets/* routes when yundashi.Active() is true.
func RegisterSourceAssetRoutes(api gin.IRouter, b *Bridge) {
	if b == nil {
		return
	}
	api.GET("/yundashi/source-assets", func(c *gin.Context) {
		startIdx, _ := strconv.Atoi(c.Query("start_idx"))
		result, err := b.ListSourceAssets(c.Request.Context(), startIdx, c.Query("type"), c.Query("keyword"))
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": result, "msg": "ok"})
	})

	api.POST("/yundashi/source-assets/import", func(c *gin.Context) {
		var req struct {
			SourceURL string `json:"sourceUrl"`
			Name      string `json:"name"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "invalid request body"})
			return
		}
		data, contentType, filename, err := b.DownloadSourceAsset(c.Request.Context(), req.SourceURL, req.Name)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"code": 0,
			"data": gin.H{
				"dataBase64":  base64.StdEncoding.EncodeToString(data),
				"contentType": contentType,
				"filename":    filename,
				"size":        len(data),
			},
			"msg": "ok",
		})
	})

	api.POST("/yundashi/source-assets/import-local", func(c *gin.Context) {
		if !b.isAuthenticated() {
			c.JSON(http.StatusUnauthorized, gin.H{"code": http.StatusUnauthorized, "msg": "请先登录账号后再存入云端素材库"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, int64(base64.StdEncoding.EncodedLen(maxSourceAssetUpload))+1<<20)
		var req struct {
			URL        string `json:"url"`
			StorageKey string `json:"storageKey"`
			Name       string `json:"name"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "请求参数格式错误"})
			return
		}
		rawURL := strings.TrimSpace(req.URL)
		storageKey := strings.TrimSpace(req.StorageKey)

		readStart := time.Now()
		var data []byte
		var contentType string
		var filename string
		var err error

		switch {
		case strings.HasPrefix(strings.ToLower(rawURL), "data:"):
			commaIdx := strings.IndexByte(rawURL, ',')
			if commaIdx < 0 {
				c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "无效的 data URL"})
				return
			}
			meta := rawURL[5:commaIdx]
			if semiIdx := strings.IndexByte(meta, ';'); semiIdx >= 0 {
				contentType = strings.TrimSpace(meta[:semiIdx])
			} else {
				contentType = strings.TrimSpace(meta)
			}
			payload := rawURL[commaIdx+1:]
			if len(payload) > base64.StdEncoding.EncodedLen(maxSourceAssetUpload) {
				c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "图片大小超过 100MB 限制"})
				return
			}
			data, err = base64.StdEncoding.DecodeString(payload)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "图片 Base64 解码失败"})
				return
			}
			filename = strings.TrimSpace(req.Name)
		case strings.HasPrefix(strings.ToLower(rawURL), "http://") || strings.HasPrefix(strings.ToLower(rawURL), "https://"):
			if parsed, parseErr := url.Parse(rawURL); parseErr == nil && isLoopbackHost(parsed.Host) {
				normPath, pathOK := normalizeLocalResourcePath(parsed.Path)
				if !pathOK || !isLoopbackHost(c.Request.Host) {
					c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "仅支持读取同源 /api/resources/ 本地资源"})
					return
				}
				targetURL := "http://" + c.Request.Host + normPath
				if parsed.RawQuery != "" {
					targetURL += "?" + parsed.RawQuery
				}
				localReq, reqErr := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, targetURL, nil)
				if reqErr != nil {
					c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "构建本地资源请求失败"})
					return
				}
				for _, h := range []string{"Authorization", "Cookie", "X-Owner-Token", "X-Desktop-Token", "Origin"} {
					if v := c.Request.Header.Get(h); v != "" {
						localReq.Header.Set(h, v)
					}
				}
				localResp, doErr := b.tokenHTTPClient().Do(localReq)
				if doErr != nil {
					c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": "读取本地图片失败：" + doErr.Error()})
					return
				}
				defer localResp.Body.Close()
				if localResp.StatusCode < 200 || localResp.StatusCode >= 300 {
					c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": fmt.Sprintf("读取本地图片失败（HTTP %d）", localResp.StatusCode)})
					return
				}
				data, err = io.ReadAll(io.LimitReader(localResp.Body, maxSourceAssetUpload+1))
				if err != nil {
					c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": "读取本地图片流失败"})
					return
				}
				contentType = strings.TrimSpace(localResp.Header.Get("Content-Type"))
				filename = strings.TrimSpace(req.Name)
			} else {
				data, contentType, filename, err = b.DownloadSourceAsset(c.Request.Context(), rawURL, req.Name)
				if err != nil {
					c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": "读取图片失败：" + err.Error()})
					return
				}
			}
		case strings.HasPrefix(rawURL, "/") || strings.HasPrefix(storageKey, "resource:"):
			relPath := rawURL
			if strings.HasPrefix(relPath, "/") {
				normPath, ok := normalizeLocalResourcePath(relPath)
				if !ok {
					c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "仅支持读取 /api/resources/ 本地资源"})
					return
				}
				relPath = normPath
			} else {
				resID := strings.TrimPrefix(storageKey, "resource:")
				relPath = "/api/resources/" + url.PathEscape(resID) + "/file"
			}
			if !isLoopbackHost(c.Request.Host) {
				c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "仅支持从本地服务读取资源"})
				return
			}
			localReq, reqErr := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, "http://"+c.Request.Host+relPath, nil)
			if reqErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "构建本地资源请求失败"})
				return
			}
			for _, h := range []string{"Authorization", "Cookie", "X-Owner-Token", "X-Desktop-Token", "Origin"} {
				if v := c.Request.Header.Get(h); v != "" {
					localReq.Header.Set(h, v)
				}
			}
			localResp, doErr := b.tokenHTTPClient().Do(localReq)
			if doErr != nil {
				c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": "读取本地图片失败：" + doErr.Error()})
				return
			}
			defer localResp.Body.Close()
			if localResp.StatusCode < 200 || localResp.StatusCode >= 300 {
				c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": fmt.Sprintf("读取本地图片失败（HTTP %d）", localResp.StatusCode)})
				return
			}
			data, err = io.ReadAll(io.LimitReader(localResp.Body, maxSourceAssetUpload+1))
			if err != nil {
				c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": "读取本地图片流失败"})
				return
			}
			contentType = strings.TrimSpace(localResp.Header.Get("Content-Type"))
			filename = strings.TrimSpace(req.Name)
		default:
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "缺少有效的图片地址或本地资源标识"})
			return
		}

		if len(data) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "图片内容为空"})
			return
		}
		if len(data) > maxSourceAssetUpload {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "文件大小超过 100MB 限制，请压缩后重试"})
			return
		}
		mediaType, _, parseErr := mime.ParseMediaType(contentType)
		if parseErr != nil {
			mediaType = strings.ToLower(strings.TrimSpace(contentType))
		}
		if mediaType == "" || mediaType == "application/octet-stream" {
			detected := http.DetectContentType(data)
			if parsed, _, err := mime.ParseMediaType(detected); err == nil {
				mediaType = parsed
			} else {
				mediaType = strings.ToLower(strings.TrimSpace(detected))
			}
		}
		if mediaType == "image/jpg" {
			mediaType = "image/jpeg"
		}
		if !isAllowedSourceImageMediaType(mediaType) {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "仅支持 PNG、JPEG、WebP、GIF 格式图片存入云端素材库"})
			return
		}
		if filename == "" {
			filename = "image"
		}
		if path.Ext(filename) == "" {
			exts, _ := mime.ExtensionsByType(mediaType)
			if len(exts) > 0 {
				filename += exts[0]
			} else {
				filename += ".png"
			}
		}

		readDur := time.Since(readStart)
		shaStart := time.Now()
		sum := sha256.Sum256(data)
		fileSHA256 := hex.EncodeToString(sum[:])
		shaDur := time.Since(shaStart)

		uploadStart := time.Now()
		item, err := b.UploadSourceAsset(c.Request.Context(), filename, "image", req.Name, data)
		uploadDur := time.Since(uploadStart)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": "上传到云端素材库失败：" + err.Error()})
			return
		}
		log.Printf("[yundashi] import-local timing: read=%dms sha=%dms upload=%dms bytes=%d",
			readDur.Milliseconds(), shaDur.Milliseconds(), uploadDur.Milliseconds(), len(data))
		b.rememberSourceAssetSHA256(item.ID, fileSHA256)
		c.JSON(http.StatusOK, gin.H{
			"code": 0,
			"data": gin.H{
				"sourceAssetId": item.ID,
				"url":           item.SourceURL,
				"sha256":        fileSHA256,
				"item":          item,
			},
			"msg": "ok",
		})
	})

	api.POST("/yundashi/source-assets/upload", func(c *gin.Context) {
		file, header, err := c.Request.FormFile("file")
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "missing file"})
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxSourceAssetUpload+1))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": err.Error()})
			return
		}
		if len(data) > maxSourceAssetUpload {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": "文件大小超过 100MB 限制，请压缩后重试"})
			return
		}
		item, err := b.UploadSourceAsset(c.Request.Context(), header.Filename, c.PostForm("asset_type"), c.PostForm("name"), data)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": err.Error()})
			return
		}
		sum := sha256.Sum256(data)
		b.rememberSourceAssetSHA256(item.ID, hex.EncodeToString(sum[:]))
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": item, "msg": "ok"})
	})

	registerCanvasToolRoutes(api, b)
	registerArkAssetRoutes(api, b)
	registerPromptTemplateRoutes(api, b)
	registerUpdateRoutes(api, b)
	registerPointsRoutes(api, b)
}

func (b *Bridge) isAuthenticated() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.session != nil
}
