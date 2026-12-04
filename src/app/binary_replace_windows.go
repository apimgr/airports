//go:build windows

package app

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

func replaceBinary(currentPath, newBinaryPath string) error {
	runningPath := currentPath + ".running-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.Rename(currentPath, runningPath); err != nil {
		return fmt.Errorf("rename running binary to backup: %w", err)
	}
	if err := os.Rename(newBinaryPath, currentPath); err != nil {
		if restoreErr := os.Rename(runningPath, currentPath); restoreErr != nil {
			return fmt.Errorf("install updated binary: %w; restore previous binary: %v", err, restoreErr)
		}
		return fmt.Errorf("install updated binary: %w", err)
	}
	return nil
}
