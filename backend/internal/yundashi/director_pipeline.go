package yundashi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func randomUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		binary.LittleEndian.PutUint64(b[0:8], uint64(time.Now().UnixNano()))
		binary.LittleEndian.PutUint64(b[8:16], uint64(time.Now().UnixNano()^0x5a5a5a5a5a5a5a5a))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (b *Bridge) doDirectorProxy(
	ctx context.Context,
	method, reqPath string,
	rawBody []byte,
	idempotent bool,
	clientIdempotencyKey string,
) (json.RawMessage, error) {
	if !b.isAuthenticated() {
		return nil, &canvasToolError{
			Status:  http.StatusUnauthorized,
			Code:    "UNAUTHENTICATED",
			Message: "请先登录账号后再使用云导演流水线",
		}
	}

	headers := http.Header{}
	if idempotent {
		key := strings.TrimSpace(clientIdempotencyKey)
		if key == "" {
			key = randomUUIDv4()
		}
		headers.Set("Idempotency-Key", key)
	}

	contentType := ""
	if len(rawBody) > 0 {
		contentType = "application/json"
	}

	resp, err := b.doUserAuthRequestWithOptions(ctx, nil, method, reqPath, contentType, func() (io.Reader, error) {
		if len(rawBody) == 0 {
			return nil, nil
		}
		return bytes.NewReader(rawBody), nil
	}, headers)
	if err != nil {
		var toolErr *canvasToolError
		if err.Error() == "not authenticated" {
			return nil, &canvasToolError{
				Status:  http.StatusUnauthorized,
				Code:    "UNAUTHENTICATED",
				Message: "请先登录账号后再使用云导演流水线",
			}
		}
		if ok := AsCanvasToolError(err, &toolErr); ok {
			return nil, toolErr
		}
		return nil, &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "UPSTREAM_UNREACHABLE",
			Message: "连接云端服务失败，请稍后重试",
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, mapCanvasUpstreamError(http.StatusUnauthorized, "")
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "UPSTREAM_READ_ERROR",
			Message: "读取云端响应失败",
		}
	}

	var env canvasEnvelope[json.RawMessage]
	if err := json.Unmarshal(body, &env); err != nil {
		if resp.StatusCode != http.StatusOK {
			return nil, mapCanvasUpstreamError(resp.StatusCode, "")
		}
		return nil, &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "UPSTREAM_DECODE_ERROR",
			Message: "解析云端响应失败",
		}
	}

	if resp.StatusCode != http.StatusOK || !env.Success {
		return nil, mapCanvasUpstreamError(resp.StatusCode, env.Message)
	}
	if len(env.Data) == 0 {
		return json.RawMessage("null"), nil
	}
	return env.Data, nil
}

func AsCanvasToolError(err error, target **canvasToolError) bool {
	if err == nil {
		return false
	}
	if te, ok := err.(*canvasToolError); ok {
		*target = te
		return true
	}
	return false
}

func proxyDirectorRoute(b *Bridge, method, upstreamPath string, idempotent bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		targetPath := upstreamPath
		if rawQuery := c.Request.URL.RawQuery; rawQuery != "" {
			targetPath = upstreamPath + "?" + rawQuery
		}

		var rawBody []byte
		if method != http.MethodGet && c.Request.Body != nil {
			var err error
			rawBody, err = io.ReadAll(io.LimitReader(c.Request.Body, 2<<20))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{
					"code":      http.StatusBadRequest,
					"errorCode": "INVALID_BODY",
					"msg":       "读取请求体失败",
				})
				return
			}
		}

		data, err := b.doDirectorProxy(
			c.Request.Context(),
			method,
			targetPath,
			rawBody,
			idempotent,
			c.GetHeader("Idempotency-Key"),
		)
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"code": 0,
			"data": data,
			"msg":  "ok",
		})
	}
}

