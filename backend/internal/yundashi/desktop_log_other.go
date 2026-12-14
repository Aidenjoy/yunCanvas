//go:build !windows

package yundashi

// InitDesktopStderrLog is a no-op on non-Windows platforms.
func InitDesktopStderrLog(_ string) {}
