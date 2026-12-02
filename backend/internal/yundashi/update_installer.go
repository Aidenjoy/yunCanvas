package yundashi

import (
	"fmt"
	"os"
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

// LaunchInstaller starts the downloaded installer in a detached process.
func LaunchInstaller(filePath, goos string) error {
	if _, err := os.Stat(filePath); err != nil {
		return fmt.Errorf("installer not found: %w", err)
	}
	return launchInstallerPlatform(filePath, goos)
}
