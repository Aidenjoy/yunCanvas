package yundashi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

type DirectorProjectItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	Thumbnail string `json:"thumbnail"`
}

type DirectorProjectsResult struct {
	Authenticated bool                  `json:"authenticated"`
	Reason        string                `json:"reason,omitempty"`
	Items         []DirectorProjectItem `json:"items"`
}

type DirectorAssetItem struct {
	ID           string `json:"id"`
	ProjectID    string `json:"projectId"`
	Category     string `json:"category"` // "character" | "scene" | "prop"
	Name         string `json:"name"`
	Subtitle     string `json:"subtitle"`
	Prompt       string `json:"prompt"`
	ThumbnailURL string `json:"thumbnailUrl"`
	SourceURL    string `json:"sourceUrl"`
	CreatedAt    int64  `json:"createdAt"`
}

type DirectorAssetsResult struct {
	Authenticated bool                `json:"authenticated"`
	Reason        string              `json:"reason,omitempty"`
	Items         []DirectorAssetItem `json:"items"`
}

type directorEnvelope[T any] struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		List []T `json:"list"`
	} `json:"data"`
}

type utokenDirectorProject struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	Thumbnail string `json:"thumbnail"`
}

type utokenDirectorCharacter struct {
	ID        int    `json:"id"`
	ProjectID int    `json:"projectId"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Prompt    string `json:"prompt"`
	ImageURL  string `json:"imageUrl"`
	CreatedAt int64  `json:"createdAt"`
}

type utokenDirectorScene struct {
	ID        int    `json:"id"`
	ProjectID int    `json:"projectId"`
	Location  string `json:"location"`
	Time      string `json:"time"`
	Prompt    string `json:"prompt"`
	ImageURL  string `json:"imageUrl"`
	CreatedAt int64  `json:"createdAt"`
}

type utokenDirectorProp struct {
	ID        int    `json:"id"`
	ProjectID int    `json:"projectId"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Prompt    string `json:"prompt"`
	ImageURL  string `json:"imageUrl"`
	CreatedAt int64  `json:"createdAt"`
}

func (b *Bridge) isAuthenticated() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.session != nil
}

