//go:build darwin

package yundashi

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const darwinOpenTimeout = 30 * time.Second

func launchInstallerPlatform(filePath, _ string) error {
	cleanPath, err := ValidateDarwinDmgPath(filePath)
	if err != nil {
		return err
	}
	info, err := os.Stat(cleanPath)
	if err != nil {
		return fmt.Errorf("installer not accessible: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("installer path is a directory: %s", cleanPath)
	}

	// Open the DMG synchronously with a bounded timeout so we verify LaunchServices
	// actually opened the image before quitting, and reliably hit the Finder
	// reveal fallback (-R) if opening/mounting fails.
	ctx, cancel := context.WithTimeout(context.Background(), darwinOpenTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/open", BuildDarwinOpenArgs(cleanPath, false)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Run(); err == nil {
		return nil
	}

	// Fallback: reveal the downloaded DMG in Finder if opening it directly fails.
	revealCtx, revealCancel := context.WithTimeout(context.Background(), darwinOpenTimeout)
	defer revealCancel()
	revealCmd := exec.CommandContext(revealCtx, "/usr/bin/open", BuildDarwinOpenArgs(cleanPath, true)...)
	revealCmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return revealCmd.Run()
}
