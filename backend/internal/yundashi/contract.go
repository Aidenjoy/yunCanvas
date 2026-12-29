// Package yundashi loads the optional YunCanvas runtime contract (yuncanvas-runtime.json).
// When no contract is present, every accessor reports inactive / empty so upstream BeefTV
// behavior remains 100% intact.
package yundashi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const RuntimeConfigEnv = "YUNCANVAS_RUNTIME_CONFIG"
const RuntimeFileName = "yuncanvas-runtime.json"

type UpdateContract struct {
	FeedURL      string            `json:"feedUrl"`
	ReleaseType  string            `json:"releaseType,omitempty"`
	ReleaseTypes map[string]string `json:"releaseTypes,omitempty"`
}

type RuntimeContract struct {
	Version           int             `json:"version"`
	Env               string          `json:"env"`
	ProductName       string          `json:"productName"`
	ShortName         string          `json:"shortName"`
	InstallerPrefix   string          `json:"installerPrefix,omitempty"`
	BrandSlug         string          `json:"brandSlug,omitempty"`
	AppID             string          `json:"appId"`
	ProtocolScheme    string          `json:"protocolScheme"`
	ArtifactPrefix    string          `json:"artifactPrefix"`
	DataDirName       string          `json:"dataDirName"`
	RuntimeDirName    string          `json:"runtimeDirName"`
	CanvasBaseURL     string          `json:"canvasBaseUrl,omitempty"`
	SkillHubBaseURL   string          `json:"skillHubBaseUrl,omitempty"`
	UtokenBaseURL     string          `json:"utokenBaseUrl,omitempty"`
	Insecure          bool            `json:"insecure"`
	UtokenOnly        bool            `json:"utokenOnly"`
	HideUpstreamLinks bool            `json:"hideUpstreamLinks"`
	GatewayDebugLog   bool            `json:"gatewayDebugLog,omitempty"`
	AppVersion        string          `json:"appVersion"`
	UpdateFeedURL     *string         `json:"updateFeedUrl"`
	Update            *UpdateContract `json:"update"`
}

var (
	loadOnce       sync.Once
	loaded         bool
	loadedContract RuntimeContract

	originMu       sync.RWMutex
	loopbackOrigin string
)

func load() {
	loadOnce.Do(func() {
		loadedContract, loaded = loadContract(candidatePaths())
	})
}

// loadContract returns the first candidate that holds a valid contract. Split from load so tests can
// exercise a bundle layout without touching the process-wide sync.Once.
func loadContract(candidates []string) (RuntimeContract, bool) {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		raw, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var parsed RuntimeContract
		if err := json.Unmarshal(raw, &parsed); err != nil {
			continue
		}
		if parsed.Version != 1 || parsed.EffectiveBaseURL() == "" {
			continue
		}
		if strings.TrimSpace(parsed.CanvasBaseURL) == "" {
			parsed.CanvasBaseURL = parsed.UtokenBaseURL
		}
		parsed.CanvasBaseURL = normalizeLegacyCanvasDomain(parsed.CanvasBaseURL)
		parsed.UtokenBaseURL = normalizeLegacyCanvasDomain(parsed.UtokenBaseURL)
		if parsed.UpdateFeedURL != nil {
			migrated := normalizeLegacyUpdateFeedURL(*parsed.UpdateFeedURL)
			parsed.UpdateFeedURL = &migrated
		}
		if parsed.Update != nil {
			parsed.Update.FeedURL = normalizeLegacyUpdateFeedURL(parsed.Update.FeedURL)
		}
		return parsed, true
	}
	return RuntimeContract{}, false
}

func normalizeLegacyCanvasDomain(raw string) string {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	for _, legacy := range []string{"https://canvas.yundashi.com", "http://canvas.yundashi.com"} {
		if lower == legacy || strings.HasPrefix(lower, legacy+"/") {
			return "https://plavo.yundashi.com" + trimmed[len(legacy):]
		}
	}
	return trimmed
}

func normalizeLegacyUpdateFeedURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	for _, legacy := range []string{"https://canvas.yundashi.com", "http://canvas.yundashi.com"} {
		if lower == legacy || strings.HasPrefix(lower, legacy+"/") {
			return "https://token.yundashi.com" + trimmed[len(legacy):]
		}
	}
	return trimmed
}

func candidatePaths() []string {
	var executable string
	if exe, err := os.Executable(); err == nil {
		executable = exe
	}
	return candidatePathsFor(executable)
}

