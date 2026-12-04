package yundashi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"infinite-canvas/backend/internal/buildinfo"
)

type UpdatePhase string

const (
	UpdatePhaseIdle        UpdatePhase = "idle"
	UpdatePhaseChecking    UpdatePhase = "checking"
	UpdatePhaseCurrent     UpdatePhase = "current"
	UpdatePhaseAvailable   UpdatePhase = "available"
	UpdatePhaseDownloading UpdatePhase = "downloading"
	UpdatePhaseReady       UpdatePhase = "ready"
	UpdatePhaseInstalling  UpdatePhase = "installing"
	UpdatePhaseError       UpdatePhase = "error"
)

const (
	autoCheckInitialDelay = 8 * time.Second
	autoCheckInterval     = 6 * time.Hour
)

type UpdateSnapshot struct {
	Phase            UpdatePhase `json:"phase"`
	Platform         string      `json:"platform,omitempty"`
	CurrentVersion   string      `json:"currentVersion"`
	LatestVersion    string      `json:"latestVersion,omitempty"`
	FeedURL          string      `json:"feedUrl,omitempty"`
	ReleaseType      string      `json:"releaseType,omitempty"`
	Notes            string      `json:"notes,omitempty"`
	PublishedAt      string      `json:"publishedAt,omitempty"`
	DownloadURL      string      `json:"downloadUrl,omitempty"`
	FileName         string      `json:"fileName,omitempty"`
	DownloadedPath   string      `json:"downloadedPath,omitempty"`
	ReceivedBytes    int64       `json:"receivedBytes"`
	TotalBytes       int64       `json:"totalBytes"`
	InstallSupported bool        `json:"installSupported"`
	Error            string      `json:"error,omitempty"`
	CheckedAt        string      `json:"checkedAt,omitempty"`
}

type UpdateManager struct {
	mu          sync.RWMutex
	opMu        sync.Mutex
	httpClient  *http.Client
	feedURL     string
	releaseType string
	goos        string
	downloadDir string
	env         string
	expectedSHA string
	state       UpdateSnapshot
	autoOnce    sync.Once
}

func resolveReleaseType(contract RuntimeContract, goos, goarch string) string {
	if env := strings.TrimSpace(os.Getenv("YUNCANVAS_UPDATE_RELEASE_TYPE")); env != "" {
		return env
	}
	if contract.Update != nil && len(contract.Update.ReleaseTypes) > 0 {
		if v := strings.TrimSpace(contract.Update.ReleaseTypes[goos+"-"+goarch]); v != "" {
			return v
		}
		if v := strings.TrimSpace(contract.Update.ReleaseTypes[goos]); v != "" {
			return v
		}
	}
	if contract.Update != nil {
		if v := strings.TrimSpace(contract.Update.ReleaseType); v != "" {
			return v
		}
	}
	return DefaultReleaseType(goos, goarch)
}

func resolveUpdateDownloadDir(goos string) string {
	if goos == "windows" {
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			return filepath.Join(localAppData, "Temp", "yuncanvas-updates")
		}
	}
	return filepath.Join(os.TempDir(), "yuncanvas-updates")
}

func NewUpdateManager(contract RuntimeContract, httpClient *http.Client) *UpdateManager {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	feedURL := strings.TrimSpace(os.Getenv("YUNCANVAS_UPDATE_FEED_URL"))
	if feedURL == "" && contract.Update != nil {
		feedURL = strings.TrimSpace(contract.Update.FeedURL)
	}
	if feedURL == "" && contract.UpdateFeedURL != nil {
		feedURL = strings.TrimSpace(*contract.UpdateFeedURL)
	}

	releaseType := resolveReleaseType(contract, runtime.GOOS, runtime.GOARCH)

	currentVersion := strings.TrimSpace(os.Getenv("YUNCANVAS_APP_VERSION"))
	if currentVersion == "" {
		currentVersion = strings.TrimSpace(contract.AppVersion)
	}
	if currentVersion == "" {
		bi := strings.TrimSpace(buildinfo.Current().Version)
		if bi != "" && bi != "dev" {
			currentVersion = bi
		}
	}
	if currentVersion == "" {
		currentVersion = "1.0.0"
	}

	return &UpdateManager{
		httpClient:  httpClient,
		feedURL:     feedURL,
		releaseType: releaseType,
		goos:        runtime.GOOS,
		downloadDir: resolveUpdateDownloadDir(runtime.GOOS),
		env:         strings.TrimSpace(contract.Env),
		state: UpdateSnapshot{
			Phase:            UpdatePhaseIdle,
			Platform:         runtime.GOOS,
			CurrentVersion:   currentVersion,
			FeedURL:          feedURL,
			ReleaseType:      releaseType,
			InstallSupported: HasDesktopQuitHook(),
		},
	}
}

