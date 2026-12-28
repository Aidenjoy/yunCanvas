package yundashi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestVirtualArkAssetLifecycleAndSeedanceRewrite(t *testing.T) {
	var uploadCalls atomic.Int32
	var getAssetStatus atomic.Value
	getAssetStatus.Store("Pending")

	var capturedSeedanceContent []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			if got := r.Header.Get("Authorization"); got != "Bearer sk-vid-sd20" {
				http.Error(w, "wrong key: "+got, http.StatusUnauthorized)
				return
			}
			uploadCalls.Add(1)
			_, _ = w.Write([]byte(`{"data":{"id":"ark-asset-99","status":"Pending"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-asset-99":
			if got := r.Header.Get("Authorization"); got != "Bearer sk-vid-sd20" {
				http.Error(w, "wrong key: "+got, http.StatusUnauthorized)
				return
			}
			st, _ := getAssetStatus.Load().(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"id":     "ark-asset-99",
					"status": st,
					"url":    "https://tos.example.com/portrait.png",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			var body struct {
				Content []map[string]any `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			capturedSeedanceContent = body.Content
			_, _ = w.Write([]byte(`{"id":"cgt-seedance-1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       7,
		Username:     "tester",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	// 1. Sync calls /v1/api/assets/upload and normalizes Pending -> Processing
	rec, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:    "https://tos.example.com/portrait.png",
		SHA256: "sha-portrait-1",
		Name:   "portrait",
	})
	if err != nil {
		t.Fatalf("SyncVirtualArkAsset failed: %v", err)
	}
	if rec.ArkAssetID != "ark-asset-99" || rec.Status != "Processing" || rec.Model != "doubao-seedance-2.0" {
		t.Fatalf("unexpected sync record: %+v", rec)
	}
	if uploadCalls.Load() != 1 {
		t.Fatalf("uploadCalls = %d, want 1", uploadCalls.Load())
	}

	// 2. Poll transitions Pending -> Active
	getAssetStatus.Store("Active")
	updated, err := b.GetArkVirtualAssetStatus(ctx, "ark-asset-99")
	if err != nil {
		t.Fatalf("GetArkVirtualAssetStatus failed: %v", err)
	}
	if updated.Status != "Active" {
		t.Fatalf("status = %q, want Active", updated.Status)
	}

	// 3. Repeat sync deduplicates and returns Active without upload
	deduped, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:    "https://tos.example.com/portrait.png",
		SHA256: "sha-portrait-1",
	})
	if err != nil {
		t.Fatalf("repeat SyncVirtualArkAsset failed: %v", err)
	}
	if deduped.Status != "Active" || uploadCalls.Load() != 1 {
		t.Fatalf("expected deduplicated Active record, got %+v (uploadCalls=%d)", deduped, uploadCalls.Load())
	}

	// 4. ListArkVirtualAssets returns local persisted records
	listed, err := b.ListArkVirtualAssets(ctx, 1, 50)
	if err != nil || len(listed) != 1 || listed[0]["Id"] != "ark-asset-99" {
		t.Fatalf("unexpected ListArkVirtualAssets: %+v, err=%v", listed, err)
	}

	// 5. Seedance submit automatically rewrites synced URL -> asset://ark-asset-99 for matching model
	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"ref-sd-virtual-1",
		"media_type":"video",
		"model":"doubao-seedance-2.0",
		"input":{
			"prompt":"test",
			"references":[
				{"kind":"image","role":"reference_image","url":"https://tos.example.com/portrait.png"},
				{"kind":"image","role":"reference_image","url":"https://tos.example.com/background.png"}
			]
		}
	}`))
	subRec := httptest.NewRecorder()
	b.handleMediaTaskSubmit(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body=%s", subRec.Code, subRec.Body.String())
	}
	if len(capturedSeedanceContent) < 3 {
		t.Fatalf("unexpected seedance content: %+v", capturedSeedanceContent)
	}
	img1, _ := capturedSeedanceContent[1]["image_url"].(map[string]any)
	img2, _ := capturedSeedanceContent[2]["image_url"].(map[string]any)
	if img1["url"] != "asset://ark-asset-99" {
		t.Fatalf("synced image url = %v, want asset://ark-asset-99", img1["url"])
	}
	if img2["url"] != "https://tos.example.com/background.png" {
		t.Fatalf("unsynced image url = %v, want original url", img2["url"])
	}

	// 6. Cross-Seedance model reuse: doubao-seedance-2.0 asset is reused by doubao-seedance-2.5
	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.5", "https://tos.example.com/portrait.png"); got != "asset://ark-asset-99" {
		t.Fatalf("cross-Seedance ResolveActiveArkAssetURI = %q, want asset://ark-asset-99", got)
	}
	// Non-Seedance model returns ""
	if got := b.ResolveActiveArkAssetURI("wan3.0-video", "https://tos.example.com/portrait.png"); got != "" {
		t.Fatalf("non-Seedance ResolveActiveArkAssetURI = %q, want empty", got)
	}

	// 7. Persistence across reload on same dataDir
	b2 := &Bridge{dataDir: b.dataDir, session: &persistedSession{DesktopToken: "dt-test", UserID: 7, Username: "tester"}}
	if got := b2.ResolveActiveArkAssetURI("doubao-seedance-2.0", "https://tos.example.com/portrait.png"); got != "asset://ark-asset-99" {
		t.Fatalf("reloaded ResolveActiveArkAssetURI = %q, want asset://ark-asset-99", got)
	}

	// 8. Cross-user isolation: UserID 8 must not see UserID 7's asset
	bOther := &Bridge{dataDir: b.dataDir, session: &persistedSession{DesktopToken: "dt-other", UserID: 8, Username: "other"}}
	if got := bOther.ResolveActiveArkAssetURI("doubao-seedance-2.0", "https://tos.example.com/portrait.png"); got != "" {
		t.Fatalf("cross-user ResolveActiveArkAssetURI = %q, want empty", got)
	}
}

func TestVirtualArkAssetConcurrentSyncDedupAndForceRetry(t *testing.T) {
	var uploadCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			n := uploadCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"id":     "ark-retry-" + string(rune('0'+n)),
					"status": "Pending",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-retry-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"id":            "ark-retry-1",
					"status":        "Failed",
					"url":           "https://tos.example.com/concurrent.png",
					"error_message": "moderation rejected",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       9,
		Username:     "u9",
		APIKey:       "sk-vid-u9",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
				URL:    "https://tos.example.com/concurrent.png",
				SHA256: "sha-concurrent-1",
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent sync[%d] err = %v", i, err)
		}
	}
	if uploadCalls.Load() != 1 {
		t.Fatalf("uploadCalls = %d, want 1", uploadCalls.Load())
	}

	stRec, err := b.GetArkVirtualAssetStatus(ctx, "ark-retry-1")
	if err != nil || stRec.Status != "Failed" || stRec.Error != "moderation rejected" {
		t.Fatalf("expected Failed status with error, got %+v, err=%v", stRec, err)
	}
	noRetry, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:    "https://tos.example.com/concurrent.png",
		SHA256: "sha-concurrent-1",
	})
	if err != nil || noRetry.Status != "Failed" || uploadCalls.Load() != 1 {
		t.Fatalf("expected cached Failed without retry, got %+v, calls=%d", noRetry, uploadCalls.Load())
	}
	retried, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:        "https://tos.example.com/concurrent.png",
		SHA256:     "sha-concurrent-1",
		ForceRetry: true,
	})
	if err != nil || retried.ArkAssetID != "ark-retry-2" || uploadCalls.Load() != 2 {
		t.Fatalf("expected ForceRetry to create ark-retry-2, got %+v, calls=%d, err=%v", retried, uploadCalls.Load(), err)
	}
}

