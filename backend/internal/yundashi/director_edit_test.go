package yundashi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestDirectorEditRoutesAndDefaultEpisodeReuse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var seenRenderKey string
	var createProjCalls int32

	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/director/upload":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"url": "https://tos.example.com/clip.mp4"},
			})
		case "/api/director/project/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"list": []map[string]any{{"id": 501, "title": desktopEditProjectTitle}}},
			})
		case "/api/director/project":
			atomic.AddInt32(&createProjCalls, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"id": 502}})
		case "/api/director/episode/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"list": []map[string]any{{"id": 601}}},
			})
		case "/api/director/edit/project":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"id": 701, "episodeId": 601, "status": "draft"},
			})
		case "/api/director/edit/render":
			seenRenderKey = r.Header.Get("Idempotency-Key")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"projectId": 701},
			})
		case "/api/director/edit/renderProgress":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"stage": "done", "progress": 100, "message": "渲染完成"},
			})
		case "/api/director/edit/subtitleCorrect":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"subtitles": []map[string]any{{"text": "纠正后字幕", "start": 0, "end": 2}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	globalDesktopEditEpisodeCache.del(b.draftCacheKey())

	r := gin.New()
	RegisterSourceAssetRoutes(r, b)

	// 1. Multipart upload
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "clip.mp4")
	_, _ = fw.Write([]byte("fake-mp4-bytes"))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/yundashi/director/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("https://tos.example.com/clip.mp4")) {
		t.Fatalf("upload failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Get edit project without episodeId (reuses __yuncanvas_desktop_edit__)
	req = httptest.NewRequest(http.MethodGet, "/yundashi/director/edit/project", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"episodeId":601`)) {
		t.Fatalf("get edit project failed: %d %s", rec.Code, rec.Body.String())
	}
	if atomic.LoadInt32(&createProjCalls) != 0 {
		t.Fatalf("expected 0 project creations when reusing existing edit project")
	}

	// 3. Submit render with auto UUID Idempotency-Key
	req = httptest.NewRequest(http.MethodPost, "/yundashi/director/edit/render", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !uuidV4Regex.MatchString(seenRenderKey) {
		t.Fatalf("render failed or missing UUID Idempotency-Key: code=%d key=%q", rec.Code, seenRenderKey)
	}

	// 4. Subtitle correct
	req = httptest.NewRequest(http.MethodPost, "/yundashi/director/edit/subtitleCorrect", bytes.NewBufferString(`{"subtitles":[{"text":"错别字","start":0,"end":2}]}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("纠正后字幕")) {
		t.Fatalf("subtitleCorrect failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDirectorEditAuthAndNoSecretLeak(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	b.session = nil

	r := gin.New()
	registerDirectorEditRoutes(r, b)

	req := httptest.NewRequest(http.MethodPost, "/yundashi/director/edit/render", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("secret-cookie-token")) {
		t.Fatalf("response leaked cookie token")
	}
}

func TestDirectorEditUploadTooLargeReturns413(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b, _ := newTestCanvasToolsBridge(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("upstream should not be called for oversized upload")
	})

	fh := &multipart.FileHeader{
		Filename: "huge.mp4",
		Size:     maxDirectorUploadBytes + 1,
	}
	_, err := b.UploadDirectorMedia(t.Context(), fh, "")
	var toolErr *canvasToolError
	if !AsCanvasToolError(err, &toolErr) || toolErr.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 RequestEntityTooLarge, got %v", err)
	}
}