func (m *UpdateManager) Snapshot() UpdateSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	snap := m.state
	snap.InstallSupported = HasDesktopQuitHook()
	return snap
}

func (m *UpdateManager) StartAutoCheck() {
	m.autoOnce.Do(func() {
		if !HasDesktopQuitHook() || m.env == "dev" || m.feedURL == "" {
			return
		}
		go func() {
			timer := time.NewTimer(autoCheckInitialDelay)
			defer timer.Stop()
			<-timer.C
			_, _ = m.Check(context.Background())

			ticker := time.NewTicker(autoCheckInterval)
			defer ticker.Stop()
			for range ticker.C {
				snap := m.Snapshot()
				if snap.Phase == UpdatePhaseIdle || snap.Phase == UpdatePhaseCurrent || snap.Phase == UpdatePhaseError {
					_, _ = m.Check(context.Background())
				}
			}
		}()
	})
}

func (m *UpdateManager) Check(ctx context.Context) (UpdateSnapshot, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	if m.state.Phase == UpdatePhaseReady || m.state.Phase == UpdatePhaseInstalling {
		snap := m.state
		snap.InstallSupported = HasDesktopQuitHook()
		m.mu.Unlock()
		return snap, nil
	}
	currentVer := m.state.CurrentVersion
	m.state.Phase = UpdatePhaseChecking
	m.state.Error = ""
	m.mu.Unlock()

	if m.feedURL == "" {
		m.mu.Lock()
		m.state.Phase = UpdatePhaseError
		m.state.Error = "未配置更新源地址"
		snap := m.state
		snap.InstallSupported = HasDesktopQuitHook()
		m.mu.Unlock()
		return snap, errors.New("update feedUrl is empty")
	}

	res, err := CheckUpdate(ctx, m.httpClient, m.feedURL, m.releaseType, currentVer)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.CheckedAt = time.Now().Format(time.RFC3339)
	if err != nil {
		m.state.Phase = UpdatePhaseError
		m.state.Error = err.Error()
		snap := m.state
		snap.InstallSupported = HasDesktopQuitHook()
		return snap, err
	}

	m.state.LatestVersion = res.LatestVersion
	m.state.Notes = res.Notes
	m.state.PublishedAt = res.PublishedAt
	m.state.DownloadURL = res.DownloadURL
	m.state.FileName = res.FileName
	m.expectedSHA = res.SHA256
	if res.Status == "update-available" {
		m.state.Phase = UpdatePhaseAvailable
	} else {
		m.state.Phase = UpdatePhaseCurrent
	}
	snap := m.state
	snap.InstallSupported = HasDesktopQuitHook()
	return snap, nil
}

func (m *UpdateManager) BeginDownloadAsync() UpdateSnapshot {
	m.mu.Lock()
	if m.state.Phase == UpdatePhaseAvailable || m.state.Phase == UpdatePhaseError {
		m.state.Phase = UpdatePhaseDownloading
		m.state.ReceivedBytes = 0
		m.state.TotalBytes = 0
		m.state.Error = ""
		go func() {
			_, _ = m.Download(context.Background())
		}()
	}
	snap := m.state
	snap.InstallSupported = HasDesktopQuitHook()
	m.mu.Unlock()
	return snap
}

