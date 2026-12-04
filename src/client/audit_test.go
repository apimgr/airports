package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIUpdateRestartUsesPrivateOneShotFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	previousVersion := Version
	Version = "2.0.0"
	t.Cleanup(func() { Version = previousVersion })
	if err := writeCLIUpdateRestartMarker("1.9.0", Version); err != nil {
		t.Fatalf("writeCLIUpdateRestartMarker: %v", err)
	}
	markerPath := cliLogFilePath() + ".update"
	if info, err := os.Stat(markerPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("update marker permissions = %v, error = %v; want 0600", info, err)
	}
	logCLIUpdateRestart()
	if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
		t.Fatalf("one-shot update marker remains: %v", err)
	}
	logData, err := os.ReadFile(filepath.Join(home, ".local", "log", "apimgr", "airports", "cli.log"))
	if err != nil {
		t.Fatalf("read CLI audit log: %v", err)
	}
	for _, value := range []string{"cli.update_completed", "old_version=\"1.9.0\"", "new_version=\"2.0.0\""} {
		if !strings.Contains(string(logData), value) {
			t.Errorf("CLI audit log %q does not contain %q", logData, value)
		}
	}
}