// candidatePathsFor is the pure half of candidatePaths. Inside a macOS bundle the executable lives in
// Contents/MacOS, so "<exeDir>/../Resources/yuncanvas-runtime.json" resolves to Contents/Resources,
// which is where package-mac-app.mjs stages the contract.
func candidatePathsFor(executable string) []string {
	var paths []string
	if envPath := strings.TrimSpace(os.Getenv(RuntimeConfigEnv)); envPath != "" {
		paths = append(paths, envPath)
	}
	if exe := strings.TrimSpace(executable); exe != "" {
		exeDir := filepath.Dir(exe)
		paths = append(paths,
			filepath.Join(exeDir, RuntimeFileName),
			filepath.Join(exeDir, "..", "Resources", RuntimeFileName),
		)
	}
	return paths
}

// Active reports whether a valid yuncanvas-runtime.json contract was loaded.
func Active() bool {
	load()
	return loaded
}

// Contract returns the loaded RuntimeContract and whether it is active.
func Contract() (RuntimeContract, bool) {
	load()
	return loadedContract, loaded
}

// IsUtokenOnly reports whether custom channels / BYOK should be disabled.
func IsUtokenOnly() bool {
	load()
	return loaded && loadedContract.UtokenOnly
}

// HideUpstreamLinks reports whether upstream BeefTV external links should be hidden.
func HideUpstreamLinks() bool {
	load()
	return loaded && loadedContract.HideUpstreamLinks
}

// DataDirName returns the isolated data directory name, or "" when inactive.
func DataDirName() string {
	load()
	if !loaded {
		return ""
	}
	return strings.TrimSpace(loadedContract.DataDirName)
}

// ProductName returns the configured product display name, or "" when inactive.
func ProductName() string {
	load()
	if !loaded {
		return ""
	}
	return strings.TrimSpace(loadedContract.ProductName)
}

// AppSlug returns a lowercase identifier prefix for diagnostic/log filenames, or "" when inactive.
func AppSlug() string {
	load()
	if !loaded {
		return ""
	}
	if slug := strings.TrimSpace(loadedContract.BrandSlug); slug != "" {
		return strings.ToLower(slug)
	}
	if prefix := strings.TrimSpace(loadedContract.ArtifactPrefix); prefix != "" {
		return strings.ToLower(prefix)
	}
	return "yuncanvas"
}

// RuntimeDirName returns the isolated Windows runtime descriptor directory name, or "" when inactive.
func RuntimeDirName() string {
	load()
	if !loaded {
		return ""
	}
	return strings.TrimSpace(loadedContract.RuntimeDirName)
}

// EffectiveBaseURL returns the configured canvasBaseUrl, falling back to legacy utokenBaseUrl.
func (c RuntimeContract) EffectiveBaseURL() string {
	if v := strings.TrimRight(strings.TrimSpace(c.CanvasBaseURL), "/"); v != "" {
		return v
	}
	return strings.TrimRight(strings.TrimSpace(c.UtokenBaseURL), "/")
}

// EffectiveSkillHubBaseURL returns the configured skillHubBaseUrl, falling back to EffectiveBaseURL.
func (c RuntimeContract) EffectiveSkillHubBaseURL() string {
	if v := strings.TrimRight(strings.TrimSpace(c.SkillHubBaseURL), "/"); v != "" {
		return v
	}
	return c.EffectiveBaseURL()
}

// EffectiveGatewayDebugLog returns whether upstream gateway JSONL debug logging is enabled.
// YUNDASHI_GATEWAY_LOG (1|true / 0|false) takes precedence over the profile setting.
func (c RuntimeContract) EffectiveGatewayDebugLog() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("YUNDASHI_GATEWAY_LOG"))) {
	case "1", "true":
		return true
	case "0", "false":
		return false
	default:
		return c.GatewayDebugLog
	}
}

// ManagedOrigin returns the active managed origin (loopback bridge if set, else EffectiveBaseURL),
// or "" when inactive.
func ManagedOrigin() string {
	load()
	if !loaded {
		return ""
	}
	originMu.RLock()
	override := loopbackOrigin
	originMu.RUnlock()
	if override != "" {
		return override
	}
	return loadedContract.EffectiveBaseURL()
}

// SetLoopbackOrigin sets the in-process local bridge origin (e.g. http://127.0.0.1:12345).
func SetLoopbackOrigin(origin string) {
	originMu.Lock()
	loopbackOrigin = strings.TrimRight(strings.TrimSpace(origin), "/")
	originMu.Unlock()
}

// WalletURL returns the direct wallet URL (<canvasBaseUrl>/wallet) when active,
// or "" when inactive.
func WalletURL() string {
	load()
	if !loaded {
		return ""
	}
	base := loadedContract.EffectiveBaseURL()
	if base == "" {
		return ""
	}
	return base + "/wallet"
}

// ResetForTest resets cached contract state for unit tests.
func ResetForTest() {
	loadOnce = sync.Once{}
	loaded = false
	loadedContract = RuntimeContract{}
	SetLoopbackOrigin("")
}