func TestVirtualArkAssetSeedanceOnlyAndLazyRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			if got := r.Header.Get("Authorization"); got != "Bearer sk-vid-sd25" {
				http.Error(w, "unexpected key: "+got, http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"id":"ark-lazy-1","status":"Pending"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-lazy-1":
			if got := r.Header.Get("Authorization"); got != "Bearer sk-vid-sd25" {
				http.Error(w, "unexpected key: "+got, http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"id":"ark-lazy-1","status":"Active","url":"https://tos.example.com/lazy.png"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Account has wan3.0-video and doubao-seedance-2.5 (no 2.0) -> must pick 2.5, never wan3.0-video
	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       11,
		Username:     "u11",
		APIKey:       "sk-vid-sd25",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	// Explicit non-Seedance model must be rejected with errArkBadRequest
	if _, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:   "https://tos.example.com/lazy.png",
		Model: "wan3.0-video",
	}); err == nil || arkHTTPStatusForError(err) != http.StatusBadRequest {
		t.Fatalf("expected 400 bad request for wan3.0-video, got err=%v", err)
	}

	// Explicit Seedance 2.5 model
	rec, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:   "https://tos.example.com/lazy.png",
		Model: "doubao-seedance-2.5",
	})
	if err != nil || rec.Model != "doubao-seedance-2.5" || rec.Status != "Processing" {
		t.Fatalf("expected Processing record for doubao-seedance-2.5, got %+v, err=%v", rec, err)
	}

	// ResolveActiveArkAssetURI lazy-refreshes Processing -> Active and returns asset://ark-lazy-1
	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.5", "https://tos.example.com/lazy.png"); got != "asset://ark-lazy-1" {
		t.Fatalf("lazy-refreshed ResolveActiveArkAssetURI = %q, want asset://ark-lazy-1", got)
	}
}

func TestVirtualArkAssetSignedURLNormalizationAndSourceAssetID(t *testing.T) {
	var uploadCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			uploadCalls.Add(1)
			_, _ = w.Write([]byte(`{"data":{"id":"ark-signed-1","status":"Pending"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-signed-1":
			_, _ = w.Write([]byte(`{"data":{"id":"ark-signed-1","status":"Active","url":"https://tos.example.com/224_source_assets/a.png?X-Tos-Expires=1000&X-Tos-Signature=aaa"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       224,
		Username:     "u224",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	rec, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/224_source_assets/a.png?X-Tos-Expires=1000&X-Tos-Signature=aaa",
		SourceAssetID: "42",
		Name:          "a.png",
	})
	if err != nil {
		t.Fatalf("SyncVirtualArkAsset failed: %v", err)
	}
	if rec.ArkAssetID != "ark-signed-1" || rec.SourceAssetID != "42" {
		t.Fatalf("unexpected record: %+v", rec)
	}

	if _, err := b.GetArkVirtualAssetStatus(ctx, "ark-signed-1"); err != nil {
		t.Fatalf("GetArkVirtualAssetStatus failed: %v", err)
	}

	// Re-sync with refreshed signature + SourceAssetID
	dedupWithID, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/224_source_assets/a.png?X-Tos-Expires=9999&X-Tos-Signature=bbb",
		SourceAssetID: "42",
	})
	if err != nil || dedupWithID.Status != "Active" || uploadCalls.Load() != 1 {
		t.Fatalf("expected dedup with SourceAssetID, got %+v, calls=%d, err=%v", dedupWithID, uploadCalls.Load(), err)
	}

	// Re-sync with refreshed signature without SourceAssetID (falls back to normalized URL)
	dedupWithoutID, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL: "https://tos.example.com/224_source_assets/a.png?X-Tos-Expires=8888&X-Tos-Signature=ccc",
	})
	if err != nil || dedupWithoutID.Status != "Active" || uploadCalls.Load() != 1 {
		t.Fatalf("expected dedup without SourceAssetID, got %+v, calls=%d, err=%v", dedupWithoutID, uploadCalls.Load(), err)
	}

	// ResolveActiveArkAssetURI matches across different X-Tos-Expires signatures
	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.0", "https://tos.example.com/224_source_assets/a.png?X-Tos-Expires=7777&X-Tos-Signature=ddd"); got != "asset://ark-signed-1" {
		t.Fatalf("ResolveActiveArkAssetURI = %q, want asset://ark-signed-1", got)
	}

	// Error normalization checks
	if got := arkErrorMessage(errArkUnauthenticated); got != "请先登录账号后再使用方舟素材库" {
		t.Fatalf("arkErrorMessage(unauthenticated) = %q", got)
	}
	if got := arkErrorMessage(fmt.Errorf("%w: 方舟素材库仅支持 Seedance 系列视频模型", errArkBadRequest)); got != "方舟素材库仅支持 Seedance 系列视频模型" {
		t.Fatalf("arkErrorMessage(badRequest) = %q", got)
	}
}

