package yundashi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeUpdateFileNameAcrossPlatforms(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		goos string
		want string
	}{
		{"darwin 缺后缀", "yundashi-canvas-1.0.3-arm64", "darwin", "yundashi-canvas-1.0.3-arm64.dmg"},
		{"darwin 其它平台后缀", "setup.exe", "darwin", "setup.dmg"},
		{"darwin 压缩包后缀", "update.zip", "darwin", "update.dmg"},
		{"darwin 正确后缀保持原样", "YundashiCanvas-1.0.3-arm64.DMG", "darwin", "YundashiCanvas-1.0.3-arm64.DMG"},
		{"windows 缺后缀", "YundashiCanvas-1.0.3-x64", "windows", "YundashiCanvas-1.0.3-x64.exe"},
		{"windows 错误后缀", "YundashiCanvas-1.0.3.dmg", "windows", "YundashiCanvas-1.0.3.exe"},
		{"去掉目录", "../../etc/setup", "windows", "setup.exe"},
		{"空名", "   ", "darwin", ""},
		{"点目录", "..", "darwin", ""},
		{"其它平台不补后缀", "installer", "linux", "installer"},
	}
	for _, tc := range cases {
		if got := NormalizeUpdateFileName(tc.raw, tc.goos); got != tc.want {
			t.Fatalf("%s: NormalizeUpdateFileName(%q, %q) = %q, want %q", tc.name, tc.raw, tc.goos, got, tc.want)
		}
	}
}

func TestDownloadUpdateAppendsDarwinSuffixFromURL(t *testing.T) {
	payload := buildFakeDMG()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "yundashi-canvas-1.0.3-arm64")
	got, err := DownloadUpdate(context.Background(), srv.Client(), srv.URL+"/downloads/yundashi-canvas-1.0.3-arm64", true, dest, "", "darwin", nil)
	if err != nil {
		t.Fatalf("DownloadUpdate failed: %v", err)
	}
	if filepath.Base(got) != "yundashi-canvas-1.0.3-arm64.dmg" {
		t.Fatalf("落盘文件名 = %q, want yundashi-canvas-1.0.3-arm64.dmg", filepath.Base(got))
	}
	if _, err := ValidateDarwinDmgPath(got); err != nil {
		t.Fatalf("补后缀后的路径应能通过 macOS 打开校验: %v", err)
	}
	if _, err := os.Stat(got); err != nil {
		t.Fatalf("下载产物缺失: %v", err)
	}
}

