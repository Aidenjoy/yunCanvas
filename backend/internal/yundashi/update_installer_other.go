//go:build !windows && !darwin

package yundashi

import "fmt"

func launchInstallerPlatform(_, goos string) error {
	return fmt.Errorf("unsupported install platform: %s", goos)
}