func TestVirtualArkAssetPreservesBusinessQueryParams(t *testing.T) {
	var uploadCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			n := uploadCalls.Add(1)
			id := fmt.Sprintf("ark-qp-%d", n)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"id": id, "status": "Active"},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/api/assets/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/api/assets/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"id": id, "status": "Active"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       225,
		Username:     "u225",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	rec1, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL: "https://cdn.example.com/img?id=1&X-Tos-Expires=100&X-Tos-Signature=aaa",
	})
	if err != nil {
		t.Fatalf("sync id=1 failed: %v", err)
	}
	rec2, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL: "https://cdn.example.com/img?id=2&X-Tos-Expires=100&X-Tos-Signature=bbb",
	})
	if err != nil {
		t.Fatalf("sync id=2 failed: %v", err)
	}
	if uploadCalls.Load() != 2 || rec1.ArkAssetID == rec2.ArkAssetID {
		t.Fatalf("expected ?id=1 and ?id=2 to be distinct, calls=%d rec1=%+v rec2=%+v", uploadCalls.Load(), rec1, rec2)
	}

	// Same ?id=1 with different X-Tos-Expires and param order must deduplicate to rec1
	dedup, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL: "https://cdn.example.com/img?X-Tos-Expires=999&id=1&X-Tos-Signature=ccc",
	})
	if err != nil || uploadCalls.Load() != 2 || dedup.ArkAssetID != rec1.ArkAssetID {
		t.Fatalf("expected ?id=1 with refreshed signature to dedup to %s, got %+v, calls=%d, err=%v", rec1.ArkAssetID, dedup, uploadCalls.Load(), err)
	}

	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.0", "https://cdn.example.com/img?X-Tos-Expires=555&id=1"); got != "asset://"+rec1.ArkAssetID {
		t.Fatalf("ResolveActiveArkAssetURI = %q, want asset://%s", got, rec1.ArkAssetID)
	}
}

func TestVirtualArkAssetBackfillsSourceAssetIDOnURLFallback(t *testing.T) {
	var uploadCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			uploadCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"id": "ark-legacy-1", "status": "Active"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-legacy-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"id": "ark-legacy-1", "status": "Active"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       226,
		Username:     "u226",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	// Legacy record without SourceAssetID
	first, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL: "https://tos.example.com/226_source_assets/legacy.png?X-Tos-Expires=100",
	})
	if err != nil || first.SourceAssetID != "" {
		t.Fatalf("unexpected first sync: %+v, err=%v", first, err)
	}

	// Fallback hit with refreshed URL + SourceAssetID must backfill SourceAssetID without re-uploading
	second, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/226_source_assets/legacy.png?X-Tos-Expires=999",
		SourceAssetID: "99",
	})
	if err != nil || uploadCalls.Load() != 1 || second.Status != "Active" || second.SourceAssetID != "99" {
		t.Fatalf("expected backfilled SourceAssetID=99 without re-upload, got %+v, calls=%d, err=%v", second, uploadCalls.Load(), err)
	}

	listed, err := b.ListArkVirtualAssets(ctx, 1, 50)
	if err != nil || len(listed) != 1 || listed[0]["SourceAssetId"] != "99" {
		t.Fatalf("expected ListArkVirtualAssets to return SourceAssetId=99, got %+v, err=%v", listed, err)
	}
}

