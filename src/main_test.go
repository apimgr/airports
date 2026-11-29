package main

import (
	"bytes"
	"errors"
	"testing"

	"github.com/apimgr/airports/src/app"
	"github.com/apimgr/airports/src/config"
)

func TestRunErrorExitCodeReportsUsageErrors(t *testing.T) {
	var stderr bytes.Buffer
	code := runErrorExitCode(&stderr, "airports", config.UsageError{Err: errors.New("missing maintenance mode target")})
	if code != 2 {
		t.Fatalf("runErrorExitCode() = %d, want 2", code)
	}
	if got, want := stderr.String(), "airports: missing maintenance mode target\nRun airports --help for usage.\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

func TestRunErrorExitCodeReportsGeneralErrors(t *testing.T) {
	var stderr bytes.Buffer
	code := runErrorExitCode(&stderr, "airports", errors.New("startup failed"))
	if code != 1 {
		t.Fatalf("runErrorExitCode() = %d, want 1", code)
	}
	if got, want := stderr.String(), "airports: startup failed\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

func TestRunErrorExitCodePreservesExplicitExitStatus(t *testing.T) {
	var stderr bytes.Buffer
	code := runErrorExitCode(&stderr, "airports", app.ExitError{Code: 75})
	if code != 75 || stderr.Len() != 0 {
		t.Fatalf("runErrorExitCode() = %d, stderr=%q; want 75 and no duplicate diagnostic", code, stderr.String())
	}
}
