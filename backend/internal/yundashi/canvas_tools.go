package yundashi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	desktopDraftProjectTitle = "__yuncanvas_desktop_draft__"
	canvasPromptMaxBytes     = 8000
	draftCacheTTL            = 30 * time.Minute
)

type canvasToolError struct {
	Status  int
	Code    string
	Message string
}

func (e *canvasToolError) Error() string {
	return e.Message
}

type cachedProjectEntry struct {
	id        int
	expiresAt time.Time
}

type canvasDraftCacheEntry struct {
	mu       sync.Mutex
	projects map[string]cachedProjectEntry
}

var globalCanvasDraftCache = &canvasDraftCacheEntry{
	projects: make(map[string]cachedProjectEntry),
}

func (c *canvasDraftCacheEntry) get(key string) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.projects[key]
	if !ok || entry.id <= 0 || time.Now().After(entry.expiresAt) {
		delete(c.projects, key)
		return 0, false
	}
	return entry.id, true
}

func (c *canvasDraftCacheEntry) set(key string, id int) {
	if id <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.projects[key] = cachedProjectEntry{
		id:        id,
		expiresAt: time.Now().Add(draftCacheTTL),
	}
}

func (c *canvasDraftCacheEntry) del(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.projects, key)
}

func (b *Bridge) draftCacheKey() string {
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil {
		return ""
	}
	return fmt.Sprintf("%s:%d", b.utokenURL(""), sess.UserID)
}

type canvasEnvelope[T any] struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

type CanvasPromptOptimizeResult struct {
	Prompt string `json:"prompt"`
}

type CanvasScriptShot struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Dialogue    string `json:"dialogue"`
	Narration   string `json:"narration"`
	Duration    int    `json:"duration"`
}

type CanvasScriptSplitResult struct {
	Shots []CanvasScriptShot `json:"shots"`
}

type CanvasDraftNode struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	Prompt  string `json:"prompt"`
	Content string `json:"content"`
}

type CanvasDraftConnection struct {
	From int `json:"from"`
	To   int `json:"to"`
}

type CanvasAgentDraftResult struct {
	Nodes       []CanvasDraftNode       `json:"nodes"`
	Connections []CanvasDraftConnection `json:"connections"`
}

func mapCanvasUpstreamError(status int, rawMsg string) *canvasToolError {
	msg := strings.TrimSpace(rawMsg)
	lower := strings.ToLower(msg)
	if status == http.StatusUnauthorized || strings.Contains(lower, "unauthorized") || strings.Contains(msg, "未登录") {
		return &canvasToolError{
			Status:  http.StatusUnauthorized,
			Code:    "UNAUTHENTICATED",
			Message: "请先登录账号后再使用 AI 快捷工具",
		}
	}
	if strings.Contains(msg, "余额") || strings.Contains(msg, "额度") || strings.Contains(lower, "quota") || strings.Contains(lower, "insufficient") {
		return &canvasToolError{
			Status:  http.StatusPaymentRequired,
			Code:    "INSUFFICIENT_QUOTA",
			Message: "账户余额不足，请先充值后再试",
		}
	}
	if strings.Contains(msg, "文本模型") || strings.Contains(lower, "textmodel") || strings.Contains(lower, "text_model") || strings.Contains(msg, "未配置模型") {
		return &canvasToolError{
			Status:  http.StatusPreconditionFailed,
			Code:    "TEXT_MODEL_NOT_CONFIGURED",
			Message: "尚未配置云导演文本模型，请先在云导演设置中配置文本模型",
		}
	}
	if msg == "" {
		msg = fmt.Sprintf("云端服务请求失败（HTTP %d）", status)
	}
	return &canvasToolError{
		Status:  http.StatusBadGateway,
		Code:    "UPSTREAM_ERROR",
		Message: msg,
	}
}