func (b *Bridge) fetchDirectorJSON(ctx context.Context, reqPath string, out any) (bool, error) {
	resp, err := b.doUserAuthRequest(ctx, http.MethodGet, reqPath, "", nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return false, nil
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return true, fmt.Errorf("read director response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return true, fmt.Errorf("utoken %s returned %d: %s", reqPath, resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}
	if err := json.Unmarshal(rawBody, out); err != nil {
		return true, fmt.Errorf("decode %s: %w", reqPath, err)
	}
	return true, nil
}

func (b *Bridge) ListDirectorProjects(ctx context.Context) (*DirectorProjectsResult, error) {
	if !b.isAuthenticated() {
		return &DirectorProjectsResult{Authenticated: false, Reason: "unauthenticated", Items: []DirectorProjectItem{}}, nil
	}
	var env directorEnvelope[utokenDirectorProject]
	authed, err := b.fetchDirectorJSON(ctx, "/api/director/project/list?p=1&page_size=50", &env)
	if err != nil {
		return nil, err
	}
	if !authed {
		return &DirectorProjectsResult{Authenticated: false, Reason: "unauthenticated", Items: []DirectorProjectItem{}}, nil
	}
	items := make([]DirectorProjectItem, 0, len(env.Data.List))
	for _, p := range env.Data.List {
		items = append(items, DirectorProjectItem{
			ID:        strconv.Itoa(p.ID),
			Title:     p.Title,
			Category:  p.Category,
			Thumbnail: p.Thumbnail,
		})
	}
	return &DirectorProjectsResult{Authenticated: true, Items: items}, nil
}

func (b *Bridge) ListDirectorAssets(ctx context.Context, projectID, category, keyword string) (*DirectorAssetsResult, error) {
	if !b.isAuthenticated() {
		return &DirectorAssetsResult{Authenticated: false, Reason: "unauthenticated", Items: []DirectorAssetItem{}}, nil
	}

	wantCat := strings.ToLower(strings.TrimSpace(category))
	wantKW := strings.ToLower(strings.TrimSpace(keyword))
	q := url.Values{}
	q.Set("p", "1")
	q.Set("page_size", "100")
	if strings.TrimSpace(projectID) != "" {
		q.Set("projectId", strings.TrimSpace(projectID))
	}
	qs := q.Encode()

	var items []DirectorAssetItem
	matchesKW := func(name, prompt string) bool {
		if wantKW == "" {
			return true
		}
		return strings.Contains(strings.ToLower(name), wantKW) || strings.Contains(strings.ToLower(prompt), wantKW)
	}

	if wantCat == "" || wantCat == "all" || wantCat == "character" {
		var env directorEnvelope[utokenDirectorCharacter]
		authed, err := b.fetchDirectorJSON(ctx, "/api/director/character/list?"+qs, &env)
		if err != nil {
			return nil, err
		}
		if !authed {
			return &DirectorAssetsResult{Authenticated: false, Reason: "unauthenticated", Items: []DirectorAssetItem{}}, nil
		}
		for _, c := range env.Data.List {
			if strings.TrimSpace(c.ImageURL) == "" || !matchesKW(c.Name, c.Prompt) {
				continue
			}
			items = append(items, DirectorAssetItem{
				ID:           "character:" + strconv.Itoa(c.ID),
				ProjectID:    strconv.Itoa(c.ProjectID),
				Category:     "character",
				Name:         c.Name,
				Subtitle:     c.Role,
				Prompt:       c.Prompt,
				ThumbnailURL: c.ImageURL,
				SourceURL:    c.ImageURL,
				CreatedAt:    c.CreatedAt,
			})
		}
	}

	if wantCat == "" || wantCat == "all" || wantCat == "scene" {
		var env directorEnvelope[utokenDirectorScene]
		authed, err := b.fetchDirectorJSON(ctx, "/api/director/scene/list?"+qs, &env)
		if err != nil {
			return nil, err
		}
		if !authed {
			return &DirectorAssetsResult{Authenticated: false, Reason: "unauthenticated", Items: []DirectorAssetItem{}}, nil
		}
		for _, s := range env.Data.List {
			name := strings.TrimSpace(s.Location)
			if strings.TrimSpace(s.Time) != "" {
				name = name + " (" + strings.TrimSpace(s.Time) + ")"
			}
			if strings.TrimSpace(s.ImageURL) == "" || !matchesKW(name, s.Prompt) {
				continue
			}
			items = append(items, DirectorAssetItem{
				ID:           "scene:" + strconv.Itoa(s.ID),
				ProjectID:    strconv.Itoa(s.ProjectID),
				Category:     "scene",
				Name:         name,
				Subtitle:     s.Time,
				Prompt:       s.Prompt,
				ThumbnailURL: s.ImageURL,
				SourceURL:    s.ImageURL,
				CreatedAt:    s.CreatedAt,
			})
		}
	}

	if wantCat == "" || wantCat == "all" || wantCat == "prop" {
		var env directorEnvelope[utokenDirectorProp]
		authed, err := b.fetchDirectorJSON(ctx, "/api/director/prop/list?"+qs, &env)
		if err != nil {
			return nil, err
		}
		if !authed {
			return &DirectorAssetsResult{Authenticated: false, Reason: "unauthenticated", Items: []DirectorAssetItem{}}, nil
		}
		for _, p := range env.Data.List {
			if strings.TrimSpace(p.ImageURL) == "" || !matchesKW(p.Name, p.Prompt) {
				continue
			}
			items = append(items, DirectorAssetItem{
				ID:           "prop:" + strconv.Itoa(p.ID),
				ProjectID:    strconv.Itoa(p.ProjectID),
				Category:     "prop",
				Name:         p.Name,
				Subtitle:     p.Type,
				Prompt:       p.Prompt,
				ThumbnailURL: p.ImageURL,
				SourceURL:    p.ImageURL,
				CreatedAt:    p.CreatedAt,
			})
		}
	}

	if items == nil {
		items = []DirectorAssetItem{}
	}
	return &DirectorAssetsResult{Authenticated: true, Items: items}, nil
}

func registerDirectorAssetRoutes(api gin.IRouter, b *Bridge) {
	api.GET("/yundashi/director/projects", func(c *gin.Context) {
		res, err := b.ListDirectorProjects(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": res, "msg": "ok"})
	})

	api.GET("/yundashi/director/assets", func(c *gin.Context) {
		res, err := b.ListDirectorAssets(c.Request.Context(), c.Query("project_id"), c.Query("category"), c.Query("keyword"))
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": res, "msg": "ok"})
	})

	api.POST("/yundashi/director/assets/import", func(c *gin.Context) {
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

	api.GET("/yundashi/director/assets/proxy", func(c *gin.Context) {
		data, contentType, _, err := b.DownloadSourceAsset(c.Request.Context(), c.Query("url"), "")
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": err.Error()})
			return
		}
		lowerCT := strings.ToLower(strings.TrimSpace(contentType))
		if !strings.HasPrefix(lowerCT, "image/") && !strings.HasPrefix(lowerCT, "video/") && !strings.HasPrefix(lowerCT, "audio/") {
			c.JSON(http.StatusUnsupportedMediaType, gin.H{"code": http.StatusUnsupportedMediaType, "msg": "unsupported media content-type"})
			return
		}
		c.Data(http.StatusOK, contentType, data)
	})
}
