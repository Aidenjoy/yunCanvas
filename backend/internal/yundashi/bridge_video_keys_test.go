package yundashi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestPersistedSessionEffectiveVideoKeys(t *testing.T) {
	// 1. Multi-key array takes precedence
	s1 := &persistedSession{
		VideoAPIKey: "sk-legacy",
		VideoModel:  "legacy-model",
		VideoKeys: []DesktopVideoKey{
			{Model: " doubao-seedance-2.0 ", APIKey: " sk-sd-1 ", Video4K: false},
			{Model: "wan3.0-video", APIKey: "   ", Video4K: false},
			{Model: "wan3.0-video", APIKey: "sk-wan-1", Video4K: true},
		},
	}
	got1 := s1.effectiveVideoKeys()
	if len(got1) != 2 || got1[0].APIKey != "sk-sd-1" || got1[0].Model != "doubao-seedance-2.0" || got1[1].APIKey != "sk-wan-1" || !got1[1].Video4K {
		t.Fatalf("unexpected effectiveVideoKeys: %+v", got1)
	}

	// 2. Legacy single-key fallback when VideoKeys is empty
	s2 := &persistedSession{
		VideoAPIKey: " sk-legacy ",
		VideoModel:  " kling-v2 ",
		Video4K:     true,
	}
	got2 := s2.effectiveVideoKeys()
	if len(got2) != 1 || got2[0].APIKey != "sk-legacy" || got2[0].Model != "kling-v2" || !got2[0].Video4K {
		t.Fatalf("unexpected legacy fallback: %+v", got2)
	}
}

func TestKeyPoolSelectsByModelAnd4K(t *testing.T) {
	b := &Bridge{
		session: &persistedSession{
			DesktopToken: "dt",
			VideoKeys: []DesktopVideoKey{
				{Model: "doubao-seedance-2.0", APIKey: "sk-sd-std", Video4K: false},
				{Model: "doubao-seedance-2.0", APIKey: "sk-sd-4k", Video4K: true},
				{Model: "wan3.0-video", APIKey: "sk-wan-4k-only", Video4K: true},
			},
		},
	}
	kp := newKeyPool(b)
	ctx := context.Background()

	// Non-4K prefers non-4K key
	if k, err := kp.ResolveKeyForRequest(ctx, "/api/v3/contents/generations/tasks", "doubao-seedance-2.0", false); err != nil || k != "sk-sd-std" {
		t.Fatalf("std key = (%q, %v), want sk-sd-std", k, err)
	}
	// 4K strictly selects 4K key
	if k, err := kp.ResolveKeyForRequest(ctx, "/api/v3/contents/generations/tasks", "doubao-seedance-2.0", true); err != nil || k != "sk-sd-4k" {
		t.Fatalf("4k key = (%q, %v), want sk-sd-4k", k, err)
	}
	// Non-4K falls back to 4K-only key when model only has 4K key
	if k, err := kp.ResolveKeyForRequest(ctx, "/api/v1/services/aigc/video-generation/video-synthesis", "wan3.0-video", false); err != nil || k != "sk-wan-4k-only" {
		t.Fatalf("4k-only fallback = (%q, %v), want sk-wan-4k-only", k, err)
	}
	// Unconfigured model fails
	if _, err := kp.ResolveKeyForRequest(ctx, "/v1/videos", "kling-v2", false); err == nil {
		t.Fatalf("expected error for unconfigured model kling-v2")
	}
}

