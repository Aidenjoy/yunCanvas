package yundashi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	maxReleaseResponseBytes = 64 * 1024
	maxUpdateDownloadBytes  = 2 << 30 // 2 GiB
	updateCheckTimeout      = 20 * time.Second
	updateDownloadTimeout   = 60 * time.Minute
	progressThrottle        = 250 * time.Millisecond
)

var sha256HexRegex = regexp.MustCompile(`(?i)^[0-9a-f]{64}$`)

type ReleaseItem struct {
	Platform    string `json:"platform,omitempty"`
	Version     string `json:"version"`
	DownloadURL string `json:"downloadUrl"`
	FileName    string `json:"fileName,omitempty"`
	Notes       string `json:"notes,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
	Type        string `json:"type,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
}

type UpdateCheckResult struct {
	Status         string `json:"status"` // "up-to-date" | "update-available"
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	DownloadURL    string `json:"downloadUrl,omitempty"`
	FileName       string `json:"fileName,omitempty"`
	Notes          string `json:"notes,omitempty"`
	PublishedAt    string `json:"publishedAt,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
}

func DefaultReleaseType(goos, goarch string) string {
	switch goos {
	case "windows":
		return "yuncanvas-windows"
	case "darwin":
		if goarch == "arm64" {
			return "yuncanvas-macos-arm64"
		}
		return "yuncanvas-macos-x64"
	default:
		return ""
	}
}

type semVer struct {
	major      int
	minor      int
	patch      int
	prerelease string
}

// NormalizeVersion strips leading "v" and collapses 4-part versions (a.b.c.d -> a.b.c).
func NormalizeVersion(v string) string {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if parts := strings.Split(s, "."); len(parts) == 4 && !strings.Contains(s, "-") {
		allDigits := true
		for _, p := range parts {
			if _, err := strconv.Atoi(p); err != nil {
				allDigits = false
				break
			}
		}
		if allDigits {
			return strings.Join(parts[:3], ".")
		}
	}
	return s
}

func ParseSemVer(v string) (semVer, error) {
	norm := NormalizeVersion(v)
	if norm == "" {
		return semVer{}, errors.New("empty version")
	}
	mainPart := norm
	pre := ""
	if idx := strings.IndexByte(norm, '-'); idx != -1 {
		mainPart = norm[:idx]
		pre = norm[idx+1:]
	}
	if idx := strings.IndexByte(mainPart, '+'); idx != -1 {
		mainPart = mainPart[:idx]
	}
	parts := strings.Split(mainPart, ".")
	if len(parts) != 3 {
		return semVer{}, fmt.Errorf("invalid semver: %q", v)
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || min < 0 || pat < 0 {
		return semVer{}, fmt.Errorf("invalid semver numbers: %q", v)
	}
	return semVer{major: maj, minor: min, patch: pat, prerelease: pre}, nil
}

func CompareSemVer(left, right string) (int, error) {
	a, err := ParseSemVer(left)
	if err != nil {
		return 0, err
	}
	b, err := ParseSemVer(right)
	if err != nil {
		return 0, err
	}
	if a.major != b.major {
		if a.major > b.major {
			return 1, nil
		}
		return -1, nil
	}
	if a.minor != b.minor {
		if a.minor > b.minor {
			return 1, nil
		}
		return -1, nil
	}
	if a.patch != b.patch {
		if a.patch > b.patch {
			return 1, nil
		}
		return -1, nil
	}
	// Release > prerelease
	if a.prerelease == "" && b.prerelease != "" {
		return 1, nil
	}
	if a.prerelease != "" && b.prerelease == "" {
		return -1, nil
	}
	if a.prerelease == b.prerelease {
		return 0, nil
	}
	if a.prerelease > b.prerelease {
		return 1, nil
	}
	return -1, nil
}

func isAllowedUpdateURL(raw string, allowHTTP bool) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return false
	}
	if strings.EqualFold(parsed.Scheme, "https") {
		return true
	}
	return allowHTTP && strings.EqualFold(parsed.Scheme, "http")
}

func newNoRedirectClient(base *http.Client, timeout time.Duration) *http.Client {
	transport := http.DefaultTransport
	if base != nil && base.Transport != nil {
		transport = base.Transport
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func CheckUpdate(ctx context.Context, baseClient *http.Client, feedURL, releaseType, currentVersion string) (UpdateCheckResult, error) {
	if strings.TrimSpace(releaseType) == "" {
		return UpdateCheckResult{
			Status:         "up-to-date",
			CurrentVersion: currentVersion,
			LatestVersion:  currentVersion,
		}, nil
	}
	parsedFeed, err := url.Parse(strings.TrimSpace(feedURL))
	if err != nil || parsedFeed.Host == "" {
		return UpdateCheckResult{}, fmt.Errorf("invalid update feedUrl: %q", feedURL)
	}
	q := parsedFeed.Query()
	q.Set("type", releaseType)
	parsedFeed.RawQuery = q.Encode()
	allowHTTP := strings.EqualFold(parsedFeed.Scheme, "http")

	reqCtx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsedFeed.String(), nil)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	req.Header.Set("Accept", "application/json")

	client := newNoRedirectClient(baseClient, updateCheckTimeout)
	resp, err := client.Do(req)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return UpdateCheckResult{}, fmt.Errorf("update check unexpected redirect HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return UpdateCheckResult{}, fmt.Errorf("update check failed with HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseResponseBytes+1))
	if err != nil {
		return UpdateCheckResult{}, err
	}
	if len(raw) > maxReleaseResponseBytes {
		return UpdateCheckResult{}, errors.New("update release response exceeded 64KB limit")
	}

	var body struct {
		Items []ReleaseItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return UpdateCheckResult{}, fmt.Errorf("invalid update release JSON: %w", err)
	}
	if body.Items == nil {
		return UpdateCheckResult{}, errors.New("update release response missing items array")
	}

	var matched *ReleaseItem
	for i := range body.Items {
		entry := &body.Items[i]
		if entry.Type == releaseType || entry.Platform == releaseType {
			matched = entry
			break
		}
	}
	if matched == nil {
		return UpdateCheckResult{
			Status:         "up-to-date",
			CurrentVersion: currentVersion,
			LatestVersion:  currentVersion,
		}, nil
	}
	if strings.TrimSpace(matched.Version) == "" || strings.TrimSpace(matched.DownloadURL) == "" {
		return UpdateCheckResult{}, errors.New("update release item missing version or downloadUrl")
	}
	if !isAllowedUpdateURL(matched.DownloadURL, allowHTTP) {
		return UpdateCheckResult{}, fmt.Errorf("disallowed downloadUrl protocol: %s", matched.DownloadURL)
	}
	if matched.SHA256 != "" && !sha256HexRegex.MatchString(matched.SHA256) {
		return UpdateCheckResult{}, fmt.Errorf("invalid sha256 digest in release: %s", matched.SHA256)
	}

	cmp, err := CompareSemVer(matched.Version, currentVersion)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	status := "up-to-date"
	if cmp > 0 {
		status = "update-available"
	}
	return UpdateCheckResult{
		Status:         status,
		CurrentVersion: currentVersion,
		LatestVersion:  matched.Version,
		DownloadURL:    matched.DownloadURL,
		FileName:       matched.FileName,
		Notes:          matched.Notes,
		PublishedAt:    matched.PublishedAt,
		SHA256:         strings.ToLower(matched.SHA256),
	}, nil
}

func AssertBinaryMagic(filePath, goos string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	switch goos {
	case "windows":
		if info.Size() < 64 {
			return errors.New("windows installer is too small")
		}
		var dos [64]byte
		if _, err := io.ReadFull(f, dos[:]); err != nil {
			return err
		}
		if dos[0] != 0x4d || dos[1] != 0x5a {
			return errors.New("windows installer missing MZ header")
		}
		peOffset := int64(binary.LittleEndian.Uint32(dos[0x3c:0x40]))
		if peOffset+4 > info.Size() {
			return errors.New("windows installer has invalid PE offset")
		}
		var pe [4]byte
		if _, err := f.ReadAt(pe[:], peOffset); err != nil {
			return err
		}
		if pe != [4]byte{0x50, 0x45, 0x00, 0x00} {
			return errors.New("windows installer missing PE signature")
		}
		return nil
	case "darwin":
		if info.Size() < 512 {
			return errors.New("macOS disk image is too small")
		}
		var trailer [4]byte
		if _, err := f.ReadAt(trailer[:], info.Size()-512); err != nil {
			return err
		}
		if string(trailer[:]) != "koly" {
			return errors.New("macOS disk image missing koly trailer")
		}
		return nil
	default:
		return nil
	}
}

func randomUpdateToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func DownloadUpdate(
	ctx context.Context,
	baseClient *http.Client,
	downloadURL string,
	allowHTTP bool,
	destPath string,
	expectedSHA256 string,
	goos string,
	onProgress func(received, total int64),
) (string, error) {
	if !isAllowedUpdateURL(downloadURL, allowHTTP) {
		return "", fmt.Errorf("disallowed downloadUrl: %s", downloadURL)
	}
	dlCtx, cancel := context.WithTimeout(ctx, updateDownloadTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", err
	}

	transport := http.DefaultTransport
	if baseClient != nil && baseClient.Transport != nil {
		transport = baseClient.Transport
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   updateDownloadTimeout,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return errors.New("too many redirects")
			}
			if !isAllowedUpdateURL(r.URL.String(), allowHTTP) {
				return fmt.Errorf("disallowed redirect target: %s", r.URL.String())
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("update download failed with HTTP %d", resp.StatusCode)
	}
	total := resp.ContentLength
	if total > maxUpdateDownloadBytes {
		return "", errors.New("update installer exceeds maximum size")
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return "", err
	}
	tempPath := filepath.Join(filepath.Dir(destPath), ".tmp-"+randomUpdateToken())
	f, err := os.OpenFile(tempPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}

	cleanup := true
	defer func() {
		_ = f.Close()
		if cleanup {
			_ = os.Remove(tempPath)
		}
	}()

	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	var received int64
	lastEmit := time.Time{}

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			received += int64(n)
			if received > maxUpdateDownloadBytes {
				return "", errors.New("update installer exceeds maximum size")
			}
			if _, err := hasher.Write(buf[:n]); err != nil {
				return "", err
			}
			if _, err := f.Write(buf[:n]); err != nil {
				return "", err
			}
			if onProgress != nil && (lastEmit.IsZero() || time.Since(lastEmit) >= progressThrottle || (total > 0 && received == total)) {
				lastEmit = time.Now()
				onProgress(received, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}

	if received == 0 {
		return "", errors.New("downloaded installer is empty")
	}
	if onProgress != nil {
		onProgress(received, total)
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	if expectedSHA256 != "" {
		expectedBytes, err := hex.DecodeString(strings.TrimSpace(expectedSHA256))
		if err != nil {
			return "", fmt.Errorf("invalid expected sha256: %w", err)
		}
		actualBytes := hasher.Sum(nil)
		if subtle.ConstantTimeCompare(actualBytes, expectedBytes) != 1 {
			return "", errors.New("downloaded installer SHA-256 mismatch")
		}
	}

	if err := AssertBinaryMagic(tempPath, goos); err != nil {
		return "", err
	}

	if err := os.Rename(tempPath, destPath); err != nil {
		return "", err
	}
	cleanup = false
	return destPath, nil
}
