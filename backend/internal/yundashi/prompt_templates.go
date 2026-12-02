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

	"github.com/gin-gonic/gin"
)

type PromptTemplateItem struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Content     string   `json:"content"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Visibility  string   `json:"visibility"`
	UseCount    int      `json:"useCount"`
	UpdatedAt   int64    `json:"updatedAt"`
}

type PromptTemplatesResult struct {
	Authenticated bool                 `json:"authenticated"`
	Reason        string               `json:"reason,omitempty"`
	Items         []PromptTemplateItem `json:"items"`
	Total         int                  `json:"total"`
	Page          int                  `json:"page"`
	PageSize      int                  `json:"pageSize"`
}

type utokenPromptTemplate struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	Content     string `json:"content"`
	Description string `json:"description"`
	Tags        string `json:"tags"`
	Visibility  string `json:"visibility"`
	UseCount    int    `json:"useCount"`
	UpdatedAt   int64  `json:"updatedAt"`
}

func splitPromptTags(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (b *Bridge) ListPromptTemplates(ctx context.Context, page, pageSize int, scope, tag, keyword string) (*PromptTemplatesResult, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if !b.isAuthenticated() {
		return &PromptTemplatesResult{
			Authenticated: false,
			Reason:        "unauthenticated",
			Items:         []PromptTemplateItem{},
			Total:         0,
			Page:          page,
			PageSize:      pageSize,
		}, nil
	}

	q := url.Values{}
	q.Set("p", strconv.Itoa(page))
	q.Set("page_size", strconv.Itoa(pageSize))
	if s := strings.TrimSpace(scope); s != "" && s != "all" {
		q.Set("visibility", s)
	}
	if t := strings.TrimSpace(tag); t != "" {
		q.Set("tag", t)
	}
	if kw := strings.TrimSpace(keyword); kw != "" {
		q.Set("keyword", kw)
	}

	reqPath := "/api/prompt/?" + q.Encode()
	resp, err := b.doUserAuthRequest(ctx, http.MethodGet, reqPath, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return &PromptTemplatesResult{
			Authenticated: false,
			Reason:        "unauthenticated",
			Items:         []PromptTemplateItem{},
			Total:         0,
			Page:          page,
			PageSize:      pageSize,
		}, nil
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("utoken /api/prompt/ returned %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}

	var env struct {
		Success bool `json:"success"`
		Data    struct {
			Items    []utokenPromptTemplate `json:"items"`
			List     []utokenPromptTemplate `json:"list"`
			Total    int                    `json:"total"`
			Page     int                    `json:"page"`
			PageSize int                    `json:"pageSize"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return nil, err
	}
	rawItems := env.Data.Items
	if len(rawItems) == 0 {
		rawItems = env.Data.List
	}
	items := make([]PromptTemplateItem, 0, len(rawItems))
	for _, r := range rawItems {
		items = append(items, PromptTemplateItem{
			ID:          strconv.Itoa(r.ID),
			Title:       r.Title,
			Content:     r.Content,
			Description: r.Description,
			Tags:        splitPromptTags(r.Tags),
			Visibility:  r.Visibility,
			UseCount:    r.UseCount,
			UpdatedAt:   r.UpdatedAt,
		})
	}
	return &PromptTemplatesResult{
		Authenticated: true,
		Items:         items,
		Total:         env.Data.Total,
		Page:          page,
		PageSize:      pageSize,
	}, nil
}

func registerPromptTemplateRoutes(api gin.IRouter, b *Bridge) {
	api.GET("/yundashi/prompts", func(c *gin.Context) {
		page, _ := strconv.Atoi(c.Query("page"))
		pageSize, _ := strconv.Atoi(c.Query("page_size"))
		res, err := b.ListPromptTemplates(c.Request.Context(), page, pageSize, c.Query("scope"), c.Query("tag"), c.Query("keyword"))
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": res, "msg": "ok"})
	})
}