func (m *UpdateManager) Download(ctx context.Context) (UpdateSnapshot, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.RLock()
	snap := m.state
	expectedSHA := m.expectedSHA
	m.mu.RUnlock()

	if snap.Phase == UpdatePhaseReady && snap.DownloadedPath != "" {
		if _, err := os.Stat(snap.DownloadedPath); err == nil {
			snap.InstallSupported = HasDesktopQuitHook()
			return snap, nil
		}
	}
	if snap.DownloadURL == "" {
		if _, err := m.checkLocked(ctx); err != nil {
			return m.Snapshot(), err
		}
		m.mu.RLock()
		snap = m.state
		expectedSHA = m.expectedSHA
		m.mu.RUnlock()
	}
	if (snap.Phase != UpdatePhaseAvailable && snap.Phase != UpdatePhaseDownloading) || snap.DownloadURL == "" {
		m.mu.Lock()
		if m.state.Phase == UpdatePhaseDownloading {
			m.state.Phase = UpdatePhaseError
			m.state.Error = "当前没有可下载的新版本"
		}
		m.mu.Unlock()
		return m.Snapshot(), errors.New("当前没有可下载的新版本")
	}

	fileName := strings.TrimSpace(snap.FileName)
	if fileName == "" {
		ext := ".bin"
		if m.goos == "windows" {
			ext = ".exe"
		} else if m.goos == "darwin" {
			ext = ".dmg"
		}
		fileName = fmt.Sprintf("yuncanvas-%s%s", NormalizeVersion(snap.LatestVersion), ext)
	}
	destPath := filepath.Join(m.downloadDir, fileName)

	m.mu.Lock()
	m.state.Phase = UpdatePhaseDownloading
	m.state.ReceivedBytes = 0
	m.state.TotalBytes = 0
	m.state.Error = ""
	m.mu.Unlock()

	allowHTTP := strings.HasPrefix(strings.ToLower(m.feedURL), "http://")
	path, err := DownloadUpdate(ctx, m.httpClient, snap.DownloadURL, allowHTTP, destPath, expectedSHA, m.goos, func(received, total int64) {
		m.mu.Lock()
		m.state.ReceivedBytes = received
		if total > 0 {
			m.state.TotalBytes = total
		}
		m.mu.Unlock()
	})

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.state.Phase = UpdatePhaseError
		m.state.Error = err.Error()
		out := m.state
		out.InstallSupported = HasDesktopQuitHook()
		return out, err
	}
	m.state.Phase = UpdatePhaseReady
	m.state.DownloadedPath = path
	out := m.state
	out.InstallSupported = HasDesktopQuitHook()
	return out, nil
}

func (m *UpdateManager) checkLocked(ctx context.Context) (UpdateSnapshot, error) {
	m.mu.RLock()
	currentVer := m.state.CurrentVersion
	m.mu.RUnlock()
	res, err := CheckUpdate(ctx, m.httpClient, m.feedURL, m.releaseType, currentVer)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.CheckedAt = time.Now().Format(time.RFC3339)
	if err != nil {
		m.state.Phase = UpdatePhaseError
		m.state.Error = err.Error()
		return m.state, err
	}
	m.state.LatestVersion = res.LatestVersion
	m.state.Notes = res.Notes
	m.state.PublishedAt = res.PublishedAt
	m.state.DownloadURL = res.DownloadURL
	m.state.FileName = res.FileName
	m.expectedSHA = res.SHA256
	if res.Status == "update-available" {
		m.state.Phase = UpdatePhaseAvailable
	} else {
		m.state.Phase = UpdatePhaseCurrent
	}
	return m.state, nil
}

func (m *UpdateManager) Install(_ context.Context) (UpdateSnapshot, string, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.RLock()
	snap := m.state
	m.mu.RUnlock()

	if snap.Phase != UpdatePhaseReady || strings.TrimSpace(snap.DownloadedPath) == "" {
		return m.Snapshot(), "", errors.New("安装包尚未就绪，请先下载")
	}

	if !HasDesktopQuitHook() {
		snap.InstallSupported = false
		return snap, "当前为 Web 开发态，请手动运行本地安装包：" + snap.DownloadedPath, nil
	}

	m.mu.Lock()
	m.state.Phase = UpdatePhaseInstalling
	m.state.Error = ""
	m.mu.Unlock()

	if err := LaunchInstaller(snap.DownloadedPath, m.goos); err != nil {
		m.mu.Lock()
		m.state.Phase = UpdatePhaseError
		m.state.Error = err.Error()
		out := m.state
		out.InstallSupported = true
		m.mu.Unlock()
		return out, "", err
	}

	invokeDesktopQuitHook()
	if m.goos == "darwin" {
		return m.Snapshot(), "已打开安装包，请将应用拖入「应用程序」文件夹完成替换", nil
	}
	return m.Snapshot(), "已启动安装程序，应用即将退出以完成更新", nil
}
