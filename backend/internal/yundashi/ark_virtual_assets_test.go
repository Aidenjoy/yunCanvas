package yundashi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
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
		VideoKeys: []DesktopVideoKey{
			{Model: "doubao-seedance-2.0", APIKey: "sk-vid-sd20"},
			{Model: "doubao-seedance-2.5", APIKey: "sk-vid-sd25"},
		},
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

	// 6. Model mismatch must NOT rewrite to another model's asset:// (returns "")
	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.5", "https://tos.example.com/portrait.png"); got != "" {
		t.Fatalf("mismatched model ResolveActiveArkAssetURI = %q, want empty", got)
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
		VideoKeys:    []DesktopVideoKey{{Model: "doubao-seedance-2.0", APIKey: "sk-vid-u9"}},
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
		VideoKeys: []DesktopVideoKey{
			{Model: "wan3.0-video", APIKey: "sk-vid-wan3"},
			{Model: "doubao-seedance-2.5", APIKey: "sk-vid-sd25"},
		},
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

	// Unspecified model falls back to doubao-seedance-2.5
	rec, err := b.SyncVirtualArkAsset(ctx, syncVirtualArkAssetRequest{
		URL: "https://tos.example.com/lazy.png",
	})
	if err != nil || rec.Model != "doubao-seedance-2.5" || rec.Status != "Processing" {
		t.Fatalf("expected Processing record for doubao-seedance-2.5, got %+v, err=%v", rec, err)
	}

	// ResolveActiveArkAssetURI lazy-refreshes Processing -> Active and returns asset://ark-lazy-1
	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.5", "https://tos.example.com/lazy.png"); got != "asset://ark-lazy-1" {
		t.Fatalf("lazy-refreshed ResolveActiveArkAssetURI = %q, want asset://ark-lazy-1", got)
	}
}