func TestVirtualArkAssetAutoMatchViaUploadSHA256(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/pg/source-assets/upload":
			_, _ = w.Write([]byte(`{"id":701,"name":"canvas.png","asset_type":"Image","source_url":"https://tos.example.com/source/701.png","status":"active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			_, _ = w.Write([]byte(`{"data":{"id":"ark-sha-1","status":"Active"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/pg/files/upload":
			_, _ = w.Write([]byte(`{"id":"file-999","content_url":"https://tos.example.com/tmp/upload-999.png?X-Tos-Expires=123"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       227,
		Username:     "u227",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	// 1. import-local uploads canvas image -> returns sourceAssetId & sha256
	router := gin.New()
	RegisterSourceAssetRoutes(router.Group("/api"), b)
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	impReq := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"`+dataURL+`","name":"canvas.png"}`))
	impReq.Header.Set("Content-Type", "application/json")
	impRec := httptest.NewRecorder()
	router.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusOK || !strings.Contains(impRec.Body.String(), `"sourceAssetId":"701"`) || !strings.Contains(impRec.Body.String(), `"sha256":"`) {
		t.Fatalf("import-local = (%d, %s)", impRec.Code, impRec.Body.String())
	}

	// 2. SyncVirtualArkAsset without explicit sha256 (resolved via sourceAssetId->sha256)
	arkRec, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/source/701.png",
		SourceAssetID: "701",
		Name:          "canvas.png",
	})
	if err != nil || arkRec.Status != "Active" || arkRec.SHA256 == "" {
		t.Fatalf("SyncVirtualArkAsset = (%+v, err=%v)", arkRec, err)
	}

	// 3. Same PNG uploaded via bridge_upload -> gets a brand new temp TOS URL
	createReq := httptest.NewRequest(http.MethodPost, "/v1/media/uploads", strings.NewReader(`{"kind":"image","mime":"image/png"}`))
	createRec := httptest.NewRecorder()
	b.handleUploadCreate(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("handleUploadCreate = %d, %s", createRec.Code, createRec.Body.String())
	}
	var createResp struct {
		Ticket string `json:"ticket"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &createResp)
	id, token, _ := strings.Cut(createResp.Ticket, ".")

	dataReq := httptest.NewRequest(http.MethodPut, "/v1/media/uploads/"+id+"/data?token="+token, bytes.NewReader(pngBytes))
	dataReq.SetPathValue("id", id)
	dataRec := httptest.NewRecorder()
	b.handleUploadData(dataRec, dataReq)
	if dataRec.Code != http.StatusOK {
		t.Fatalf("handleUploadData = %d, %s", dataRec.Code, dataRec.Body.String())
	}

	// 4. ResolveActiveArkAssetURI with the new temp TOS URL (even with different signature) hits asset://ark-sha-1 via SHA256
	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.0", "https://tos.example.com/tmp/upload-999.png?X-Tos-Expires=456"); got != "asset://ark-sha-1" {
		t.Fatalf("ResolveActiveArkAssetURI = %q, want asset://ark-sha-1", got)
	}
}

func TestListArkVirtualAssetsRefreshUpdatesProcessingAndThrottles(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var refreshCalls atomic.Int32
	var activeCalls atomic.Int32
	var throttleCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			_, _ = w.Write([]byte(`{"data":{"id":"ark-refresh-1","status":"Pending"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-refresh-1":
			refreshCalls.Add(1)
			_, _ = w.Write([]byte(`{"data":{"id":"ark-refresh-1","status":"Active","url":"https://tos.example.com/refresh.png"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-active-1":
			activeCalls.Add(1)
			_, _ = w.Write([]byte(`{"data":{"id":"ark-active-1","status":"Active"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-throttle-1":
			throttleCalls.Add(1)
			_, _ = w.Write([]byte(`{"data":{"id":"ark-throttle-1","status":"Pending"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       228,
		Username:     "u228",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	// Seed one Active and one Processing record
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:     228,
		Model:      "doubao-seedance-2.0",
		Key:        "active-key",
		SourceURL:  "https://tos.example.com/active.png",
		ArkAssetID: "ark-active-1",
		Status:     "Active",
	})
	if _, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL: "https://tos.example.com/refresh.png",
	}); err != nil {
		t.Fatalf("SyncVirtualArkAsset failed: %v", err)
	}

	router := gin.New()
	registerArkVirtualAssetRoutes(router.Group("/api"), b)
	req := httptest.NewRequest(http.MethodGet, "/api/yundashi/ark/assets/list?refresh=true", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list?refresh=true = (%d, %s)", rec.Code, rec.Body.String())
	}
	if refreshCalls.Load() != 1 || activeCalls.Load() != 0 {
		t.Fatalf("expected refreshCalls=1, activeCalls=0, got %d, %d", refreshCalls.Load(), activeCalls.Load())
	}

	// Verify persisted as Active
	b2 := &Bridge{dataDir: b.dataDir, session: &persistedSession{DesktopToken: "dt-test", UserID: 228, Username: "u228"}}
	if got := b2.ResolveActiveArkAssetURI("doubao-seedance-2.0", "https://tos.example.com/refresh.png"); got != "asset://ark-refresh-1" {
		t.Fatalf("reloaded ResolveActiveArkAssetURI = %q, want asset://ark-refresh-1", got)
	}

	// Throttle check: another Processing record refreshed twice within 4s only hits upstream once
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:     228,
		Model:      "doubao-seedance-2.0",
		Key:        "throttle-key",
		SourceURL:  "https://tos.example.com/throttle.png",
		ArkAssetID: "ark-throttle-1",
		Status:     "Processing",
	})
	_ = b.RefreshProcessingArkVirtualAssets(ctx)
	_ = b.RefreshProcessingArkVirtualAssets(ctx)
	if throttleCalls.Load() != 1 {
		t.Fatalf("expected throttleCalls=1 within 4s window, got %d", throttleCalls.Load())
	}
}

func TestVirtualArkAssetSHACacheUserIsolation(t *testing.T) {
	b := &Bridge{
		session: &persistedSession{DesktopToken: "dt-a", UserID: 301, Username: "userA"},
	}
	b.rememberSourceAssetSHA256("same-id", "sha-user-a")
	if got := b.lookupSourceAssetSHA256("same-id"); got != "sha-user-a" {
		t.Fatalf("userA lookup = %q, want sha-user-a", got)
	}

	b.mu.Lock()
	b.session = &persistedSession{DesktopToken: "dt-b", UserID: 302, Username: "userB"}
	b.mu.Unlock()
	if got := b.lookupSourceAssetSHA256("same-id"); got != "" {
		t.Fatalf("userB lookup = %q, want empty (isolated from userA)", got)
	}
}

func TestVerifyActiveArkAssetsSelfHealAndPreserveOn500(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var uploadCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-deleted-404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NotFound","message":"asset not found"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-err-500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream temporary error"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			n := uploadCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"id": fmt.Sprintf("ark-recreated-%d", n), "status": "Active"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       229,
		Username:     "u229",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	ctx := context.Background()

	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:     229,
		Model:      "doubao-seedance-2.0",
		Key:        "k-404",
		SourceURL:  "https://tos.example.com/deleted.png",
		ArkAssetID: "ark-deleted-404",
		Status:     "Active",
	})
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:     229,
		Model:      "doubao-seedance-2.0",
		Key:        "k-500",
		SourceURL:  "https://tos.example.com/keep500.png",
		ArkAssetID: "ark-err-500",
		Status:     "Active",
	})

	router := gin.New()
	registerArkVirtualAssetRoutes(router.Group("/api"), b)
	req := httptest.NewRequest(http.MethodGet, "/api/yundashi/ark/assets/list?verifyActive=true", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list?verifyActive=true = (%d, %s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ark-deleted-404") {
		t.Fatalf("expected ark-deleted-404 to be removed, got %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ark-err-500") {
		t.Fatalf("expected ark-err-500 to be preserved on 500, got %s", rec.Body.String())
	}

	// SyncVirtualArkAsset hitting a stale 404 Active record deletes it and re-uploads
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:     229,
		Model:      "doubao-seedance-2.0",
		Key:        "k-404-sync",
		SourceURL:  "https://tos.example.com/resync.png",
		ArkAssetID: "ark-deleted-404",
		Status:     "Active",
	})
	resynced, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL: "https://tos.example.com/resync.png",
	})
	if err != nil || uploadCalls.Load() != 1 || resynced.ArkAssetID != "ark-recreated-1" {
		t.Fatalf("expected resync to re-upload ark-recreated-1, got %+v, calls=%d, err=%v", resynced, uploadCalls.Load(), err)
	}
}

func TestVerifyActiveReconcilesAgainstSourceAssets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var pgStatus atomic.Int32
	pgStatus.Store(http.StatusOK)
	var pgBody atomic.Value
	pgBody.Store(`{"assets":[{"id":15,"name":"a.jpg","asset_type":"Image","source_url":"https://tos.example.com/a.jpg","status":"active","channels":[]},{"id":16,"name":"b.jpg","asset_type":"Image","source_url":"https://tos.example.com/b.jpg","status":"active","channels":[]}]}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/pg/source-assets":
			if pgStatus.Load() != http.StatusOK {
				w.WriteHeader(int(pgStatus.Load()))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			body, _ := pgBody.Load().(string)
			_, _ = w.Write([]byte(body))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/api/assets/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/api/assets/")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"id":"` + id + `","status":"Active"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       230,
		Username:     "u230",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)

	// desktop_upload record (id=15, channels=[]) and server_channel record (id=16, channels=[])
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:        230,
		Model:         "doubao-seedance-2.0",
		Origin:        arkOriginDesktopUpload,
		Key:           "src:15",
		SourceAssetID: "15",
		SourceURL:     "https://tos.example.com/a.jpg",
		ArkAssetID:    "ark-desktop-200",
		Status:        "Active",
	})
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:        230,
		Model:         "doubao-seedance-2.0",
		Origin:        arkOriginServerChannel,
		Key:           "src:16",
		SourceAssetID: "16",
		SourceURL:     "https://tos.example.com/b.jpg",
		ArkAssetID:    "ark-server-stale",
		Status:        "Active",
	})

	router := gin.New()
	registerArkVirtualAssetRoutes(router.Group("/api"), b)

	// Case 1: /pg/source-assets returns 500 -> must preserve both records
	pgStatus.Store(http.StatusInternalServerError)
	req1 := httptest.NewRequest(http.MethodGet, "/api/yundashi/ark/assets/list?verifyActive=true", nil)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), "ark-desktop-200") || !strings.Contains(rec1.Body.String(), "ark-server-stale") {
		t.Fatalf("expected both preserved on /pg/source-assets 500, got (%d, %s)", rec1.Code, rec1.Body.String())
	}

	// Case 2: id=15 and id=16 both in /pg/source-assets with channels:[] ->
	// desktop_upload (ark-desktop-200) MUST be preserved in both ListSourceAssets and verifyActive=true,
	// while server_channel (ark-server-stale) MUST be removed.
	pgStatus.Store(http.StatusOK)
	if _, err := b.ListSourceAssets(context.Background(), 0, "", ""); err != nil {
		t.Fatalf("ListSourceAssets failed: %v", err)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/yundashi/ark/assets/list?verifyActive=true", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "ark-desktop-200") || strings.Contains(rec2.Body.String(), "ark-server-stale") {
		t.Fatalf("expected ark-desktop-200 preserved and ark-server-stale removed, got (%d, %s)", rec2.Code, rec2.Body.String())
	}

	// Case 3: id=15 completely deleted from /pg/source-assets -> verifyActive=true removes ark-desktop-200
	pgBody.Store(`{"assets":[]}`)
	req3 := httptest.NewRequest(http.MethodGet, "/api/yundashi/ark/assets/list?verifyActive=true", nil)
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK || strings.Contains(rec3.Body.String(), "ark-desktop-200") {
		t.Fatalf("expected ark-desktop-200 removed when sourceAssetId=15 deleted, got (%d, %s)", rec3.Code, rec3.Body.String())
	}
}

func TestSyncVirtualArkAssetReturnsLatestFailedAndStatus404Chinese(t *testing.T) {
	gin.SetMode(gin.TestMode)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-now-failed":
			_, _ = w.Write([]byte(`{"data":{"id":"ark-now-failed","status":"Failed","error_message":"image rejected"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-deleted-404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NotFound","message":"asset not found"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       232,
		Username:     "u232",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)

	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:     232,
		Model:      "doubao-seedance-2.0",
		Origin:     arkOriginDesktopUpload,
		Key:        "k-failed",
		SourceURL:  "https://tos.example.com/failed.png",
		ArkAssetID: "ark-now-failed",
		Status:     "Active",
	})

	rec, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL: "https://tos.example.com/failed.png",
	})
	if err != nil || rec.Status != "Failed" || rec.Error != "image rejected" {
		t.Fatalf("expected latest Failed status, got %+v, err=%v", rec, err)
	}

	router := gin.New()
	registerArkVirtualAssetRoutes(router.Group("/api"), b)
	req := httptest.NewRequest(http.MethodGet, "/api/yundashi/ark/assets/status?id=ark-deleted-404", nil)
	httpRec := httptest.NewRecorder()
	router.ServeHTTP(httpRec, req)
	if httpRec.Code != http.StatusNotFound || !strings.Contains(httpRec.Body.String(), "方舟素材不存在，请重新提交审核") {
		t.Fatalf("expected 404 with Chinese message, got (%d, %s)", httpRec.Code, httpRec.Body.String())
	}
}

func TestSyncVirtualArkAssetAutoComputesSHA256FromSourceURL(t *testing.T) {
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/source/direct.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"id":"ark-auto-sha-1","status":"Active"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       231,
		Username:     "u231",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)

	rec, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:           srv.URL + "/source/direct.png",
		SourceAssetID: "88",
		Name:          "direct.png",
	})
	if err != nil || rec.SHA256 == "" {
		t.Fatalf("expected auto-computed SHA256, got %+v, err=%v", rec, err)
	}
	if got := b.lookupSourceAssetSHA256("88"); got != rec.SHA256 {
		t.Fatalf("lookupSourceAssetSHA256(88) = %q, want %q", got, rec.SHA256)
	}
}

func TestResolveActiveArkAssetURIBlocksFailedRecord(t *testing.T) {
	var upstreamHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		http.NotFound(w, r)
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       240,
		Username:     "u240",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:     240,
		Model:      "doubao-seedance-2.0",
		Origin:     arkOriginDesktopUpload,
		Key:        "src:240",
		SHA256:     "deadbeef11112222333344445555666677778888999900001111222233334444",
		SourceURL:  "https://tos.example.com/failed.png",
		ArkAssetID: "ark-failed-1",
		Status:     "Failed",
		Error:      "审核未通过",
	})

	if _, err := b.ResolveActiveArkAssetURIWithCheck("doubao-seedance-2.0", "https://tos.example.com/failed.png?X-Tos-Expires=123"); !errors.Is(err, errArkAssetFailed) {
		t.Fatalf("expected errArkAssetFailed by URL, got %v", err)
	}

	b.rememberUploadURLSHA256("https://tos.example.com/reupload.png", "deadbeef11112222333344445555666677778888999900001111222233334444")
	if _, err := b.ResolveActiveArkAssetURIWithCheck("doubao-seedance-2.0", "https://tos.example.com/reupload.png"); !errors.Is(err, errArkAssetFailed) {
		t.Fatalf("expected errArkAssetFailed by SHA256, got %v", err)
	}

	submitReq := mediaSubmitRequest{
		MediaType: "video",
		Model:     "doubao-seedance-2.0",
		Operation: "image_to_video",
		TaskRef:   "11111111-1111-1111-1111-111111111111",
	}
	submitReq.Input.Prompt = "test"
	submitReq.Input.References = []mediaSubmitReference{{Role: "first_frame", Kind: "image", URL: "https://tos.example.com/failed.png"}}
	res, err := b.submitMediaTask(context.Background(), submitReq)
	if err != nil {
		t.Fatalf("submitMediaTask unexpected err: %v", err)
	}
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(res.Body), "参考图方舟审核未通过") {
		t.Fatalf("expected 400 ark_asset_review_failed, got %d %s", res.StatusCode, string(res.Body))
	}
	if upstreamHits != 0 {
		t.Fatalf("expected 0 upstream hits when blocked, got %d", upstreamHits)
	}
}

func TestSyncVirtualArkAssetDeduplicatesBySHA256AndForceRetryFailed(t *testing.T) {
	var uploadCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/assets/upload":
			uploadCount++
			_, _ = fmt.Fprintf(w, `{"AssetId":"ark-retry-%d","Status":"Processing"}`, uploadCount)
		case "/v1/api/assets/ark-active-sha":
			_, _ = w.Write([]byte(`{"AssetId":"ark-active-sha","Status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       241,
		Username:     "u241",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	const sameSHA = "1111222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:        241,
		Model:         "doubao-seedance-2.0",
		Origin:        arkOriginDesktopUpload,
		Key:           "src:35",
		SourceAssetID: "35",
		SHA256:        sameSHA,
		SourceURL:     "https://tos.example.com/35.png",
		ArkAssetID:    "ark-active-sha",
		Status:        "Active",
	})

	rec, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/52.png",
		SourceAssetID: "52",
		SHA256:        sameSHA,
		Name:          "镜头3 首帧",
	})
	if err != nil || rec.ArkAssetID != "ark-active-sha" || uploadCount != 0 {
		t.Fatalf("expected SHA256 dedup reuse without upload, got rec=%+v err=%v uploadCount=%d", rec, err, uploadCount)
	}

	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:        241,
		Model:         "doubao-seedance-2.0",
		Origin:        arkOriginDesktopUpload,
		Key:           "src:99",
		SourceAssetID: "99",
		SourceURL:     "https://tos.example.com/99.png",
		ArkAssetID:    "ark-failed-99",
		Status:        "Failed",
	})
	retried, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/99.png",
		SourceAssetID: "99",
		ForceRetry:    true,
	})
	if err != nil || retried.ArkAssetID != "ark-retry-1" || uploadCount != 1 {
		t.Fatalf("expected forceRetry to re-upload Failed record, got rec=%+v err=%v uploadCount=%d", retried, err, uploadCount)
	}
}