func TestCatalogFetchMergesMultipleVideoKeysAndDeduplicates(t *testing.T) {
	var mu sync.Mutex
	seenAuth := make([]string, 0, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/modelsinfo/canvas" {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		mu.Lock()
		seenAuth = append(seenAuth, auth)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch auth {
		case "Bearer sk-lang":
			_, _ = w.Write([]byte(`{"data":[{"id":"deepseek-v4","type":"text"}]}`))
		case "Bearer sk-v1":
			_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedance-2.0","type":"video"}]}`))
		case "Bearer sk-v2":
			_, _ = w.Write([]byte(`{"data":[{"id":"doubao-seedance-2.0","type":"video"},{"id":"wan3.0-video","type":"video"}]}`))
		case "Bearer sk-v3":
			_, _ = w.Write([]byte(`{"data":[{"id":"kling-v2","type":"video"}]}`))
		default:
			_, _ = w.Write([]byte(`{"data":[]}`))
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken:   "dt",
		LanguageAPIKey: "sk-lang",
		VideoKeys: []DesktopVideoKey{
			{Model: "doubao-seedance-2.0", APIKey: "sk-v1"},
			{Model: "wan3.0-video", APIKey: "sk-v2"},
			{Model: "kling-v2", APIKey: "sk-v3"},
		},
	})
	b.catalog = &catalogCache{bridge: b}
	models, err := b.catalog.fetchCatalogModels(context.Background(), b.session)
	if err != nil {
		t.Fatalf("fetchCatalogModels failed: %v", err)
	}
	if len(models) != 4 {
		t.Fatalf("merged models count = %d, want 4: %+v", len(models), models)
	}
	if len(seenAuth) != 4 {
		t.Fatalf("seenAuth count = %d, want 4: %+v", len(seenAuth), seenAuth)
	}
}

func TestMultiModelMediaSubmitAndQueryUsesBoundKey(t *testing.T) {
	var mu sync.Mutex
	authByPath := make(map[string]string)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authByPath[r.Method+" "+r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			_, _ = w.Write([]byte(`{"id":"cgt-sd-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/contents/generations/tasks/cgt-sd-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      "cgt-sd-1",
				"status":  "succeeded",
				"content": map[string]any{"video_url": "https://cdn.example.com/sd.mp4"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
			_, _ = w.Write([]byte(`{"output":{"task_id":"wan-1"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/wan-1":
			_, _ = w.Write([]byte(`{"output":{"task_id":"wan-1","task_status":"SUCCEEDED","video_url":"https://cdn.example.com/wan.mp4"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{
		DesktopToken: "dt",
		VideoKeys: []DesktopVideoKey{
			{Model: "doubao-seedance-2.0", APIKey: "sk-sd-bound", Video4K: false},
			{Model: "wan3.0-video", APIKey: "sk-wan-bound", Video4K: false},
		},
	})

	// Submit Seedance
	r1 := httptest.NewRecorder()
	b.handleMediaTaskSubmit(r1, httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-sd","media_type":"video","model":"doubao-seedance-2.0","input":{"prompt":"p1"}}`)))
	if r1.Code != http.StatusOK {
		t.Fatalf("seedance submit = %d %s", r1.Code, r1.Body.String())
	}
	q1 := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-sd?media_type=video", nil)
	q1.SetPathValue("task_ref", "ref-sd")
	qr1 := httptest.NewRecorder()
	b.handleMediaTaskQuery(qr1, q1)
	if qr1.Code != http.StatusOK {
		t.Fatalf("seedance query = %d %s", qr1.Code, qr1.Body.String())
	}

	// Submit Wan3
	r2 := httptest.NewRecorder()
	b.handleMediaTaskSubmit(r2, httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{"task_ref":"ref-wan","media_type":"video","model":"wan3.0-video","input":{"prompt":"p2"}}`)))
	if r2.Code != http.StatusOK {
		t.Fatalf("wan submit = %d %s", r2.Code, r2.Body.String())
	}
	q2 := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-wan?media_type=video", nil)
	q2.SetPathValue("task_ref", "ref-wan")
	qr2 := httptest.NewRecorder()
	b.handleMediaTaskQuery(qr2, q2)
	if qr2.Code != http.StatusOK {
		t.Fatalf("wan query = %d %s", qr2.Code, qr2.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(authByPath) != 4 {
		t.Fatalf("expected 4 upstream calls (submit+query for both models), got %+v", authByPath)
	}
}
