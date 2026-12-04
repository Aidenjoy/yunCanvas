package yundashi

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	quitHookMu sync.RWMutex
	quitHookFn func()
)

// RegisterDesktopQuitHook registers the Wails desktop quit callback so the update
// manager can launch the downloaded installer and exit the running app cleanly.
func RegisterDesktopQuitHook(fn func()) {
	quitHookMu.Lock()
	quitHookFn = fn
	quitHookMu.Unlock()
}

// HasDesktopQuitHook reports whether a desktop quit hook has been registered.
func HasDesktopQuitHook() bool {
	quitHookMu.RLock()
	ok := quitHookFn != nil
	quitHookMu.RUnlock()
	return ok
}

func invokeDesktopQuitHook() {
	quitHookMu.RLock()
	fn := quitHookFn
	quitHookMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// ValidateDarwinDmgPath ensures the macOS update artifact is a clean .dmg path.
func ValidateDarwinDmgPath(filePath string) (string, error) {
	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" {
		return "", errors.New("empty installer path")
	}
	clean := filepath.Clean(trimmed)
	if !strings.HasSuffix(strings.ToLower(clean), ".dmg") {
		return "", fmt.Errorf("expected a .dmg update package: %s", filePath)
	}
	return clean, nil
}

// ResolveMacAppBundlePath derives the enclosing .app bundle path from an executable path.
func ResolveMacAppBundlePath(exePath string) string {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(exePath)))
	idx := strings.Index(clean, ".app/Contents/MacOS/")
	if idx == -1 {
		return ""
	}
	return clean[:idx+4]
}

// BuildDarwinOpenArgs returns the /usr/bin/open arguments for launching or revealing a DMG.
func BuildDarwinOpenArgs(dmgPath string, revealOnly bool) []string {
	if revealOnly {
		return []string{"-R", dmgPath}
	}
	return []string{dmgPath}
}

// LaunchInstaller starts the downloaded installer in a detached process.
func LaunchInstaller(filePath, goos string) error {
	if _, err := os.Stat(filePath); err != nil {
		return fmt.Errorf("installer not found: %w", err)
	}
	return launchInstallerPlatform(filePath, goos)
}
