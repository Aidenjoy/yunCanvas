//go:build windows

package yundashi

import (
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func launchInstallerPlatform(filePath, _ string) error {
	workDir := filepath.Dir(filePath)
	if workDir == "" {
		workDir = os.TempDir()
	}

	// Primary: delegate to explorer.exe so the Windows Shell spawns the NSIS
	// wizard outside any KILL_ON_JOB_CLOSE Job Object attached to the app.
	explorerCmd := exec.Command("explorer.exe", filePath)
	explorerCmd.Dir = workDir
	if err := explorerCmd.Start(); err == nil {
		_ = explorerCmd.Process.Release()
		return nil
	}

	// Fallback: launch directly with CREATE_BREAKAWAY_FROM_JOB | DETACHED_PROCESS.
	cmd := exec.Command(filePath)
	cmd.Dir = workDir
	cmd.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_BREAKAWAY_FROM_JOB,
	}
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
		return nil
	}

	// Last resort: without CREATE_BREAKAWAY_FROM_JOB (if job disallows breakaway).
	cmd2 := exec.Command(filePath)
	cmd2.Dir = workDir
	cmd2.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
	if err := cmd2.Start(); err != nil {
		return err
	}
	_ = cmd2.Process.Release()
	return nil
}