func (b *Bridge) doCanvasJSON(ctx context.Context, method, reqPath string, reqBody any, out any) error {
	if !b.isAuthenticated() {
		return &canvasToolError{
			Status:  http.StatusUnauthorized,
			Code:    "UNAUTHENTICATED",
			Message: "请先登录账号后再使用 AI 快捷工具",
		}
	}
	var bodyBytes []byte
	contentType := ""
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return &canvasToolError{Status: http.StatusBadRequest, Code: "INVALID_REQUEST", Message: "请求参数序列化失败"}
		}
		contentType = "application/json"
	}

	resp, err := b.doUserAuthRequest(ctx, method, reqPath, contentType, bodyBytes)
	if err != nil {
		return &canvasToolError{Status: http.StatusBadGateway, Code: "UPSTREAM_UNREACHABLE", Message: "连接云端服务失败，请稍后重试"}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return mapCanvasUpstreamError(http.StatusUnauthorized, "")
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return &canvasToolError{Status: http.StatusBadGateway, Code: "UPSTREAM_READ_ERROR", Message: "读取云端响应失败"}
	}

	var env canvasEnvelope[json.RawMessage]
	if err := json.Unmarshal(rawBody, &env); err != nil {
		if resp.StatusCode != http.StatusOK {
			return mapCanvasUpstreamError(resp.StatusCode, "")
		}
		return &canvasToolError{Status: http.StatusBadGateway, Code: "UPSTREAM_DECODE_ERROR", Message: "解析云端响应失败"}
	}

	if resp.StatusCode != http.StatusOK || !env.Success {
		return mapCanvasUpstreamError(resp.StatusCode, env.Message)
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return &canvasToolError{Status: http.StatusBadGateway, Code: "UPSTREAM_DECODE_ERROR", Message: "解析云端数据失败"}
		}
	}
	return nil
}

func (b *Bridge) ensureDesktopDraftProjectID(ctx context.Context) (int, error) {
	cacheKey := b.draftCacheKey()
	if cacheKey != "" {
		if id, ok := globalCanvasDraftCache.get(cacheKey); ok {
			return id, nil
		}
	}

	q := url.Values{}
	q.Set("p", "1")
	q.Set("page_size", "50")
	q.Set("keyword", desktopDraftProjectTitle)
	var listRes struct {
		List []struct {
			ID    int    `json:"id"`
			Title string `json:"title"`
		} `json:"list"`
	}
	if err := b.doCanvasJSON(ctx, http.MethodGet, "/api/canvas/project/list?"+q.Encode(), nil, &listRes); err != nil {
		return 0, err
	}
	for _, item := range listRes.List {
		if item.Title == desktopDraftProjectTitle && item.ID > 0 {
			if cacheKey != "" {
				globalCanvasDraftCache.set(cacheKey, item.ID)
			}
			return item.ID, nil
		}
	}

	var created struct {
		ID int `json:"id"`
	}
	if err := b.doCanvasJSON(ctx, http.MethodPost, "/api/canvas/project", map[string]string{
		"title": desktopDraftProjectTitle,
	}, &created); err != nil {
		return 0, err
	}
	if created.ID <= 0 {
		return 0, &canvasToolError{Status: http.StatusBadGateway, Code: "DRAFT_PROJECT_FAILED", Message: "创建云端临时画布项目失败"}
	}
	if cacheKey != "" {
		globalCanvasDraftCache.set(cacheKey, created.ID)
	}
	return created.ID, nil
}

