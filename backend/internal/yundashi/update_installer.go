package yundashi

import (
	"fmt"
	"os"
	"os/exec"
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
	switch goos {
	case "windows":
		cmd := exec.Command(filePath, "--updated", "--force-run")
		cmd.Dir = os.TempDir()
		if err := cmd.Start(); err != nil {
			return err
		}
		_ = cmd.Process.Release()
		return nil
	case "darwin":
		cmd := exec.Command("open", filePath)
		if err := cmd.Start(); err != nil {
			return err
		}
		_ = cmd.Process.Release()
		return nil
	default:
		return fmt.Errorf("unsupported install platform: %s", goos)
	}
}
