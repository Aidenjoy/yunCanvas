package yundashi

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildFakePEInstaller() []byte {
	buf := make([]byte, 256)
	buf[0] = 0x4d // M
	buf[1] = 0x5a // Z
	binary.LittleEndian.PutUint32(buf[0x3c:0x40], 0x80)
	copy(buf[0x80:0x84], []byte{0x50, 0x45, 0x00, 0x00}) // PE\0\0
	return buf
}

func buildFakeDMG() []byte {
	buf := make([]byte, 1024)
	copy(buf[512:516], []byte("koly"))
	return buf
}

func TestCompareSemVer(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v2.6.3", "2.6.2", 1},
		{"2.6.2.1", "2.6.2", 0},
		{"2.6.2", "2.6.2-beta.1", 1},
		{"2.6.2-beta.1", "2.6.2", -1},
		{"2.6.1", "2.6.2", -1},
	}
	for _, tc := range cases {
		got, err := CompareSemVer(tc.a, tc.b)
		if err != nil {
			t.Fatalf("CompareSemVer(%q, %q) err=%v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Fatalf("CompareSemVer(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckUpdateRejectsHTTPDownloadFromHTTPSFeed(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{
					"type":        "yuncanvas-windows",
					"version":     "2.7.0",
					"downloadUrl": "http://insecure.example.com/setup.exe",
				},
			},
		})
	}))
	defer srv.Close()

	_, err := CheckUpdate(context.Background(), srv.Client(), srv.URL+"/api/v2/releases/latest", "yuncanvas-windows", "2.6.2")
	if err == nil || !strings.Contains(err.Error(), "disallowed downloadUrl") {
		t.Fatalf("expected disallowed downloadUrl error, got: %v", err)
	}
}

