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
	AppID             string          `json:"appId"`
	ProtocolScheme    string          `json:"protocolScheme"`
	ArtifactPrefix    string          `json:"artifactPrefix"`
	DataDirName       string          `json:"dataDirName"`
	RuntimeDirName    string          `json:"runtimeDirName"`
	UtokenBaseURL     string          `json:"utokenBaseUrl"`
	// AuthBase 只承载登录链路（浏览器授权页、换票、撤销）。登录域名与业务域名可能不同，
	// 例如登录走 canvas.uyaogui.com、业务接口走 token.uyaogui.com。
	AuthBase string `json:"authBaseUrl,omitempty"`
	// APIBase 承载除登录外的全部业务接口（模型目录、媒体、额度、代理、充值）。
	APIBase           string          `json:"apiBaseUrl,omitempty"`
	Insecure          bool            `json:"insecure"`
	UtokenOnly        bool            `json:"utokenOnly"`
	HideUpstreamLinks bool            `json:"hideUpstreamLinks"`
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
		if parsed.Version != 1 || parsed.APIBaseURL() == "" {
			continue
		}
		return parsed, true
	}
	return RuntimeContract{}, false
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

// productLabel returns the contract product name, or a neutral fallback when no
// runtime contract is present (upstream / dev builds).
//
// 这里刻意不写任何品牌字面量：Go 字符串常量会被编进二进制，写死品牌名等于把
// 品牌泄露固化进产物（白牌门禁会直接拦下）。
func productLabel() string {
	if name := ProductName(); name != "" {
		return name
	}
	return "Canvas"
}

// authSuccessHint 是授权回调落地页的提示语。有契约时带产品名，无契约时保持中性。
func authSuccessHint() string {
	if name := ProductName(); name != "" {
		return "授权成功，可返回" + name
	}
	return "授权成功，可返回应用"
}

// loginRequiredMessage 是「未登录」提示。产品名只在契约存在时插入。
func loginRequiredMessage() string {
	if name := ProductName(); name != "" {
		return "未登录" + name + "账号"
	}
	return "未登录账号"
}

// AppSlug returns a lowercase identifier prefix for diagnostic/log filenames, or "" when inactive.
func AppSlug() string {
	load()
	if !loaded {
		return ""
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

// normalizeBaseURL 去掉首尾空白与结尾斜杠，保证拼接路径时不出现双斜杠。
func normalizeBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// APIBaseURL 返回业务接口域名：优先 apiBaseUrl，旧契约缺省时回退 utokenBaseUrl。
// 登录域名（authBaseUrl）永远不会被当作业务域名返回。
func (c RuntimeContract) APIBaseURL() string {
	if base := normalizeBaseURL(c.APIBase); base != "" {
		return base
	}
	return normalizeBaseURL(c.UtokenBaseURL)
}

// AuthBaseURL 返回登录链路域名：优先 authBaseUrl，缺省时回退 APIBaseURL，
// 保证只有 utokenBaseUrl 的旧契约行为完全不变。
func (c RuntimeContract) AuthBaseURL() string {
	if base := normalizeBaseURL(c.AuthBase); base != "" {
		return base
	}
	return c.APIBaseURL()
}

// APIBaseURL 返回当前契约的业务接口域名，未激活时返回空串。
func APIBaseURL() string {
	load()
	if !loaded {
		return ""
	}
	return loadedContract.APIBaseURL()
}

// AuthBaseURL 返回当前契约的登录链路域名，未激活时返回空串。
func AuthBaseURL() string {
	load()
	if !loaded {
		return ""
	}
	return loadedContract.AuthBaseURL()
}

// ManagedOrigin 返回受管业务源（本地桥接优先，否则 API 域名），未激活时返回空串。
// 上游 BeefTV 兼容层用它定位模型/媒体/额度接口，因此这里只能是业务域名。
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
	return loadedContract.APIBaseURL()
}

// SetLoopbackOrigin sets the in-process local bridge origin (e.g. http://127.0.0.1:12345).
func SetLoopbackOrigin(origin string) {
	originMu.Lock()
	loopbackOrigin = strings.TrimRight(strings.TrimSpace(origin), "/")
	originMu.Unlock()
}

// WalletURL returns the direct wallet URL (<apiBaseUrl>/wallet) when active,
// or "" when inactive. 钱包页属于业务站点，跟着业务域名走。
func WalletURL() string {
	load()
	if !loaded {
		return ""
	}
	base := loadedContract.APIBaseURL()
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
