package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

type cliUpdateRestartRecord struct {
	OldVersion string `json:"old_version"`
	NewVersion string `json:"new_version"`
}

func cliLogFilePath() string {
	if runtime.GOOS == "windows" {
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			home, err := os.UserHomeDir()
			if err != nil || home == "" {
				return ""
			}
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(localAppData, "apimgr", "airports", "log", "cli.log")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "log", "apimgr", "airports", "cli.log")
}

func writeCLIAudit(event, fields string) {
	line := "timestamp=" + time.Now().UTC().Format(time.RFC3339) + " event=" + event + " " + fields
	if logPath := cliLogFilePath(); logPath != "" {
		if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err == nil {
			if file, openErr := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); openErr == nil {
				_, _ = fmt.Fprintln(file, line)
				_ = file.Close()
			} else {
				_, _ = fmt.Fprintf(os.Stderr, "CLI audit log unavailable: %v\n", openErr)
			}
		} else {
			_, _ = fmt.Fprintf(os.Stderr, "CLI audit log unavailable: %v\n", err)
		}
	}
	_, _ = fmt.Fprintln(os.Stderr, line)
}

func writeCLIUpdateRestartMarker(oldVersion, newVersion string) error {
	logPath := cliLogFilePath()
	if logPath == "" {
		return fmt.Errorf("cannot resolve CLI audit log path")
	}
	path := logPath + ".update"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create CLI audit directory: %w", err)
	}
	data, err := json.Marshal(cliUpdateRestartRecord{OldVersion: oldVersion, NewVersion: newVersion})
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func logCLIUpdateRestart() {
	logPath := cliLogFilePath()
	if logPath == "" {
		return
	}
	path := logPath + ".update"
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = os.Remove(path)
	var record cliUpdateRestartRecord
	if json.Unmarshal(data, &record) != nil || record.OldVersion == "" || record.NewVersion == "" || normalizeSemver(record.NewVersion) != normalizeSemver(Version) {
		return
	}
	writeCLIAudit("cli.update_completed", "old_version="+strconv.Quote(record.OldVersion)+" new_version="+strconv.Quote(record.NewVersion)+" os_arch="+strconv.Quote(runtime.GOOS+"-"+runtime.GOARCH))
}
