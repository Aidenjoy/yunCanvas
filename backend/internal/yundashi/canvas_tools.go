package yundashi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	canvasPromptMaxBytes     = 8000
	canvasChatRequestTimeout = 120 * time.Second
)

type canvasToolError struct {
	Status  int
	Code    string
	Message string
}

func (e *canvasToolError) Error() string {
	return e.Message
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

func (b *Bridge) pickTextModelForCanvasTools(ctx context.Context, explicitModel string) (string, *canvasToolError) {
	if m := strings.TrimSpace(explicitModel); m != "" {
		return m, nil
	}
	if b.catalog == nil {
		return "", &canvasToolError{
			Status:  http.StatusUnprocessableEntity,
			Code:    "NO_TEXT_MODEL",
			Message: "当前账号暂无可用的文本模型，请先刷新模型目录后重试",
		}
	}
	raw, _, err := b.catalog.get(ctx)
	if err != nil {
		if errors.Is(err, errUpstreamAuthExpired) {
			return "", &canvasToolError{
				Status:  http.StatusUnauthorized,
				Code:    "AUTH_EXPIRED",
				Message: "登录状态已过期，请重新登录后重试",
			}
		}
		if errors.Is(err, errNoModelKeys) {
			return "", &canvasToolError{
				Status:  http.StatusUnprocessableEntity,
				Code:    "NO_API_KEY",
				Message: "当前账号暂未配置可用模型密钥",
			}
		}
		return "", &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "CATALOG_UNAVAILABLE",
			Message: "获取可用文本模型失败，请稍后重试",
		}
	}
	var parsed struct {
		Data []struct {
			ID             string   `json:"id"`
			Type           string   `json:"type"`
			ModelType      string   `json:"modelType"`
			ModelTypeSnake string   `json:"model_type"`
			Capability     string   `json:"capability"`
			Capabilities   []string `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "CATALOG_INVALID",
			Message: "解析模型目录失败，请稍后重试",
		}
	}

	isTextModel := func(t, mt, mts, capStr string, caps []string) bool {
		for _, v := range []string{t, mt, mts, capStr} {
			if strings.EqualFold(strings.TrimSpace(v), "text") {
				return true
			}
		}
		for _, c := range caps {
			if strings.EqualFold(strings.TrimSpace(c), "text") {
				return true
			}
		}
		return false
	}

	var firstText string
	preferredHints := []string{"flash", "mini", "deepseek", "gpt-4o", "qwen", "gemini", "claude"}
	bestRank := len(preferredHints) + 1
	bestModel := ""
	for _, m := range parsed.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" || !isTextModel(m.Type, m.ModelType, m.ModelTypeSnake, m.Capability, m.Capabilities) {
			continue
		}
		if firstText == "" {
			firstText = id
		}
		lower := strings.ToLower(id)
		for rank, hint := range preferredHints {
			if strings.Contains(lower, hint) && rank < bestRank {
				bestRank = rank
				bestModel = id
				break
			}
		}
	}
	if bestModel != "" {
		return bestModel, nil
	}
	if firstText != "" {
		return firstText, nil
	}
	return "", &canvasToolError{
		Status:  http.StatusUnprocessableEntity,
		Code:    "NO_TEXT_MODEL",
		Message: "当前账号暂无可用的文本模型，请检查模型权限配置",
	}
}

func (b *Bridge) callCanvasChatCompletion(ctx context.Context, explicitModel, systemPrompt, userPrompt string) (string, error) {
	b.mu.RLock()
	sess := b.session
	b.mu.RUnlock()
	if sess == nil {
		return "", &canvasToolError{
			Status:  http.StatusUnauthorized,
			Code:    "UNAUTHORIZED",
			Message: "请先登录后再使用该功能",
		}
	}
	apiKey := strings.TrimSpace(sess.APIKey)
	if apiKey == "" {
		return "", &canvasToolError{
			Status:  http.StatusUnprocessableEntity,
			Code:    "NO_API_KEY",
			Message: "当前账号暂未配置可用模型密钥",
		}
	}

	model, modelErr := b.pickTextModelForCanvasTools(ctx, explicitModel)
	if modelErr != nil {
		return "", modelErr
	}

	reqPayload := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
		"temperature": 0.4,
	}
	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return "", err
	}

	reqCtx, cancel := context.WithTimeout(ctx, canvasChatRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, b.utokenURL("/v1/chat/completions"), bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{
		Timeout:   canvasChatRequestTimeout,
		Transport: b.upstreamTransport(),
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return "", &canvasToolError{
				Status:  http.StatusGatewayTimeout,
				Code:    "UPSTREAM_TIMEOUT",
				Message: "AI 生成超时，请精简描述后重试",
			}
		}
		return "", &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "UPSTREAM_NETWORK_ERROR",
			Message: "无法连接 AI 模型服务，请检查网络后重试",
		}
	}
	defer resp.Body.Close()

	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return "", mapChatCompletionUpstreamError(resp.StatusCode, rawResp)
	}

	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rawResp, &chatResp); err != nil || len(chatResp.Choices) == 0 {
		return "", &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "INVALID_AI_RESPONSE",
			Message: "AI 模型返回内容格式异常，请重试",
		}
	}
	content := strings.TrimSpace(chatResp.Choices[0].Message.Content)
	if content == "" {
		return "", &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "EMPTY_AI_RESPONSE",
			Message: "AI 模型未返回有效内容，请重试",
		}
	}
	return content, nil
}

func mapChatCompletionUpstreamError(status int, raw []byte) *canvasToolError {
	var parsed struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &parsed)
	switch status {
	case http.StatusUnauthorized:
		return &canvasToolError{
			Status:  http.StatusUnauthorized,
			Code:    "AUTH_EXPIRED",
			Message: "登录状态已过期，请重新登录后重试",
		}
	case http.StatusPaymentRequired:
		return &canvasToolError{
			Status:  http.StatusPaymentRequired,
			Code:    "INSUFFICIENT_POINTS",
			Message: "可用余额或积分不足，请充值后重试",
		}
	case http.StatusTooManyRequests:
		return &canvasToolError{
			Status:  http.StatusTooManyRequests,
			Code:    "RATE_LIMITED",
			Message: "请求过于频繁，请稍后再试",
		}
	case http.StatusForbidden:
		return &canvasToolError{
			Status:  http.StatusForbidden,
			Code:    "MODEL_FORBIDDEN",
			Message: "当前账号无权调用该文本模型",
		}
	default:
		msg := strings.TrimSpace(parsed.Error.Message)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Message)
		}
		if msg == "" {
			msg = fmt.Sprintf("AI 模型服务返回错误（HTTP %d），请稍后重试", status)
		}
		outStatus := status
		if outStatus < 400 || outStatus >= 600 {
			outStatus = http.StatusBadGateway
		}
		return &canvasToolError{
			Status:  outStatus,
			Code:    strings.TrimSpace(parsed.Error.Code),
			Message: msg,
		}
	}
}

func extractJSONObject(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if idx := strings.Index(s, "\n"); idx >= 0 {
			s = s[idx+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return "", errors.New("未找到有效 JSON 对象")
	}
	return s[start : end+1], nil
}

const (
	canvasDraftMaxNodes       = 30
	canvasDraftMaxConnections = 60
)

const agentDraftSystemPrompt = `你是一个专业的 AI 视觉创作与分镜画布规划助手。
请根据用户的创作需求，拆解为结构化的画布节点与连线，并严格只输出一个 JSON 对象（不要输出任何解释或多余文字），Schema 如下：
{
  "nodes": [
    {
      "type": "text" | "image" | "video",
      "title": "节点简短标题",
      "prompt": "用于生图/生视频的详细提示词（text 节点可留空）",
      "content": "text 节点的正文内容（image/video 节点可留空）"
    }
  ],
  "connections": [
    { "from": 0, "to": 1 }
  ]
}
要求：
1. nodes 建议生成 2–20 个节点（最多不超过 30 个，例如 1 个脚本/设定 text 节点 + 若干 image/video 镜头节点）；
2. connections 中的 from 和 to 为 nodes 数组的 0-based 整数索引，合理控制连线数量（最多不超过 60 条），不能指向自身、重复或越界。`

func (b *Bridge) GenerateCanvasAgentDraft(ctx context.Context, prompt string) (*CanvasAgentDraftResult, error) {
	return b.GenerateCanvasAgentDraftWithModel(ctx, prompt, "")
}

func (b *Bridge) GenerateCanvasAgentDraftWithModel(ctx context.Context, prompt, model string) (*CanvasAgentDraftResult, error) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "EMPTY_PROMPT", Message: "请输入创作需求"}
	}
	if len(trimmed) > canvasPromptMaxBytes {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "PROMPT_TOO_LONG", Message: "创作需求长度不能超过 8000 字节"}
	}

	content, err := b.callCanvasChatCompletion(ctx, model, agentDraftSystemPrompt, trimmed)
	if err != nil {
		return nil, err
	}

	jsonStr, err := extractJSONObject(content)
	if err != nil {
		return nil, &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "INVALID_DRAFT_JSON",
			Message: "AI 返回的草案格式无法解析，请重试",
		}
	}

	var parsed CanvasAgentDraftResult
	if err := json.Unmarshal([]byte(jsonStr), &parsed); err != nil {
		return nil, &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "INVALID_DRAFT_JSON",
			Message: "AI 返回的草案 JSON 解析失败，请重试",
		}
	}
	if len(parsed.Nodes) == 0 {
		return nil, &canvasToolError{
			Status:  http.StatusBadGateway,
			Code:    "EMPTY_DRAFT_NODES",
			Message: "AI 未生成有效画布节点，请补充描述后重试",
		}
	}

	// 规范化节点与连线，超出上限做安全截断，过滤自环/越界/重复边，避免前端无法应用
	if len(parsed.Nodes) > canvasDraftMaxNodes {
		parsed.Nodes = parsed.Nodes[:canvasDraftMaxNodes]
	}
	for i := range parsed.Nodes {
		t := strings.ToLower(strings.TrimSpace(parsed.Nodes[i].Type))
		switch t {
		case "text", "image", "video":
			parsed.Nodes[i].Type = t
		default:
			parsed.Nodes[i].Type = "text"
		}
		if strings.TrimSpace(parsed.Nodes[i].Title) == "" {
			parsed.Nodes[i].Title = fmt.Sprintf("节点 %d", i+1)
		}
	}
	validConns := make([]CanvasDraftConnection, 0, min(len(parsed.Connections), canvasDraftMaxConnections))
	seenConns := make(map[[2]int]struct{}, len(parsed.Connections))
	for _, conn := range parsed.Connections {
		if len(validConns) >= canvasDraftMaxConnections {
			break
		}
		if conn.From < 0 || conn.From >= len(parsed.Nodes) || conn.To < 0 || conn.To >= len(parsed.Nodes) || conn.From == conn.To {
			continue
		}
		edgeKey := [2]int{conn.From, conn.To}
		if _, dup := seenConns[edgeKey]; dup {
			continue
		}
		seenConns[edgeKey] = struct{}{}
		validConns = append(validConns, conn)
	}
	parsed.Connections = validConns
	return &parsed, nil
}

func (b *Bridge) OptimizeCanvasPrompt(ctx context.Context, prompt string) (*CanvasPromptOptimizeResult, error) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "EMPTY_PROMPT", Message: "请输入提示词"}
	}
	if len(trimmed) > canvasPromptMaxBytes {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "PROMPT_TOO_LONG", Message: "提示词长度不能超过 8000 字节"}
	}
	const sysPrompt = "你是专业的 AI 绘画与视频提示词优化专家。请将用户的简短描述扩写为画面细节丰富、光影构图清晰的高质量中文提示词，直接输出优化后的提示词正文，不要输出任何额外解释。"
	out, err := b.callCanvasChatCompletion(ctx, "", sysPrompt, trimmed)
	if err != nil {
		return nil, err
	}
	return &CanvasPromptOptimizeResult{Prompt: strings.TrimSpace(out)}, nil
}

func (b *Bridge) SplitCanvasScript(ctx context.Context, script string, totalDuration, perShotDuration int) (*CanvasScriptSplitResult, error) {
	trimmed := strings.TrimSpace(script)
	if trimmed == "" {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "EMPTY_SCRIPT", Message: "请输入剧本文本"}
	}
	if len(trimmed) > canvasPromptMaxBytes {
		return nil, &canvasToolError{Status: http.StatusBadRequest, Code: "SCRIPT_TOO_LONG", Message: "剧本文本长度不能超过 8000 字节"}
	}
	const sysPrompt = `你是专业分镜师。请将用户剧本拆分为多个分镜，严格只输出一个 JSON 对象：{"shots":[{"title":"镜头标题","description":"画面描述","dialogue":"对白","narration":"旁白","duration":5}]}。`
	userMsg := trimmed
	if totalDuration > 0 || perShotDuration > 0 {
		userMsg = fmt.Sprintf("目标总时长：%d秒，单镜头参考时长：%d秒。\n剧本：\n%s", totalDuration, perShotDuration, trimmed)
	}
	content, err := b.callCanvasChatCompletion(ctx, "", sysPrompt, userMsg)
	if err != nil {
		return nil, err
	}
	jsonStr, err := extractJSONObject(content)
	if err != nil {
		return nil, &canvasToolError{Status: http.StatusBadGateway, Code: "INVALID_SCRIPT_JSON", Message: "分镜拆分结果解析失败，请重试"}
	}
	var res CanvasScriptSplitResult
	if err := json.Unmarshal([]byte(jsonStr), &res); err != nil {
		return nil, &canvasToolError{Status: http.StatusBadGateway, Code: "INVALID_SCRIPT_JSON", Message: "分镜拆分 JSON 解析失败，请重试"}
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
			Model  string `json:"model"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "errorCode": "INVALID_BODY", "msg": "请求参数格式错误"})
			return
		}
		res, err := b.GenerateCanvasAgentDraftWithModel(c.Request.Context(), req.Prompt, req.Model)
		if err != nil {
			writeCanvasToolError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "data": res, "msg": "ok"})
	})
}
