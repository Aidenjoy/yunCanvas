package yundashi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	desktopEditProjectTitle = "__yuncanvas_desktop_edit__"
	maxDirectorUploadBytes  = 200 << 20 // 200MB
)

var errDirectorUploadTooLarge = errors.New("director upload exceeds max size")

var globalDesktopEditEpisodeCache = &canvasDraftCacheEntry{
	projects: make(map[string]cachedProjectEntry),
}

func (b *Bridge) ensureDesktopEditEpisodeID(ctx context.Context) (int, error) {
	cacheKey := b.draftCacheKey()
	if cacheKey != "" {
		if id, ok := globalDesktopEditEpisodeCache.get(cacheKey); ok {
			return id, nil
		}
	}

	var projList struct {
		List []struct {
			ID    int    `json:"id"`
			Title string `json:"title"`
		} `json:"list"`
	}
	if err := b.doCanvasJSON(ctx, http.MethodGet, "/api/director/project/list?p=1&page_size=50", nil, &projList); err != nil {
		return 0, err
	}
	var projectID int
	for _, p := range projList.List {
		if p.Title == desktopEditProjectTitle && p.ID > 0 {
			projectID = p.ID
			break
		}
	}
	if projectID <= 0 {
		var createdProj struct {
			ID int `json:"id"`
		}
		if err := b.doCanvasJSON(ctx, http.MethodPost, "/api/director/project", map[string]string{
			"title":    desktopEditProjectTitle,
			"category": "drama",
		}, &createdProj); err != nil {
			return 0, err
		}
		projectID = createdProj.ID
	}
	if projectID <= 0 {
		return 0, &canvasToolError{Status: http.StatusBadGateway, Code: "EDIT_PROJECT_FAILED", Message: "创建云端默认剪辑项目失败"}
	}

	q := url.Values{}
	q.Set("projectId", strconv.Itoa(projectID))
	q.Set("p", "1")
	q.Set("page_size", "20")
	var epList struct {
		List []struct {
			ID int `json:"id"`
		} `json:"list"`
	}
	if err := b.doCanvasJSON(ctx, http.MethodGet, "/api/director/episode/list?"+q.Encode(), nil, &epList); err != nil {
		return 0, err
	}
	var episodeID int
	if len(epList.List) > 0 && epList.List[0].ID > 0 {
		episodeID = epList.List[0].ID
	} else {
		var createdEp struct {
			ID int `json:"id"`
		}
		if err := b.doCanvasJSON(ctx, http.MethodPost, "/api/director/episode", map[string]any{
			"projectId":     projectID,
			"episodeNumber": 1,
			"title":         desktopEditProjectTitle,
			"content":       "桌面端云剪辑默认分集",
		}, &createdEp); err != nil {
			return 0, err
		}
		episodeID = createdEp.ID
	}
	if episodeID <= 0 {
		return 0, &canvasToolError{Status: http.StatusBadGateway, Code: "EDIT_EPISODE_FAILED", Message: "创建云端默认剪辑分集失败"}
	}
	if cacheKey != "" {
		globalDesktopEditEpisodeCache.set(cacheKey, episodeID)
	}
	return episodeID, nil
}

func (b *Bridge) UploadDirectorMedia(ctx context.Context, fileHeader *multipart.FileHeader, projectID string) (string, error) {
	if !b.isAuthenticated() {
		return "", &canvasToolError{
			Status:  http.StatusUnauthorized,
			Code:    "UNAUTHENTICATED",
			Message: "请先登录账号后再上传素材",
		}
	}
	if fileHeader.Size > maxDirectorUploadBytes {
		return "", &canvasToolError{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "FILE_TOO_LARGE",
			Message: "上传文件大小不能超过 200MB",
		}
	}
	src, err := fileHeader.Open()
	if err != nil {
		return "", &canvasToolError{Status: http.StatusBadRequest, Code: "INVALID_FILE", Message: "无法读取上传文件"}
	}
	defer src.Close()

	// Precompute boundary once so Content-Type matches each streaming attempt.
	probeWriter := multipart.NewWriter(io.Discard)
	boundary := probeWriter.Boundary()
	contentType := "multipart/form-data; boundary=" + boundary

	bodyFactory := func() (io.Reader, error) {
		if _, seekErr := src.Seek(0, io.SeekStart); seekErr != nil {
			return nil, seekErr
		}
		pr, pw := io.Pipe()
		go func() {
			mw := multipart.NewWriter(pw)
			_ = mw.SetBoundary(boundary)
			part, partErr := mw.CreateFormFile("file", fileHeader.Filename)
			if partErr != nil {
				_ = pw.CloseWithError(partErr)
				return
			}
			n, copyErr := io.Copy(part, io.LimitReader(src, maxDirectorUploadBytes+1))
			if copyErr != nil {
				_ = pw.CloseWithError(copyErr)
				return
			}
			if n > maxDirectorUploadBytes {
				_ = pw.CloseWithError(errDirectorUploadTooLarge)
				return
			}
			if strings.TrimSpace(projectID) != "" {
				if fieldErr := mw.WriteField("projectId", strings.TrimSpace(projectID)); fieldErr != nil {
					_ = pw.CloseWithError(fieldErr)
					return
				}
			}
			if closeErr := mw.Close(); closeErr != nil {
				_ = pw.CloseWithError(closeErr)
				return
			}
			_ = pw.Close()
		}()
		return pr, nil
	}

	resp, err := b.doUserAuthRequestWithOptions(ctx, b.uploadHTTPClient(), http.MethodPost, "/api/director/upload", contentType, bodyFactory, nil)
	if err != nil {
		if errors.Is(err, errDirectorUploadTooLarge) {
			return "", &canvasToolError{
				Status:  http.StatusRequestEntityTooLarge,
				Code:    "FILE_TOO_LARGE",
				Message: "上传文件大小不能超过 200MB",
			}
		}
		return "", &canvasToolError{Status: http.StatusBadGateway, Code: "UPSTREAM_UNREACHABLE", Message: "上传素材到云端失败，请稍后重试"}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return "", mapCanvasUpstreamError(http.StatusUnauthorized, "")
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", &canvasToolError{Status: http.StatusBadGateway, Code: "UPSTREAM_READ_ERROR", Message: "读取上传响应失败"}
	}
	var env canvasEnvelope[struct {
		URL string `json:"url"`
	}]
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return "", mapCanvasUpstreamError(resp.StatusCode, "")
	}
	if resp.StatusCode != http.StatusOK || !env.Success || strings.TrimSpace(env.Data.URL) == "" {
		return "", mapCanvasUpstreamError(resp.StatusCode, env.Message)
	}
	return env.Data.URL, nil
}