func registerDirectorPipelineRoutes(api gin.IRouter, b *Bridge) {
	// 项目管理
	api.GET("/yundashi/director/project/list", proxyDirectorRoute(b, http.MethodGet, "/api/director/project/list", false))
	api.GET("/yundashi/director/project", proxyDirectorRoute(b, http.MethodGet, "/api/director/project", false))
	api.POST("/yundashi/director/project", proxyDirectorRoute(b, http.MethodPost, "/api/director/project", false))
	api.PUT("/yundashi/director/project", proxyDirectorRoute(b, http.MethodPut, "/api/director/project", false))
	api.DELETE("/yundashi/director/project", proxyDirectorRoute(b, http.MethodDelete, "/api/director/project", false))

	// 分集与 10 步流水线编排
	api.GET("/yundashi/director/episode/list", proxyDirectorRoute(b, http.MethodGet, "/api/director/episode/list", false))
	api.GET("/yundashi/director/episode", proxyDirectorRoute(b, http.MethodGet, "/api/director/episode", false))
	api.POST("/yundashi/director/episode", proxyDirectorRoute(b, http.MethodPost, "/api/director/episode", false))
	api.PUT("/yundashi/director/episode", proxyDirectorRoute(b, http.MethodPut, "/api/director/episode", false))
	api.DELETE("/yundashi/director/episode", proxyDirectorRoute(b, http.MethodDelete, "/api/director/episode", false))
	api.GET("/yundashi/director/episode/pipeline", proxyDirectorRoute(b, http.MethodGet, "/api/director/episode/pipeline", false))
	api.POST("/yundashi/director/episode/rewrite", proxyDirectorRoute(b, http.MethodPost, "/api/director/episode/rewrite", false))
	api.POST("/yundashi/director/episode/extract", proxyDirectorRoute(b, http.MethodPost, "/api/director/episode/extract", false))
	api.POST("/yundashi/director/episode/prompts", proxyDirectorRoute(b, http.MethodPost, "/api/director/episode/prompts", false))
	api.POST("/yundashi/director/episode/splitStoryboards", proxyDirectorRoute(b, http.MethodPost, "/api/director/episode/splitStoryboards", false))
	api.POST("/yundashi/director/episode/character", proxyDirectorRoute(b, http.MethodPost, "/api/director/episode/character", false))
	api.POST("/yundashi/director/episode/scene", proxyDirectorRoute(b, http.MethodPost, "/api/director/episode/scene", false))

	// 分镜管理与生成（出图/出视频自动附带 UUID Idempotency-Key）
	api.GET("/yundashi/director/storyboard/list", proxyDirectorRoute(b, http.MethodGet, "/api/director/storyboard/list", false))
	api.GET("/yundashi/director/storyboard", proxyDirectorRoute(b, http.MethodGet, "/api/director/storyboard", false))
	api.POST("/yundashi/director/storyboard", proxyDirectorRoute(b, http.MethodPost, "/api/director/storyboard", false))
	api.PUT("/yundashi/director/storyboard", proxyDirectorRoute(b, http.MethodPut, "/api/director/storyboard", false))
	api.DELETE("/yundashi/director/storyboard", proxyDirectorRoute(b, http.MethodDelete, "/api/director/storyboard", false))
	api.POST("/yundashi/director/storyboard/image", proxyDirectorRoute(b, http.MethodPost, "/api/director/storyboard/image", true))
	api.POST("/yundashi/director/storyboard/prompt", proxyDirectorRoute(b, http.MethodPost, "/api/director/storyboard/prompt", false))
	api.POST("/yundashi/director/storyboard/video", proxyDirectorRoute(b, http.MethodPost, "/api/director/storyboard/video", true))
	api.POST("/yundashi/director/storyboard/videoPrompt", proxyDirectorRoute(b, http.MethodPost, "/api/director/storyboard/videoPrompt", false))

	// 角色/场景/道具出图（同样附带 UUID Idempotency-Key）
	api.POST("/yundashi/director/character/image", proxyDirectorRoute(b, http.MethodPost, "/api/director/character/image", true))
	api.POST("/yundashi/director/scene/image", proxyDirectorRoute(b, http.MethodPost, "/api/director/scene/image", true))
	api.POST("/yundashi/director/prop/image", proxyDirectorRoute(b, http.MethodPost, "/api/director/prop/image", true))

	// 生成任务轮询（yunb 无 /videoGeneration/cancel，不注册）
	api.GET("/yundashi/director/imageGeneration", proxyDirectorRoute(b, http.MethodGet, "/api/director/imageGeneration", false))
	api.GET("/yundashi/director/imageGeneration/list", proxyDirectorRoute(b, http.MethodGet, "/api/director/imageGeneration/list", false))
	api.GET("/yundashi/director/videoGeneration", proxyDirectorRoute(b, http.MethodGet, "/api/director/videoGeneration", false))
	api.GET("/yundashi/director/videoGeneration/list", proxyDirectorRoute(b, http.MethodGet, "/api/director/videoGeneration/list", false))
}