func (b *Bridge) OptimizeCanvasPrompt(ctx context.Context, prompt string) (*CanvasPromptOptimizeResult, error) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "INVALID_PROMPT", Message: "请输入需要优化的提示词"}
	}
	if len(trimmed) > canvasPromptMaxBytes {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "PROMPT_TOO_LONG", Message: "提示词长度不能超过 8000 字节"}
	}
	var res CanvasPromptOptimizeResult
	if err := b.doCanvasJSON(ctx, http.MethodPost, "/api/canvas/prompt/optimize", map[string]string{
		"prompt": trimmed,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (b *Bridge) SplitCanvasScript(ctx context.Context, script string, totalDuration, perShotDuration int) (*CanvasScriptSplitResult, error) {
	trimmed := strings.TrimSpace(script)
	if trimmed == "" {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "INVALID_SCRIPT", Message: "请输入剧本或剧情内容"}
	}
	if len(trimmed) > canvasPromptMaxBytes {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "SCRIPT_TOO_LONG", Message: "剧本内容长度不能超过 8000 字节"}
	}
	if totalDuration < 0 || totalDuration > 3600 {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "INVALID_DURATION", Message: "总时长需在 0~3600 秒之间"}
	}
	if perShotDuration < 0 || perShotDuration > 15 {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "INVALID_DURATION", Message: "单镜时长需在 0~15 秒之间"}
	}
	var res CanvasScriptSplitResult
	if err := b.doCanvasJSON(ctx, http.MethodPost, "/api/canvas/script/split", map[string]any{
		"script":          trimmed,
		"totalDuration":   totalDuration,
		"perShotDuration": perShotDuration,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func isProjectMissingErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "不存在") || strings.Contains(msg, "not found") || strings.Contains(msg, "project") && strings.Contains(msg, "missing")
}

func (b *Bridge) GenerateCanvasAgentDraft(ctx context.Context, prompt string) (*CanvasAgentDraftResult, error) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "INVALID_PROMPT", Message: "请输入创作需求"}
	}
	if len(trimmed) > canvasPromptMaxBytes {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "PROMPT_TOO_LONG", Message: "创作需求长度不能超过 8000 字节"}
	}

	projectID, err := b.ensureDesktopDraftProjectID(ctx)
	if err != nil {
		return nil, err
	}

	var res CanvasAgentDraftResult
	err = b.doCanvasJSON(ctx, http.MethodPost, "/api/canvas/agent/draft", map[string]any{
		"projectId": projectID,
		"prompt":    trimmed,
	}, &res)
	if err != nil && isProjectMissingErr(err) {
		if cacheKey := b.draftCacheKey(); cacheKey != "" {
			globalCanvasDraftCache.del(cacheKey)
		}
		projectID, err = b.ensureDesktopDraftProjectID(ctx)
		if err != nil {
			return nil, err
		}
		err = b.doCanvasJSON(ctx, http.MethodPost, "/api/canvas/agent/draft", map[string]any{
			"projectId": projectID,
			"prompt":    trimmed,
		}, &res)
	}
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func writeCanvasToolError(c *gin.Context, err error) {
	var toolErr *canvasToolError
	if errors.As(err, &toolErr) {
		c.JSON(toolErr.Status, gin.H{
			"code":      toolErr.Status,
			"errorCode": toolErr.Code,
			"msg":       toolErr.Message,
		})
		return
	}
	c.JSON(http.StatusBadGateway, gin.H{
		"code":      http.StatusBadGateway,
		"errorCode": "UPSTREAM_ERROR",
		"msg":       err.Error(),
	})
}

func registerCanvasToolRoutes(api gin.IRouter, b *Bridge) {
	api.POST("/yundashi/canvas/prompt/optimize", func(c *gin.Context) {
		var req struct {
			Prompt string `json:"prompt"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "errorCode": "INVALID_BODY", "msg": "请求参数格式错误"})
			return
		}
		res, err := b.OptimizeCanvasPrompt(c.Request.Context(), req.Prompt)
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": res, "msg": "ok"})
	})

	api.POST("/yundashi/canvas/script/split", func(c *gin.Context) {
		var req struct {
			Script          string `json:"script"`
			TotalDuration   int    `json:"totalDuration"`
			PerShotDuration int    `json:"perShotDuration"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "errorCode": "INVALID_BODY", "msg": "请求参数格式错误"})
			return
		}
		res, err := b.SplitCanvasScript(c.Request.Context(), req.Script, req.TotalDuration, req.PerShotDuration)
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": res, "msg": "ok"})
	})

	api.POST("/yundashi/canvas/agent/draft", func(c *gin.Context) {
		var req struct {
			Prompt string `json:"prompt"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "errorCode": "INVALID_BODY", "msg": "请求参数格式错误"})
			return
		}
		res, err := b.GenerateCanvasAgentDraft(c.Request.Context(), req.Prompt)
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": res, "msg": "ok"})
	})
}