func registerDirectorEditRoutes(api gin.IRouter, b *Bridge) {
	api.POST("/yundashi/director/upload", func(c *gin.Context) {
		fileHeader, err := c.FormFile("file")
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "errorCode": "MISSING_FILE", "msg": "请选择要上传的文件"})
			return
		}
		uploadedURL, err := b.UploadDirectorMedia(c.Request.Context(), fileHeader, c.PostForm("projectId"))
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"url": uploadedURL}, "msg": "ok"})
	})

	api.GET("/yundashi/director/edit/project", func(c *gin.Context) {
		epID, _ := strconv.Atoi(c.Query("episodeId"))
		if epID <= 0 {
			var err error
			epID, err = b.ensureDesktopEditEpisodeID(c.Request.Context())
			if err != nil {
				writeCanvasToolError(c, err)
				return
			}
		}
		data, err := b.doDirectorProxy(c.Request.Context(), http.MethodGet, "/api/director/edit/project?episodeId="+strconv.Itoa(epID), nil, false, "")
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})

	api.PUT("/yundashi/director/edit/project", func(c *gin.Context) {
		var req struct {
			EpisodeID int    `json:"episodeId"`
			Name      string `json:"name"`
			Timeline  string `json:"timeline"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "errorCode": "INVALID_BODY", "msg": "请求参数格式错误"})
			return
		}
		if req.EpisodeID <= 0 {
			var err error
			req.EpisodeID, err = b.ensureDesktopEditEpisodeID(c.Request.Context())
			if err != nil {
				writeCanvasToolError(c, err)
				return
			}
		}
		payload, _ := json.Marshal(req)
		data, err := b.doDirectorProxy(c.Request.Context(), http.MethodPut, "/api/director/edit/project", payload, false, "")
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})

	api.POST("/yundashi/director/edit/render", func(c *gin.Context) {
		var req struct {
			EpisodeID int `json:"episodeId"`
		}
		_ = c.ShouldBindJSON(&req)
		if req.EpisodeID <= 0 {
			var err error
			req.EpisodeID, err = b.ensureDesktopEditEpisodeID(c.Request.Context())
			if err != nil {
				writeCanvasToolError(c, err)
				return
			}
		}
		payload, _ := json.Marshal(req)
		data, err := b.doDirectorProxy(c.Request.Context(), http.MethodPost, "/api/director/edit/render", payload, true, c.GetHeader("Idempotency-Key"))
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})

	api.GET("/yundashi/director/edit/renderProgress", proxyDirectorRoute(b, http.MethodGet, "/api/director/edit/renderProgress", false))

	api.POST("/yundashi/director/edit/subtitleCorrect", func(c *gin.Context) {
		var req struct {
			EpisodeID int             `json:"episodeId"`
			Subtitles json.RawMessage `json:"subtitles"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "errorCode": "INVALID_BODY", "msg": "请求参数格式错误"})
			return
		}
		if req.EpisodeID <= 0 {
			var err error
			req.EpisodeID, err = b.ensureDesktopEditEpisodeID(c.Request.Context())
			if err != nil {
				writeCanvasToolError(c, err)
				return
			}
		}
		payload, _ := json.Marshal(req)
		data, err := b.doDirectorProxy(c.Request.Context(), http.MethodPost, "/api/director/edit/subtitleCorrect", payload, false, "")
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": data, "msg": "ok"})
	})
}
