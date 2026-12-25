package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func setupCanvasToolsTestRouter(t *testing.T, upstreamURL string, sess *persistedSession) (*gin.Engine, *Bridge) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	b := newTestBridge(t, upstreamURL, sess)
	b.catalog = newCatalogCache(b)
	r := gin.New()
	api := r.Group("/api")
	registerCanvasToolRoutes(api, b)
	return r, b
}

func TestCanvasAgentDraftChatCompletionsPureAndFencedJSON(t *testing.T) {
	var seenModel string
	var returnFenced bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/modelsinfo/canvas":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedream-4.0","type":"image"},{"id":"deepseek-v3-flash","type":"text"}]}`))
		case "/v1/chat/completions":
			if r.Header.Get("Authorization") != "Bearer sk-draft-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			seenModel = req.Model

			content := `{"nodes":[{"type":"text","title":"故事梗概","prompt":"","content":"赛博雨夜"},{"type":"image","title":"镜头1","prompt":"neon rain","content":""}],"connections":[{"from":0,"to":1},{"from":0,"to":99}]}`
			if returnFenced {
				content = "```json\n" + content + "\n```"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]string{"content": content}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	r, _ := setupCanvasToolsTestRouter(t, upstream.URL, &persistedSession{
		DesktopToken: "dt-1",
		APIKey:       "sk-draft-key",
		BridgeAPIKey: "sk-yundashi-1",
		UserID:       1,
	})

	// 1. Pure JSON + auto-pick text model from catalog
	returnFenced = false
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"做一个赛博朋克短片"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("pure JSON draft status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	if seenModel != "deepseek-v3-flash" {
		t.Fatalf("auto-selected model = %q, want deepseek-v3-flash", seenModel)
	}
	var env struct {
		Code int                    `json:"code"`
		Data CanvasAgentDraftResult `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Code != 0 {
		t.Fatalf("invalid response: %v %s", err, w.Body.String())
	}
	if len(env.Data.Nodes) != 2 || len(env.Data.Connections) != 1 {
		t.Fatalf("expected 2 nodes and 1 valid connection (out-of-range filtered), got %+v", env.Data)
	}

	// 2. Markdown fenced JSON
	returnFenced = true
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"做一个短片"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("fenced JSON draft status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
}

func TestCanvasAgentDraftErrorMappings(t *testing.T) {
	var upstreamMode string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/modelsinfo/canvas":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o-mini","type":"text"}]}`))
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			switch upstreamMode {
			case "402":
				w.WriteHeader(http.StatusPaymentRequired)
				_, _ = w.Write([]byte(`{"error":{"code":"insufficient_points","message":"insufficient_points"}}`))
			case "nonjson":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []map[string]any{
						{"message": map[string]string{"content": "抱歉，我无法生成草案"}},
					},
				})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	// 1. Unauthenticated -> 401
	rNoAuth, _ := setupCanvasToolsTestRouter(t, upstream.URL, nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"test"}`))
	req.Header.Set("Content-Type", "application/json")
	rNoAuth.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "请先登录") {
		t.Fatalf("expected 401 login message, got %d %s", w.Code, w.Body.String())
	}

	// 2. Missing APIKey -> 422
	rNoKey, _ := setupCanvasToolsTestRouter(t, upstream.URL, &persistedSession{DesktopToken: "dt-1", APIKey: "", UserID: 1})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"test"}`))
	req.Header.Set("Content-Type", "application/json")
	rNoKey.ServeHTTP(w, req)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "暂未配置可用模型密钥") {
		t.Fatalf("expected 422 no key message, got %d %s", w.Code, w.Body.String())
	}

	// 3. Upstream 402 -> 402 Chinese message
	rAuth, _ := setupCanvasToolsTestRouter(t, upstream.URL, &persistedSession{DesktopToken: "dt-1", APIKey: "sk-ok", UserID: 1})
	upstreamMode = "402"
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"test"}`))
	req.Header.Set("Content-Type", "application/json")
	rAuth.ServeHTTP(w, req)
	if w.Code != http.StatusPaymentRequired || !strings.Contains(w.Body.String(), "余额或积分不足") {
		t.Fatalf("expected 402 insufficient points message, got %d %s", w.Code, w.Body.String())
	}

	// 4. Non-JSON AI output -> readable INVALID_DRAFT_JSON
	upstreamMode = "nonjson"
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"test"}`))
	req.Header.Set("Content-Type", "application/json")
	rAuth.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "INVALID_DRAFT_JSON") || !strings.Contains(w.Body.String(), "无法解析") {
		t.Fatalf("expected INVALID_DRAFT_JSON Chinese message, got %d %s", w.Code, w.Body.String())
	}
}

func TestGenerateCanvasAgentDraftTruncatesAndSanitizesEdges(t *testing.T) {
	// Build a draft with 35 nodes (>30), self-loop, duplicate edge, out-of-range edge, and 65 valid edges (>60)
	var nodes []CanvasDraftNode
	for i := 0; i < 35; i++ {
		nodes = append(nodes, CanvasDraftNode{Type: "image", Title: "Shot", Prompt: "p"})
	}
	conns := []CanvasDraftConnection{
		{From: 0, To: 0},  // self-loop -> drop
		{From: 0, To: 1},  // valid
		{From: 0, To: 1},  // duplicate -> drop
		{From: 1, To: 32}, // out of truncated bounds (>=30) -> drop
		{From: -1, To: 2}, // negative -> drop
	}
	for i := 1; i < 30; i++ {
		conns = append(conns, CanvasDraftConnection{From: 0, To: i})
		conns = append(conns, CanvasDraftConnection{From: 1, To: i})
		conns = append(conns, CanvasDraftConnection{From: 2, To: i})
	}
	draftPayload, _ := json.Marshal(CanvasAgentDraftResult{Nodes: nodes, Connections: conns})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/modelsinfo/canvas" {
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o-mini","type":"text"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			resp, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": string(draftPayload)}}},
			})
			_, _ = w.Write(resp)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	r, _ := setupCanvasToolsTestRouter(t, upstream.URL, &persistedSession{DesktopToken: "dt-1", APIKey: "sk-ok", UserID: 1})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"large storyboard"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	var envelope struct {
		Data CanvasAgentDraftResult `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	out := envelope.Data
	if len(out.Nodes) != canvasDraftMaxNodes {
		t.Fatalf("nodes = %d, want %d", len(out.Nodes), canvasDraftMaxNodes)
	}
	if len(out.Connections) != canvasDraftMaxConnections {
		t.Fatalf("connections = %d, want %d", len(out.Connections), canvasDraftMaxConnections)
	}
	seen := make(map[[2]int]bool)
	for _, c := range out.Connections {
		if c.From == c.To || c.From < 0 || c.To < 0 || c.From >= len(out.Nodes) || c.To >= len(out.Nodes) {
			t.Fatalf("invalid edge leaked: %+v", c)
		}
		k := [2]int{c.From, c.To}
		if seen[k] {
			t.Fatalf("duplicate edge leaked: %+v", c)
		}
		seen[k] = true
	}
}