func TestSyncVirtualArkAssetUploadUsesLongTimeoutClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/api/assets/upload":
			_, _ = w.Write([]byte(`{"AssetId":"ark-long-1","Status":"Processing"}`))
		case "/v1/api/assets/ark-long-1":
			_, _ = w.Write([]byte(`{"AssetId":"ark-long-1","Status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-test",
		UserID:       242,
		Username:     "u242",
		APIKey:       "sk-vid-sd20",
	})
	b.keys = newKeyPool(b)
	if b.uploadHTTPClient().Timeout < 120*time.Second {
		t.Fatalf("expected uploadHTTPClient timeout >= 120s, got %v", b.uploadHTTPClient().Timeout)
	}

	var uploadClientHits int
	b.uploadClient = &http.Client{
		Timeout: 180 * time.Second,
		Jar:     b.jar,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v1/api/assets/upload" {
				uploadClientHits++
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	}

	rec, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/long.png",
		SourceAssetID: "242",
		SHA256:        "2222333344445555666677778888999900001111aaaabbbbccccddddeeeeffff",
	})
	if err != nil || rec.ArkAssetID != "ark-long-1" || uploadClientHits != 1 {
		t.Fatalf("expected /v1/api/assets/upload to use uploadHTTPClient, got rec=%+v err=%v hits=%d", rec, err, uploadClientHits)
	}
	if _, err := b.GetArkVirtualAssetStatus(context.Background(), "ark-long-1"); err != nil {
		t.Fatalf("GetArkVirtualAssetStatus failed: %v", err)
	}
	if uploadClientHits != 1 {
		t.Fatalf("expected status query not to use uploadHTTPClient, got hits=%d", uploadClientHits)
	}
}

func TestArkUpstream401InvalidatesExpiredSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_api_key","message":"unauthorized"}}`))
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-401",
		UserID:       250,
		Username:     "u250",
		APIKey:       "sk-expired",
	})
	b.keys = newKeyPool(b)
	b.catalog = newCatalogCache(b)

	if !b.isAuthenticated() {
		t.Fatal("expected authenticated before 401")
	}
	_, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:    "https://tos.example.com/u250.png",
		SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	if !errors.Is(err, errArkUnauthenticated) {
		t.Fatalf("expected errArkUnauthenticated, got %v", err)
	}
	if b.isAuthenticated() {
		t.Fatal("expected bridge session invalidated after ark upstream 401")
	}
}

