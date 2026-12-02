package yundashi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestBridge(t *testing.T, serverURL string, sess *persistedSession) *Bridge {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	return &Bridge{
		contract:   RuntimeContract{Version: 1, UtokenBaseURL: serverURL},
		dataDir:    t.TempDir(),
		httpClient: &http.Client{Jar: jar},
		jar:        jar,
		session:    sess,
		pending:    make(map[string]*pendingAuth),
		uploads:    make(map[string]*uploadTicket),
	}
}

func TestListSourceAssetsUnauthenticated(t *testing.T) {
	b := newTestBridge(t, "http://127.0.0.1:1", nil)
	res, err := b.ListSourceAssets(context.Background(), 0, "", "")
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if res.Authenticated || res.Reason != "unauthenticated" || len(res.Items) != 0 {
		t.Fatalf("unexpected unauthenticated result: %+v", res)
	}
}

func TestListSourceAssetsPaginationFilterAnd401Retry(t *testing.T) {
	var listCalls atomic.Int32
	var sessionCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/session":
			sessionCalls.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "fresh-cookie", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/pg/source-assets":
			n := listCalls.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if got := r.URL.Query().Get("start_idx"); got != "20" {
				t.Fatalf("start_idx = %q, want 20", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"assets": []map[string]any{
					{"id": 1, "name": "hero-banner.png", "asset_type": "Image", "source_url": "https://cdn.example.com/1.png", "file_size": 1024, "status": "active", "created_at": 1764570000},
					{"id": 2, "name": "intro-clip.mp4", "asset_type": "Video", "source_url": "https://cdn.example.com/2.mp4", "file_size": 2048, "status": "active", "created_at": "2026-12-01T00:00:00Z"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt-1", UserID: 7})
	res, err := b.ListSourceAssets(context.Background(), 20, "image", "hero")
	if err != nil {
		t.Fatalf("ListSourceAssets failed: %v", err)
	}
	if !res.Authenticated || len(res.Items) != 1 || res.Items[0].ID != "1" || res.Items[0].MediaType != "image" {
		t.Fatalf("unexpected items: %+v", res)
	}
	if res.NextStartIdx != 22 || res.HasMore {
		t.Fatalf("unexpected pagination: %+v", res)
	}
	if sessionCalls.Load() < 2 || listCalls.Load() != 2 {
		t.Fatalf("expected 401 retry: sessionCalls=%d listCalls=%d", sessionCalls.Load(), listCalls.Load())
	}
}

func TestDownloadAndUploadSourceAsset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/files/sample.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("png-bytes"))
		case "/pg/source-assets/upload":
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
				t.Fatalf("unexpected content-type: %s", r.Header.Get("Content-Type"))
			}
			_, _ = io.ReadAll(r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 99, "name": "uploaded.png", "asset_type": "Image", "source_url": "https://cdn.example.com/99.png", "file_size": 9, "status": "active",
			})
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt-1", UserID: 7})
	data, ct, fname, err := b.DownloadSourceAsset(context.Background(), srv.URL+"/files/sample.png", "")
	if err != nil || string(data) != "png-bytes" || ct != "image/png" || fname != "sample.png" {
		t.Fatalf("DownloadSourceAsset = (%q, %q, %q, %v)", string(data), ct, fname, err)
	}
	if _, _, _, err := b.DownloadSourceAsset(context.Background(), "ftp://bad", ""); err == nil {
		t.Fatal("expected error for invalid scheme")
	}

	uploaded, err := b.UploadSourceAsset(context.Background(), "sample.png", "image", "uploaded.png", data)
	if err != nil || uploaded.ID != "99" || uploaded.MediaType != "image" {
		t.Fatalf("UploadSourceAsset = (%+v, %v)", uploaded, err)
	}
}