func TestAssertBinaryMagic(t *testing.T) {
	dir := t.TempDir()

	pePath := filepath.Join(dir, "valid.exe")
	if err := os.WriteFile(pePath, buildFakePEInstaller(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AssertBinaryMagic(pePath, "windows"); err != nil {
		t.Fatalf("expected valid PE, got %v", err)
	}

	badPE := filepath.Join(dir, "bad.exe")
	if err := os.WriteFile(badPE, []byte("not-an-exe-at-all-not-an-exe-at-all-not-an-exe-at-all-not-an-exe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AssertBinaryMagic(badPE, "windows"); err == nil {
		t.Fatal("expected PE magic error")
	}

	dmgPath := filepath.Join(dir, "valid.dmg")
	if err := os.WriteFile(dmgPath, buildFakeDMG(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AssertBinaryMagic(dmgPath, "darwin"); err != nil {
		t.Fatalf("expected valid DMG, got %v", err)
	}
}

func TestDownloadUpdateSHA256Mismatch(t *testing.T) {
	payload := buildFakePEInstaller()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "setup.exe")
	_, err := DownloadUpdate(
		context.Background(),
		srv.Client(),
		srv.URL+"/setup.exe",
		true,
		dest,
		strings.Repeat("0", 64),
		"windows",
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got: %v", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("expected dest file not to exist on hash failure")
	}
}

func TestUpdateEndToEndMockFeed(t *testing.T) {
	RegisterDesktopQuitHook(nil)
	defer RegisterDesktopQuitHook(nil)

	payload := buildFakePEInstaller()
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/releases/latest":
			if got := r.URL.Query().Get("type"); got != "yuncanvas-windows" {
				t.Fatalf("unexpected type query: %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"type":        "yuncanvas-windows",
						"version":     "v2.7.0",
						"downloadUrl": srv.URL + "/downloads/YundashiCanvas-2.7.0.exe",
						"fileName":    "YundashiCanvas-2.7.0.exe",
						"notes":       "1. 新增版本更新",
						"sha256":      sumHex,
					},
				},
			})
		case "/downloads/YundashiCanvas-2.7.0.exe":
			w.Header().Set("Content-Length", "256")
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewUpdateManager(RuntimeContract{
		Env:        "dev",
		AppVersion: "1.0.0",
		Update: &UpdateContract{
			FeedURL:     srv.URL + "/api/v2/releases/latest",
			ReleaseType: "yuncanvas-windows",
		},
	}, srv.Client())
	mgr.goos = "windows"
	mgr.downloadDir = t.TempDir()

	initSnap := mgr.Snapshot()
	if initSnap.CurrentVersion != "1.0.0" || initSnap.ReleaseType != "yuncanvas-windows" || initSnap.FeedURL == "" {
		t.Fatalf("unexpected initial snapshot: %+v", initSnap)
	}

	snap, err := mgr.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if snap.Phase != UpdatePhaseAvailable || snap.LatestVersion != "v2.7.0" {
		t.Fatalf("unexpected check snapshot: %+v", snap)
	}

	snap, err = mgr.Download(context.Background())
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if snap.Phase != UpdatePhaseReady || snap.DownloadedPath == "" {
		t.Fatalf("unexpected download snapshot: %+v", snap)
	}
	if _, err := os.Stat(snap.DownloadedPath); err != nil {
		t.Fatalf("downloaded file missing: %v", err)
	}

	// Without desktop quit hook, Install reports installSupported=false and local path.
	instSnap, msg, err := mgr.Install(context.Background())
	if err != nil {
		t.Fatalf("Install without hook failed: %v", err)
	}
	if instSnap.InstallSupported || !strings.Contains(msg, snap.DownloadedPath) {
		t.Fatalf("unexpected web install result: snap=%+v msg=%q", instSnap, msg)
	}
}

func TestResolveReleaseTypeCrossPlatform(t *testing.T) {
	contract := RuntimeContract{
		Update: &UpdateContract{
			FeedURL: "https://agent.yundashi.com/api/v2/releases/latest",
			ReleaseTypes: map[string]string{
				"windows":      "yuncanvas-windows",
				"darwin-arm64": "yuncanvas-macos-arm64",
				"darwin-amd64": "yuncanvas-macos-x64",
			},
		},
	}
	if got := resolveReleaseType(contract, "windows", "amd64"); got != "yuncanvas-windows" {
		t.Fatalf("windows/amd64 = %q", got)
	}
	if got := resolveReleaseType(contract, "darwin", "arm64"); got != "yuncanvas-macos-arm64" {
		t.Fatalf("darwin/arm64 = %q", got)
	}
	if got := resolveReleaseType(contract, "darwin", "amd64"); got != "yuncanvas-macos-x64" {
		t.Fatalf("darwin/amd64 = %q", got)
	}
	t.Setenv("YUNCANVAS_UPDATE_RELEASE_TYPE", "custom-override")
	if got := resolveReleaseType(contract, "darwin", "arm64"); got != "custom-override" {
		t.Fatalf("env override = %q", got)
	}
}

func TestUpdateBeginDownloadAsyncReachesReadyWithin3s(t *testing.T) {
	RegisterDesktopQuitHook(nil)
	defer RegisterDesktopQuitHook(nil)

	payload := buildFakePEInstaller()
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"type":        "yuncanvas-windows",
						"version":     "1.1.0",
						"downloadUrl": srv.URL + "/downloads/YundashiCanvas-1.1.0.exe",
						"fileName":    "YundashiCanvas-1.1.0.exe",
						"sha256":      sumHex,
					},
				},
			})
		case "/downloads/YundashiCanvas-1.1.0.exe":
			w.Header().Set("Content-Length", "256")
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewUpdateManager(RuntimeContract{
		Env:        "dev",
		AppVersion: "1.0.0",
		Update: &UpdateContract{
			FeedURL:     srv.URL + "/api/v2/releases/latest",
			ReleaseType: "yuncanvas-windows",
		},
	}, srv.Client())
	mgr.goos = "windows"
	mgr.downloadDir = t.TempDir()

	if snap, err := mgr.Check(context.Background()); err != nil || snap.Phase != UpdatePhaseAvailable {
		t.Fatalf("Check failed: snap=%+v err=%v", snap, err)
	}

	asyncSnap := mgr.BeginDownloadAsync()
	if asyncSnap.Phase != UpdatePhaseDownloading {
		t.Fatalf("expected downloading immediately, got %+v", asyncSnap)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s := mgr.Snapshot()
		if s.Phase == UpdatePhaseReady {
			if _, err := os.Stat(s.DownloadedPath); err != nil {
				t.Fatalf("downloaded file missing: %v", err)
			}
			return
		}
		if s.Phase == UpdatePhaseError {
			t.Fatalf("async download entered error: %s", s.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("async download timed out in phase %s", mgr.Snapshot().Phase)
}

func TestProdProfileUpdateFeedURLPointsToTokenDomain(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "yuncanvas-shell", "profiles", "prod.json"))
	if err != nil {
		t.Fatalf("read prod.json: %v", err)
	}
	var profile struct {
		UpdateFeedURL string `json:"updateFeedUrl"`
		Update        struct {
			FeedURL string `json:"feedUrl"`
		} `json:"update"`
	}
	if err := json.Unmarshal(raw, &profile); err != nil {
		t.Fatalf("unmarshal prod.json: %v", err)
	}
	const want = "https://token.yundashi.com/api/v2/releases/latest"
	if profile.UpdateFeedURL != want {
		t.Fatalf("prod.json updateFeedUrl = %q, want %q", profile.UpdateFeedURL, want)
	}
	if profile.Update.FeedURL != want {
		t.Fatalf("prod.json update.feedUrl = %q, want %q", profile.Update.FeedURL, want)
	}
}