func TestDeleteArkVirtualAssetTombstonePreventsResurrection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/api/assets/upload":
			_, _ = w.Write([]byte(`{"data":{"id":"ark-del-1","status":"Active"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/api/assets/ark-del-1":
			_, _ = w.Write([]byte(`{"data":{"id":"ark-del-1","status":"Active","url":"https://tos.example.com/del.png"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-del",
		UserID:       251,
		Username:     "u251",
		APIKey:       "sk-del",
	})
	b.dataDir = dataDir
	b.keys = newKeyPool(b)

	rec, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/del.png",
		SourceAssetID: "src-del-1",
		SHA256:        "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	})
	if err != nil || rec.ArkAssetID != "ark-del-1" {
		t.Fatalf("initial sync failed: rec=%+v err=%v", rec, err)
	}

	if deleted := b.deleteArkRecordByAssetID(251, "ark-del-1"); !deleted {
		t.Fatal("expected deleteArkRecordByAssetID to return true")
	}

	// Simulate fresh reload from disk to verify tombstone persistence.
	b2 := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-del",
		UserID:       251,
		Username:     "u251",
		APIKey:       "sk-del",
	})
	b2.dataDir = dataDir
	b2.keys = newKeyPool(b2)

	// Re-reconciling server channel or querying status must not resurrect deleted asset.
	b2.reconcileSourceAssetArkChannel(251, "src-del-1", "https://tos.example.com/del.png", "del.png", "Image", "ark-del-1", "Active", "")
	_, _ = b2.GetArkVirtualAssetStatus(context.Background(), "ark-del-1")

	items, err := b2.ListArkVirtualAssets(context.Background(), 1, 50)
	if err != nil {
		t.Fatalf("ListArkVirtualAssets failed: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected passive reconcile/status to keep deleted ark asset hidden, got %+v", items)
	}

	// Explicit user re-sync must revive the tombstone and persist the asset again.
	revived, err := b2.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:           "https://tos.example.com/del.png",
		SourceAssetID: "src-del-1",
		SHA256:        "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	})
	if err != nil || revived == nil || revived.ArkAssetID != "ark-del-1" {
		t.Fatalf("expected explicit SyncVirtualArkAsset to revive ark-del-1, got %+v, err=%v", revived, err)
	}
	itemsAfterRevive, err := b2.ListArkVirtualAssets(context.Background(), 1, 50)
	if err != nil {
		t.Fatalf("ListArkVirtualAssets after revive failed: %v", err)
	}
	if len(itemsAfterRevive) != 1 || itemsAfterRevive[0]["Id"] != "ark-del-1" {
		t.Fatalf("expected revived ark-del-1 in list, got %+v", itemsAfterRevive)
	}
}

