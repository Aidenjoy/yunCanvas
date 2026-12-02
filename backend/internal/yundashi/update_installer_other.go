//go:build !windows

package yundashi

import (
	"fmt"
	"os/exec"
)

func launchInstallerPlatform(filePath, goos string) error {
	switch goos {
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
