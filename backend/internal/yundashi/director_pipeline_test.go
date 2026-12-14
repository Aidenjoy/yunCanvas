package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/gin-gonic/gin"
)

var uuidV4Regex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestDirectorPipelinePassthroughAndIdempotencyKey(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var seenImageKey string
	var seenVideoKey string

	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("New-Api-User") != "42" {
			t.Errorf("expected New-Api-User=42, got %q", r.Header.Get("New-Api-User"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/director/episode/pipeline":
			if r.URL.Query().Get("id") != "12" {
				t.Errorf("expected id=12, got %q", r.URL.Query().Get("id"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"episode": map[string]any{"id": 12, "title": "第1集"},
					"steps": []map[string]any{
						{"key": "content", "name": "原始内容", "total": 1, "finished": 1, "done": true, "running": false},
					},
				},
			})
		case "/api/director/episode/rewrite":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"scriptContent": "改写后剧本"},
			})
		case "/api/director/storyboard/image":
			seenImageKey = r.Header.Get("Idempotency-Key")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"taskId": "img-1"},
			})
		case "/api/director/storyboard/video":
			seenVideoKey = r.Header.Get("Idempotency-Key")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"taskId": "vid-1"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	r := gin.New()
	registerDirectorPipelineRoutes(r, b)

	// 1. Pipeline GET passthrough
	req := httptest.NewRequest(http.MethodGet, "/yundashi/director/episode/pipeline?id=12", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("原始内容")) {
		t.Fatalf("pipeline failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Rewrite POST passthrough
	req = httptest.NewRequest(http.MethodPost, "/yundashi/director/episode/rewrite", bytes.NewBufferString(`{"episodeId":12}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("改写后剧本")) {
		t.Fatalf("rewrite failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Storyboard image auto-injects UUID v4 Idempotency-Key
	req = httptest.NewRequest(http.MethodPost, "/yundashi/director/storyboard/image", bytes.NewBufferString(`{"storyboardId":1}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !uuidV4Regex.MatchString(seenImageKey) {
		t.Fatalf("expected UUID v4 Idempotency-Key on image submit, got %q (code=%d)", seenImageKey, rec.Code)
	}

	// 4. Storyboard video preserves client-provided Idempotency-Key across retries
	var seenKeys []string
	for i := 0; i < 2; i++ {
		req = httptest.NewRequest(http.MethodPost, "/yundashi/director/storyboard/video", bytes.NewBufferString(`{"storyboardId":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "custom-client-uuid-123")
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on retry %d, got %d", i+1, rec.Code)
		}
		seenKeys = append(seenKeys, seenVideoKey)
	}
	if seenKeys[0] != "custom-client-uuid-123" || seenKeys[1] != "custom-client-uuid-123" {
		t.Fatalf("expected identical Idempotency-Key across retries, got %v", seenKeys)
	}
}

func TestDirectorPipelineAuthAndNoSecretLeak(t *testing.T) {
	gin.SetMode(gin.TestMode)

	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	b.session = nil

	r := gin.New()
	registerDirectorPipelineRoutes(r, b)

	req := httptest.NewRequest(http.MethodGet, "/yundashi/director/episode/pipeline?id=1", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("secret-cookie-token")) {
		t.Fatalf("response leaked cookie token")
	}
}

func TestRegisterAllYundashiRoutesNoConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r := gin.New()
	RegisterSourceAssetRoutes(r, b)
	if len(r.Routes()) == 0 {
		t.Fatalf("expected registered yundashi routes")
	}
}