func TestResolveActiveArkAssetURIWithSignedQueryParams(t *testing.T) {
	b := newTestBridge(t, "http://127.0.0.1:1", &persistedSession{
		DesktopToken: "dt-signed",
		UserID:       252,
		Username:     "u252",
		APIKey:       "sk-signed",
	})
	b.upsertArkRecord(arkVirtualAssetRecord{
		UserID:     252,
		Model:      "doubao-seedance-2.5",
		Origin:     arkOriginDesktopUpload,
		Key:        "url:signed-img",
		SourceURL:  "https://oss.example.com/assets/hero.png?OSSAccessKeyId=abc&Expires=1000&Signature=sig1",
		ArkAssetID: "ark-signed-99",
		Status:     "Active",
	})

	got, err := b.ResolveActiveArkAssetURIWithCheck("doubao-seedance-2.5", "https://oss.example.com/assets/hero.png?OSSAccessKeyId=xyz&Expires=9999&Signature=sig2")
	if err != nil || got != "asset://ark-signed-99" {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, "asset://ark-signed-99")
	}
}

func TestSourceAssetOver100MBReturnsClearChineseError(t *testing.T) {
	b := newTestBridge(t, "http://127.0.0.1:1", &persistedSession{
		DesktopToken: "dt-big",
		UserID:       253,
		Username:     "u253",
		APIKey:       "sk-big",
	})
	oversized := make([]byte, maxSourceAssetUpload+1)
	_, err := b.UploadSourceAsset(context.Background(), "huge.mp4", "video", "huge.mp4", oversized)
	if err == nil || !strings.Contains(err.Error(), "100MB") || !strings.Contains(err.Error(), "文件大小超过") {
		t.Fatalf("expected clear Chinese >100MB error, got %v", err)
	}
}

