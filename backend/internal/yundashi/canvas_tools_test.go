package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func newTestCanvasToolsBridge(t *testing.T, handler http.HandlerFunc) (*Bridge, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	u, _ := url.Parse(srv.URL)
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "secret-cookie-token"}})

	b := &Bridge{
		contract:   RuntimeContract{UtokenBaseURL: srv.URL},
		httpClient: srv.Client(),
		jar:        jar,
		session: &persistedSession{
			UserID:   42,
			Username: "tester",
		},
	}
	globalCanvasDraftCache.del(b.draftCacheKey())
	return b, srv
}

func TestCanvasToolsRoutesHappyPathAndDraftReuse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var createCalls int32

	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("New-Api-User") != "42" {
			t.Errorf("expected New-Api-User=42, got %q", r.Header.Get("New-Api-User"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/canvas/prompt/optimize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"prompt": "optimized cinematic lighting"},
			})
		case "/api/canvas/script/split":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"shots": []map[string]any{
						{"title": "开场", "description": "远景城市", "dialogue": "", "narration": "旁白", "duration": 5},
					},
				},
			})
		case "/api/canvas/project/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"list": []map[string]any{
						{"id": 99, "title": desktopDraftProjectTitle},
					},
				},
			})
		case "/api/canvas/project":
			atomic.AddInt32(&createCalls, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"id": 100},
			})
		case "/api/canvas/agent/draft":
			var body struct {
				ProjectID int    `json:"projectId"`
				Prompt    string `json:"prompt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.ProjectID != 99 {
				t.Errorf("expected reused projectId=99, got %d", body.ProjectID)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"nodes": []map[string]any{
						{"type": "text", "title": "脚本", "prompt": "", "content": "内容"},
					},
					"connections": []map[string]any{},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	r := gin.New()
	registerCanvasToolRoutes(r, b)

	// 1. Optimize
	req := httptest.NewRequest(http.MethodPost, "/yundashi/canvas/prompt/optimize", bytes.NewBufferString(`{"prompt":"cat"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("optimized cinematic lighting")) {
		t.Fatalf("optimize failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Script split
	req = httptest.NewRequest(http.MethodPost, "/yundashi/canvas/script/split", bytes.NewBufferString(`{"script":"主角走进房间"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("开场")) {
		t.Fatalf("split failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Agent draft (reuses existing __yuncanvas_desktop_draft__ id=99)
	req = httptest.NewRequest(http.MethodPost, "/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"做一个短片"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("脚本")) {
		t.Fatalf("agent draft failed: %d %s", rec.Code, rec.Body.String())
	}
	if atomic.LoadInt32(&createCalls) != 0 {
		t.Fatalf("expected 0 project creations when reusing existing draft project, got %d", createCalls)
	}
}

func TestCanvasAgentDraftRecreatesDeletedProjectAndRetries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var draftCalls int32
	var listCalls int32

	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/canvas/project/list":
			n := atomic.AddInt32(&listCalls, 1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": true,
					"data":    map[string]any{"list": []map[string]any{{"id": 77, "title": desktopDraftProjectTitle}}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"list": []map[string]any{}},
			})
		case "/api/canvas/project":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"id": 88},
			})
		case "/api/canvas/agent/draft":
			n := atomic.AddInt32(&draftCalls, 1)
			var body struct {
				ProjectID int `json:"projectId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": false,
					"message": "项目不存在",
				})
				return
			}
			if body.ProjectID != 88 {
				t.Errorf("expected recreated projectId=88, got %d", body.ProjectID)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"nodes":       []map[string]any{{"type": "image", "title": "主图", "prompt": "p", "content": ""}},
					"connections": []map[string]any{},
				},
			})
		}
	})

	r := gin.New()
	registerCanvasToolRoutes(r, b)

	req := httptest.NewRequest(http.MethodPost, "/yundashi/canvas/agent/draft", bytes.NewBufferString(`{"prompt":"赛博朋克"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || atomic.LoadInt32(&draftCalls) != 2 {
		t.Fatalf("expected retry success on deleted project, code=%d calls=%d body=%s", rec.Code, draftCalls, rec.Body.String())
	}
}

func TestCanvasToolsErrorMappingAndNoSecretLeak(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"message": "请先配置云导演文本模型",
		})
	})

	r := gin.New()
	registerCanvasToolRoutes(r, b)

	req := httptest.NewRequest(http.MethodPost, "/yundashi/canvas/prompt/optimize", bytes.NewBufferString(`{"prompt":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412, got %d %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("secret-cookie-token")) {
		t.Fatalf("response leaked cookie token")
	}
}
