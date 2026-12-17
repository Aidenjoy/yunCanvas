//go:build windows

package yundashi

import (
	"log"
	"os"
	"path/filepath"
	"runtime/debug"

	"golang.org/x/sys/windows"
)

const maxDesktopStderrLogBytes = 2 << 20 // 2MB

var desktopStderrFile *os.File

// InitDesktopStderrLog redirects stderr, standard logger, and Go crash output
// to <dataDir>/logs/desktop-stderr.log on Windows. Failures degrade silently.
func InitDesktopStderrLog(dataDir string) {
	if dataDir == "" {
		return
	}
	logDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return
	}
	logPath := filepath.Join(logDir, "desktop-stderr.log")
	if info, err := os.Stat(logPath); err == nil && info.Size() > 0 {
		prevPath := filepath.Join(logDir, "desktop-stderr.prev.log")
		_ = os.Remove(prevPath)
		_ = os.Rename(logPath, prevPath)
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	desktopStderrFile = f
	_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(f.Fd()))
	os.Stderr = f
	log.SetOutput(f)
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
}