func TestArk401SynchronizesAllEndpointsUnauthenticated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_api_key","message":"unauthorized"}}`))
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-401-sync",
		UserID:       254,
		Username:     "u254",
		APIKey:       "sk-401-sync",
		BridgeAPIKey: "sk-yundashi-254",
	})
	b.dataDir = t.TempDir()
	b.keys = newKeyPool(b)
	b.catalog = newCatalogCache(b)

	// Pre-populate points panel cache to verify invalidateExpiredSession clears it.
	pm := b.ensurePointsManager()
	pm.saveCachedPanel(254, &PointsPanelData{
		Balance: PointsBalance{Total: "500", Free: "100", Member: "200", Recharge: "200"},
	})

	// Trigger Ark upstream 401.
	_, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:    "https://tos.example.com/u254.png",
		SHA256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
	})
	if !errors.Is(err, errArkUnauthenticated) {
		t.Fatalf("expected errArkUnauthenticated, got %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api")
	RegisterSourceAssetRoutes(api, b)

	// 1. /api/yundashi/ark/assets/list -> 401
	arkRec := httptest.NewRecorder()
	r.ServeHTTP(arkRec, httptest.NewRequest(http.MethodGet, "/api/yundashi/ark/assets/list", nil))
	if arkRec.Code != http.StatusUnauthorized {
		t.Fatalf("/api/yundashi/ark/assets/list status = %d, want 401 (body=%s)", arkRec.Code, arkRec.Body.String())
	}

	// 2. /api/yundashi/source-assets -> authenticated: false
	srcRec := httptest.NewRecorder()
	r.ServeHTTP(srcRec, httptest.NewRequest(http.MethodGet, "/api/yundashi/source-assets", nil))
	if srcRec.Code != http.StatusOK || !strings.Contains(srcRec.Body.String(), `"authenticated":false`) {
		t.Fatalf("/api/yundashi/source-assets expected authenticated=false, got %d %s", srcRec.Code, srcRec.Body.String())
	}

	// 3. /api/yundashi/points/panel -> 401 (not stale 200 cache)
	ptsRec := httptest.NewRecorder()
	r.ServeHTTP(ptsRec, httptest.NewRequest(http.MethodGet, "/api/yundashi/points/panel", nil))
	if ptsRec.Code != http.StatusUnauthorized {
		t.Fatalf("/api/yundashi/points/panel status = %d, want 401 (body=%s)", ptsRec.Code, ptsRec.Body.String())
	}

	// 4. /v1/beeftv/connection -> 401 auth_expired
	connRec := httptest.NewRecorder()
	b.handleGetConnection(connRec, httptest.NewRequest(http.MethodGet, "/v1/beeftv/connection", nil))
	if connRec.Code != http.StatusUnauthorized {
		t.Fatalf("/v1/beeftv/connection status = %d, want 401 (body=%s)", connRec.Code, connRec.Body.String())
	}
}

func TestArk401WithValidSessionDoesNotInvalidateSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/desktop-auth/session" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_api_key","message":"ark key denied"}}`))
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-401-valid",
		UserID:       255,
		Username:     "u255",
		APIKey:       "sk-401-denied",
		BridgeAPIKey: "sk-yundashi-255",
	})
	b.dataDir = t.TempDir()
	b.keys = newKeyPool(b)
	b.catalog = newCatalogCache(b)

	_, err := b.SyncVirtualArkAsset(context.Background(), syncVirtualArkAssetRequest{
		URL:    "https://tos.example.com/u255.png",
		SHA256: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	})
	if err == nil || errors.Is(err, errArkUnauthenticated) {
		t.Fatalf("expected non-session key permission error, got %v", err)
	}
	if !strings.Contains(err.Error(), "模型密钥无方舟素材权限") {
		t.Fatalf("unexpected error message: %v", err)
	}
	if !b.isAuthenticated() {
		t.Fatal("expected session to remain authenticated when desktop-auth/session succeeds")
	}
}

func TestArkDeletedIDsCapEvictsOldest(t *testing.T) {
	b := newTestBridge(t, "http://127.0.0.1:1", &persistedSession{
		DesktopToken: "dt-cap",
		UserID:       256,
		Username:     "u256",
		APIKey:       "sk-cap",
	})
	b.dataDir = t.TempDir()
	st := b.arkStore()
	st.mu.Lock()
	b.ensureArkStoreLoadedLocked(st)
	for i := 0; i < maxArkDeletedIDs+20; i++ {
		st.deletedIDs[arkUserScopedKey(256, fmt.Sprintf("ark-cap-%04d", i))] = int64(1000 + i)
	}
	st.pruneDeletedIDsLocked()
	gotLen := len(st.deletedIDs)
	_, oldestExists := st.deletedIDs[arkUserScopedKey(256, "ark-cap-0000")]
	_, newestExists := st.deletedIDs[arkUserScopedKey(256, fmt.Sprintf("ark-cap-%04d", maxArkDeletedIDs+19))]
	st.mu.Unlock()

	if gotLen != maxArkDeletedIDs {
		t.Fatalf("deletedIDs len = %d, want %d", gotLen, maxArkDeletedIDs)
	}
	if oldestExists {
		t.Fatal("expected oldest tombstone ark-cap-0000 to be evicted")
	}
	if !newestExists {
		t.Fatal("expected newest tombstone to remain retained")
	}
}

func TestFetchBalanceRejectsDegradedNullPoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{"points":null,"quota_display_type":"TOKENS","wallet_quota":0,"wallet_balance":0}}`))
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt-bal-null",
		UserID:       257,
		Username:     "u257",
		APIKey:       "sk-bal-null",
	})
	if _, ok := b.fetchBalance(context.Background()); ok {
		t.Fatal("expected fetchBalance to return ok=false for degraded points=null payload")
	}
}
