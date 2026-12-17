package yundashi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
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

func TestImportLocalImageToCloudRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/resources/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case r.Method == http.MethodGet && r.URL.Path == "/api/resources/not-image.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello plain text"))
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/pg/source-assets/upload":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":321,"name":"ok.png","asset_type":"Image","source_url":"https://cdn.example.com/321.png","status":"active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Unauthenticated -> 401 with Chinese message
	unauthBridge := newTestBridge(t, srv.URL, nil)
	rUnauth := gin.New()
	RegisterSourceAssetRoutes(rUnauth.Group("/api"), unauthBridge)
	req1 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"`+srv.URL+`/img/ok.png"}`))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	rUnauth.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized || !strings.Contains(rec1.Body.String(), "请先登录账号后再存入云端素材库") {
		t.Fatalf("unauthenticated = (%d, %s)", rec1.Code, rec1.Body.String())
	}

	// 2. Authenticated
	authBridge := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt", UserID: 7, Username: "u7"})
	rAuth := gin.New()
	RegisterSourceAssetRoutes(rAuth.Group("/api"), authBridge)

	// 2a. Non-image -> 400 with Chinese message
	srvHost := strings.TrimPrefix(srv.URL, "http://")
	req2 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"`+srv.URL+`/api/resources/not-image.txt","name":"bad.txt"}`))
	req2.Host = srvHost
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	rAuth.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest || !strings.Contains(rec2.Body.String(), "仅支持 PNG、JPEG、WebP、GIF 格式图片存入云端素材库") {
		t.Fatalf("non-image = (%d, %s)", rec2.Code, rec2.Body.String())
	}

	// 2b. Valid image -> 200 with sourceAssetId & url
	req3 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"`+srv.URL+`/api/resources/ok.png","name":"ok.png"}`))
	req3.Host = srvHost
	req3.Header.Set("Content-Type", "application/json")
	rec3 := httptest.NewRecorder()
	rAuth.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK || !strings.Contains(rec3.Body.String(), `"sourceAssetId":"321"`) || !strings.Contains(rec3.Body.String(), `"url":"https://cdn.example.com/321.png"`) {
		t.Fatalf("valid image = (%d, %s)", rec3.Code, rec3.Body.String())
	}

	// 2c. data:image/png;base64,... -> 200
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	req4 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"`+dataURL+`","name":"inline.png"}`))
	req4.Header.Set("Content-Type", "application/json")
	rec4 := httptest.NewRecorder()
	rAuth.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK || !strings.Contains(rec4.Body.String(), `"sourceAssetId":"321"`) {
		t.Fatalf("data url = (%d, %s)", rec4.Code, rec4.Body.String())
	}

	// 2d. storageKey: "resource:abc" and /beeftv/app/api/resources/abc/file with loopback server -> 200 and forwards X-Desktop-Token
	var gotDesktopToken string
	localResSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/resources/abc/file" {
			gotDesktopToken = r.Header.Get("X-Desktop-Token")
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
			return
		}
		http.NotFound(w, r)
	}))
	defer localResSrv.Close()
	localHost := strings.TrimPrefix(localResSrv.URL, "http://")
	req5 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"storageKey":"resource:abc","name":"local.png"}`))
	req5.Host = localHost
	req5.Header.Set("Content-Type", "application/json")
	req5.Header.Set("X-Desktop-Token", "dt-loopback-1")
	rec5 := httptest.NewRecorder()
	rAuth.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK || !strings.Contains(rec5.Body.String(), `"sourceAssetId":"321"`) || gotDesktopToken != "dt-loopback-1" {
		t.Fatalf("storageKey = (%d, %s), token=%q", rec5.Code, rec5.Body.String(), gotDesktopToken)
	}

	gotDesktopToken = ""
	req5b := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"/beeftv/app/api/resources/abc/file","name":"desktop.png"}`))
	req5b.Host = localHost
	req5b.Header.Set("Content-Type", "application/json")
	req5b.Header.Set("X-Desktop-Token", "dt-loopback-2")
	rec5b := httptest.NewRecorder()
	rAuth.ServeHTTP(rec5b, req5b)
	if rec5b.Code != http.StatusOK || gotDesktopToken != "dt-loopback-2" {
		t.Fatalf("/beeftv/app/api/resources = (%d, %s), token=%q", rec5b.Code, rec5b.Body.String(), gotDesktopToken)
	}

	// 2e. Illegal local path -> 400
	req6 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"/api/settings"}`))
	req6.Host = localHost
	req6.Header.Set("Content-Type", "application/json")
	rec6 := httptest.NewRecorder()
	rAuth.ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusBadRequest {
		t.Fatalf("illegal local path = (%d, %s)", rec6.Code, rec6.Body.String())
	}

	// 2f. Non-loopback host -> 400
	req7 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"/api/resources/abc/file"}`))
	req7.Host = "evil.example.com"
	req7.Header.Set("Content-Type", "application/json")
	rec7 := httptest.NewRecorder()
	rAuth.ServeHTTP(rec7, req7)
	if rec7.Code != http.StatusBadRequest {
		t.Fatalf("non-loopback host = (%d, %s)", rec7.Code, rec7.Body.String())
	}

	// 2g. Cross-port / non-resource loopback URL -> 400 without forwarding X-Desktop-Token
	var secretHit atomic.Int32
	secretSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secretHit.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer secretSrv.Close()
	req8 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"`+secretSrv.URL+`/secret"}`))
	req8.Host = localHost
	req8.Header.Set("Content-Type", "application/json")
	req8.Header.Set("X-Desktop-Token", "dt-secret")
	rec8 := httptest.NewRecorder()
	rAuth.ServeHTTP(rec8, req8)
	if rec8.Code != http.StatusBadRequest || secretHit.Load() != 0 {
		t.Fatalf("cross-port loopback = (%d, %s), secretHit=%d", rec8.Code, rec8.Body.String(), secretHit.Load())
	}

	// 2h. Old-port loopback resource URL -> rewritten to current req.Host and succeeds without hitting old port
	gotDesktopToken = ""
	req9 := httptest.NewRequest(http.MethodPost, "/api/yundashi/source-assets/import-local", strings.NewReader(`{"url":"http://127.0.0.1:59999/api/resources/abc/file","name":"oldport.png"}`))
	req9.Host = localHost
	req9.Header.Set("Content-Type", "application/json")
	req9.Header.Set("X-Desktop-Token", "dt-oldport")
	rec9 := httptest.NewRecorder()
	rAuth.ServeHTTP(rec9, req9)
	if rec9.Code != http.StatusOK || gotDesktopToken != "dt-oldport" {
		t.Fatalf("old-port loopback resource = (%d, %s), token=%q", rec9.Code, rec9.Body.String(), gotDesktopToken)
	}
}

func TestListSourceAssetsReconcilesArkChannels(t *testing.T) {
	var channelsJSON atomic.Value
	channelsJSON.Store(`[{"channel_id":1,"asset_id":"asset-server-1","status":"active"}]`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/pg/source-assets":
			w.Header().Set("Content-Type", "application/json")
			ch, _ := channelsJSON.Load().(string)
			_, _ = w.Write([]byte(`{"assets":[{"id":55,"name":"server.jpg","asset_type":"Image","source_url":"https://tos.example.com/server.jpg","status":"active","channels":` + ch + `}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt", UserID: 224, Username: "u224"})

	// 1. Server returns active ark channel -> ListSourceAssets returns Active and ResolveActiveArkAssetURI hits asset://
	res1, err := b.ListSourceAssets(context.Background(), 0, "", "")
	if err != nil || len(res1.Items) != 1 || res1.Items[0].ArkStatus != "Active" || res1.Items[0].ArkAssetID != "asset-server-1" {
		t.Fatalf("ListSourceAssets(active) = (%+v, err=%v)", res1, err)
	}
	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.0", "https://tos.example.com/server.jpg"); got != "asset://asset-server-1" {
		t.Fatalf("ResolveActiveArkAssetURI = %q, want asset://asset-server-1", got)
	}

	// 2. Server clears channels -> ListSourceAssets clears stale local Active record
	channelsJSON.Store(`[]`)
	res2, err := b.ListSourceAssets(context.Background(), 0, "", "")
	if err != nil || len(res2.Items) != 1 || res2.Items[0].ArkStatus != "" {
		t.Fatalf("ListSourceAssets(cleared) = (%+v, err=%v)", res2, err)
	}
	if got := b.ResolveActiveArkAssetURI("doubao-seedance-2.0", "https://tos.example.com/server.jpg"); got != "" {
		t.Fatalf("ResolveActiveArkAssetURI after clear = %q, want empty", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestUploadSourceAssetUsesLongTimeoutClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/session":
			w.Header().Set("Set-Cookie", "session=s1; Path=/")
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/pg/source-assets/upload":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":1,"name":"a.png","asset_type":"image","source_url":"https://tos.example.com/1.png","status":"active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt", UserID: 224, Username: "u224"})
	if b.uploadHTTPClient().Timeout < 120*time.Second {
		t.Fatalf("expected uploadHTTPClient timeout >= 120s, got %v", b.uploadHTTPClient().Timeout)
	}

	var uploadClientHits int
	b.uploadClient = &http.Client{
		Timeout: 180 * time.Second,
		Jar:     b.jar,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/pg/source-assets/upload" {
				uploadClientHits++
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	}

	if _, err := b.UploadSourceAsset(context.Background(), "a.png", "image", "a.png", []byte("png-data")); err != nil {
		t.Fatalf("UploadSourceAsset failed: %v", err)
	}
	if uploadClientHits != 1 {
		t.Fatalf("expected UploadSourceAsset to use uploadHTTPClient (hits=1), got %d", uploadClientHits)
	}
}