func TestDownloadUpdatePrefersContentDispositionName(t *testing.T) {
	payload := buildFakeDMG()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="YundashiCanvas-1.0.3-arm64.dmg"`)
		w.Header().Set("Content-Length", "1024")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "yundashi-canvas-1.0.3-arm64")
	got, err := DownloadUpdate(context.Background(), srv.Client(), srv.URL+"/downloads/opaque-id", true, dest, "", "darwin", nil)
	if err != nil {
		t.Fatalf("DownloadUpdate failed: %v", err)
	}
	if filepath.Base(got) != "YundashiCanvas-1.0.3-arm64.dmg" {
		t.Fatalf("应优先使用 Content-Disposition 文件名，got %q", filepath.Base(got))
	}
}

func TestDownloadUpdateRemovesLegacySuffixlessCache(t *testing.T) {
	payload := buildFakeDMG()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	legacy := filepath.Join(dir, "yundashi-canvas-1.0.3-arm64")
	if err := os.WriteFile(legacy, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "yundashi-canvas-1.0.3-arm64")
	got, err := DownloadUpdate(context.Background(), srv.Client(), srv.URL+"/downloads/yundashi-canvas-1.0.3-arm64", true, dest, "", "darwin", nil)
	if err != nil {
		t.Fatalf("DownloadUpdate failed: %v", err)
	}
	if strings.HasSuffix(got, "yundashi-canvas-1.0.3-arm64") {
		t.Fatalf("落盘路径仍缺 .dmg: %s", got)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("旧的无后缀缓存应被清理，stat err=%v", err)
	}
}

func TestDownloadUpdateRejectsHTMLErrorPage(t *testing.T) {
	// 真实登录页远大于 512 字节，会走到 DMG 尾标（koly）校验而不是「文件太小」分支。
	page := strings.Repeat("<html><body>login required</body></html>\n", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "yundashi-canvas-1.0.3-arm64.dmg")
	_, err := DownloadUpdate(context.Background(), srv.Client(), srv.URL+"/downloads/dmg", true, dest, "", "darwin", nil)
	if err == nil || !strings.Contains(err.Error(), "koly") {
		t.Fatalf("HTML 错误页应被 DMG 校验拦下，got err=%v", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("校验失败不应留下安装包")
	}
}

func newRepairTestManager(t *testing.T, goos string) *UpdateManager {
	t.Helper()
	RegisterDesktopQuitHook(nil)
	t.Cleanup(func() { RegisterDesktopQuitHook(nil) })
	mgr := NewUpdateManager(RuntimeContract{
		Env:        "dev",
		AppVersion: "1.0.2",
		Update:     &UpdateContract{FeedURL: "http://127.0.0.1:1/api/v2/releases/latest"},
	}, nil)
	mgr.goos = goos
	mgr.downloadDir = t.TempDir()
	mgr.state.LatestVersion = "1.0.3"
	mgr.state.DownloadURL = "https://example.com/yundashi-canvas-1.0.3-arm64"
	mgr.state.Phase = UpdatePhaseReady
	return mgr
}

func TestUpdateInstallResetsToAvailableWhenPackageMissing(t *testing.T) {
	mgr := newRepairTestManager(t, "darwin")
	mgr.state.DownloadedPath = filepath.Join(mgr.downloadDir, "yundashi-canvas-1.0.3-arm64.dmg")

	snap, _, err := mgr.Install(context.Background())
	if err == nil {
		t.Fatal("安装包缺失时应返回错误")
	}
	if snap.Phase != UpdatePhaseAvailable {
		t.Fatalf("phase = %s, want available", snap.Phase)
	}
	if snap.DownloadedPath != "" {
		t.Fatalf("无效的 downloadedPath 应被清空，got %q", snap.DownloadedPath)
	}
	if !strings.Contains(snap.Error, "不存在") {
		t.Fatalf("error = %q, 应说明安装包不存在", snap.Error)
	}
}

func TestUpdateInstallResetsToAvailableForInvalidSuffix(t *testing.T) {
	mgr := newRepairTestManager(t, "darwin")
	// 复刻线上缓存：文件名缺 .dmg，内容是完好的 DMG。
	bad := filepath.Join(mgr.downloadDir, "yundashi-canvas-1.0.3-arm64")
	if err := os.WriteFile(bad, buildFakeDMG(), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr.state.DownloadedPath = bad

	snap, _, err := mgr.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), ".dmg") {
		t.Fatalf("应因缺少 .dmg 后缀拒绝，got err=%v", err)
	}
	if snap.Phase != UpdatePhaseAvailable || snap.DownloadedPath != "" {
		t.Fatalf("应回退到可下载态并清空路径，got phase=%s path=%q", snap.Phase, snap.DownloadedPath)
	}
}

func TestUpdateInstallWithoutReadyStateResetsToAvailable(t *testing.T) {
	mgr := newRepairTestManager(t, "darwin")
	mgr.state.Phase = UpdatePhaseError
	mgr.state.DownloadedPath = ""

	snap, _, err := mgr.Install(context.Background())
	if err == nil {
		t.Fatal("未就绪时安装应返回错误")
	}
	if snap.Phase != UpdatePhaseAvailable {
		t.Fatalf("应有可下载地址时回退到 available，got %s", snap.Phase)
	}
}

func TestUpdateDownloadReplacesLegacySuffixlessCache(t *testing.T) {
	payload := buildFakeDMG()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	mgr := newRepairTestManager(t, "darwin")
	mgr.state.DownloadURL = srv.URL + "/downloads/yundashi-canvas-1.0.3-arm64"
	mgr.state.FileName = "yundashi-canvas-1.0.3-arm64"
	legacy := filepath.Join(mgr.downloadDir, "yundashi-canvas-1.0.3-arm64")
	if err := os.WriteFile(legacy, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	mgr.state.DownloadedPath = legacy

	snap, err := mgr.Download(context.Background())
	if err != nil {
		t.Fatalf("Download 应重下而不是复用缺后缀的旧缓存: %v", err)
	}
	if snap.Phase != UpdatePhaseReady {
		t.Fatalf("phase = %s, want ready", snap.Phase)
	}
	if !strings.HasSuffix(snap.DownloadedPath, ".dmg") {
		t.Fatalf("重下后的路径应带 .dmg，got %q", snap.DownloadedPath)
	}
	if _, statErr := os.Stat(legacy); !os.IsNotExist(statErr) {
		t.Fatalf("旧的无后缀缓存应被清理，stat err=%v", statErr)
	}
	if _, err := ValidateDarwinDmgPath(snap.DownloadedPath); err != nil {
		t.Fatalf("打开校验应通过: %v", err)
	}
}

func TestUpdateCheckRevalidatesStaleReadyPackage(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{
					"type":        "yuncanvas-macos-arm64",
					"version":     "1.0.3",
					"downloadUrl": srv.URL + "/downloads/yundashi-canvas-1.0.3-arm64",
					"fileName":    "yundashi-canvas-1.0.3-arm64",
				},
			},
		})
	}))
	defer srv.Close()

	mgr := newRepairTestManager(t, "darwin")
	mgr.feedURL = srv.URL + "/api/v2/releases/latest"
	mgr.releaseType = "yuncanvas-macos-arm64"
	mgr.state.DownloadedPath = filepath.Join(mgr.downloadDir, "yundashi-canvas-1.0.3-arm64.dmg")

	snap, err := mgr.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if snap.Phase != UpdatePhaseAvailable {
		t.Fatalf("phase = %s, want available（脏缓存应回退）", snap.Phase)
	}
	if snap.FileName != "yundashi-canvas-1.0.3-arm64.dmg" {
		t.Fatalf("feed fileName 应补上 .dmg，got %q", snap.FileName)
	}
}
