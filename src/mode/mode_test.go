package mode

import (
	"errors"
	"os"
	"testing"
)

// resetState restores the package-level mode/debug singletons to their
// zero-value equivalents before and after each test so tests never leak
// state into one another (Get/Set/SetDebugEnabled are backed by shared globals).
func resetState(t *testing.T) {
	t.Helper()
	currentMode = AppModeProduction
	debugEnabled = false
	debugExplicit = false
	t.Cleanup(func() {
		currentMode = AppModeProduction
		debugEnabled = false
		debugExplicit = false
	})
}

func TestParseMode(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    AppMode
		wantErr bool
	}{
		{"development", "development", AppModeDevelopment, false},
		{"dev", "dev", AppModeDevelopment, false},
		{"devel", "devel", AppModeDevelopment, false},
		{"debug", "debug", AppModeDebug, false},
		{"production", "production", AppModeProduction, false},
		{"prod", "prod", AppModeProduction, false},
		{"uppercase", "PRODUCTION", AppModeProduction, false},
		{"mixed-case", "DeVeLoPmEnT", AppModeDevelopment, false},
		{"whitespace", "  production  ", AppModeProduction, false},
		{"empty", "", AppModeProduction, true},
		{"invalid", "bogus", AppModeProduction, true},
		{"invalid-with-spaces", "  bogus  ", AppModeProduction, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseAppMode(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseAppMode(%q): expected error, got nil", tt.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseAppMode(%q): unexpected error: %v", tt.input, err)
			}
			if got != tt.want {
				t.Errorf("ParseAppMode(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestSet(t *testing.T) {
	resetState(t)

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("SetAppMode(development): unexpected error: %v", err)
	}
	if GetAppMode() != AppModeDevelopment {
		t.Errorf("GetAppMode() = %q, want %q", GetAppMode(), AppModeDevelopment)
	}

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("SetAppMode(production): unexpected error: %v", err)
	}
	if GetAppMode() != AppModeProduction {
		t.Errorf("GetAppMode() = %q, want %q", GetAppMode(), AppModeProduction)
	}

	// Invalid input must not change the previously set mode.
	if err := SetAppMode("bogus"); err == nil {
		t.Fatal("SetAppMode(bogus): expected error, got nil")
	}
	if GetAppMode() != AppModeProduction {
		t.Errorf("GetAppMode() after failed SetAppMode = %q, want unchanged %q", GetAppMode(), AppModeProduction)
	}
}

func TestSetFromValue(t *testing.T) {
	t.Run("debug-alias-enables-debug", func(t *testing.T) {
		resetState(t)
		if err := SetAppModeFromValue("debug"); err != nil {
			t.Fatalf("SetAppModeFromValue(debug): unexpected error: %v", err)
		}
		if GetAppMode() != AppModeDebug {
			t.Errorf("GetAppMode() = %v, want %v", GetAppMode(), AppModeDebug)
		}
		if !IsDebugEnabled() {
			t.Error("IsDebugEnabled() = false, want true after SetAppModeFromValue(\"debug\")")
		}
	})

	t.Run("debug-alias-case-insensitive-and-trimmed", func(t *testing.T) {
		resetState(t)
		if err := SetAppModeFromValue("  DEBUG  "); err != nil {
			t.Fatalf("SetAppModeFromValue: unexpected error: %v", err)
		}
		if !IsDebugEnabled() {
			t.Error("IsDebugEnabled() = false, want true")
		}
	})

	t.Run("non-debug-value-does-not-touch-debug-flag", func(t *testing.T) {
		resetState(t)
		SetDebugEnabled(true)
		if err := SetAppModeFromValue("production"); err != nil {
			t.Fatalf("SetAppModeFromValue(production): unexpected error: %v", err)
		}
		if !IsDebugEnabled() {
			t.Error("IsDebugEnabled() = false, want true (SetAppModeFromValue must not clear debug for non-debug values)")
		}
	})

	t.Run("invalid-value-returns-error", func(t *testing.T) {
		resetState(t)
		if err := SetAppModeFromValue("bogus"); err == nil {
			t.Fatal("SetAppModeFromValue(bogus): expected error, got nil")
		}
	})
}

func TestSetDebugAndIsDebug(t *testing.T) {
	resetState(t)

	if IsDebugEnabled() {
		t.Fatal("IsDebugEnabled() = true before any SetDebugEnabled call, want false")
	}
	SetDebugEnabled(true)
	if !IsDebugEnabled() {
		t.Error("IsDebugEnabled() = false after SetDebugEnabled(true), want true")
	}
	SetDebugEnabled(false)
	if IsDebugEnabled() {
		t.Error("IsDebugEnabled() = true after SetDebugEnabled(false), want false")
	}
}

func TestIsDevelopmentIsProduction(t *testing.T) {
	resetState(t)

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !IsAppModeProd() {
		t.Error("IsAppModeProd() = false, want true")
	}
	if IsAppModeDev() {
		t.Error("IsAppModeDev() = true, want false")
	}

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !IsAppModeDev() {
		t.Error("IsAppModeDev() = false, want true")
	}
	if IsAppModeProd() {
		t.Error("IsAppModeProd() = true, want false")
	}
}

func TestInitialize(t *testing.T) {
	t.Run("cli-flag-wins", func(t *testing.T) {
		resetState(t)
		t.Setenv("MODE", "production")
		if err := Initialize("development"); err != nil {
			t.Fatalf("Initialize: unexpected error: %v", err)
		}
		if GetAppMode() != AppModeDevelopment {
			t.Errorf("GetAppMode() = %q, want %q (CLI flag must win over env)", GetAppMode(), AppModeDevelopment)
		}
	})

	t.Run("env-var-used-when-no-cli-flag", func(t *testing.T) {
		resetState(t)
		t.Setenv("MODE", "development")
		if err := Initialize(""); err != nil {
			t.Fatalf("Initialize: unexpected error: %v", err)
		}
		if GetAppMode() != AppModeDevelopment {
			t.Errorf("GetAppMode() = %v, want %v", GetAppMode(), AppModeDevelopment)
		}
	})

	t.Run("default-production-when-nothing-set", func(t *testing.T) {
		resetState(t)
		t.Setenv("MODE", "")
		if err := Initialize(""); err != nil {
			t.Fatalf("Initialize: unexpected error: %v", err)
		}
		if GetAppMode() != AppModeProduction {
			t.Errorf("GetAppMode() = %q, want default %q", GetAppMode(), AppModeProduction)
		}
	})

	t.Run("invalid-cli-flag-returns-error", func(t *testing.T) {
		resetState(t)
		if err := Initialize("bogus"); err == nil {
			t.Fatal("Initialize(bogus): expected error, got nil")
		}
	})

	t.Run("invalid-env-var-returns-error", func(t *testing.T) {
		resetState(t)
		t.Setenv("MODE", "bogus")
		if err := Initialize(""); err == nil {
			t.Fatal("Initialize with bad MODE env: expected error, got nil")
		}
	})

	t.Run("mode-debug-alias-via-env", func(t *testing.T) {
		resetState(t)
		t.Setenv("MODE", "debug")
		if err := Initialize(""); err != nil {
			t.Fatalf("Initialize: unexpected error: %v", err)
		}
		if GetAppMode() != AppModeDebug {
			t.Errorf("GetAppMode() = %v, want %v", GetAppMode(), AppModeDebug)
		}
		if !IsDebugEnabled() {
			t.Error("IsDebugEnabled() = false, want true (MODE=debug alias)")
		}
	})
}

func TestInitializeDebug(t *testing.T) {
	t.Run("cli-flag-highest-priority", func(t *testing.T) {
		resetState(t)
		t.Setenv("DEBUG", "false")
		InitializeDebug(true)
		if !IsDebugEnabled() {
			t.Error("IsDebugEnabled() = false, want true (CLI flag must win)")
		}
	})

	t.Run("env-var-truthy", func(t *testing.T) {
		resetState(t)
		t.Setenv("DEBUG", "true")
		InitializeDebug(false)
		if !IsDebugEnabled() {
			t.Error("IsDebugEnabled() = false, want true")
		}
	})

	t.Run("env-var-falsy-overrides-alias", func(t *testing.T) {
		resetState(t)
		SetDebugEnabled(true) // simulate MODE=debug alias already applied
		t.Setenv("DEBUG", "false")
		InitializeDebug(false)
		if IsDebugEnabled() {
			t.Error("IsDebugEnabled() = true, want false (DEBUG=false must win over alias)")
		}
	})

	t.Run("env-var-unset-leaves-alias-untouched", func(t *testing.T) {
		resetState(t)
		SetDebugEnabled(true) // simulate MODE=debug alias already applied
		unsetEnv(t, "DEBUG")
		InitializeDebug(false)
		if !IsDebugEnabled() {
			t.Error("IsDebugEnabled() = false, want true (unset DEBUG must leave alias in place)")
		}
	})

	t.Run("env-var-empty-leaves-alias-untouched", func(t *testing.T) {
		resetState(t)
		SetDebugEnabled(true)
		t.Setenv("DEBUG", "")
		InitializeDebug(false)
		if !IsDebugEnabled() {
			t.Error("IsDebugEnabled() = false, want true (empty DEBUG counts as unset)")
		}
	})

	t.Run("default-false-when-nothing-set", func(t *testing.T) {
		resetState(t)
		unsetEnv(t, "DEBUG")
		InitializeDebug(false)
		if IsDebugEnabled() {
			t.Error("IsDebugEnabled() = true, want false (default)")
		}
	})
}

// unsetEnv removes an environment variable for the duration of the test,
// restoring its previous value (or absence) afterward.
func unsetEnv(t *testing.T, key string) {
	t.Helper()
	prev, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unset %s: %v", key, err)
	}
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(key, prev)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func TestGetErrorDetail(t *testing.T) {
	resetState(t)

	if got := GetErrorDetail(nil); got != "" {
		t.Errorf("GetErrorDetail(nil) = %q, want empty string", got)
	}

	testErr := errors.New("boom: connection refused")

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := GetErrorDetail(testErr); got != testErr.Error() {
		t.Errorf("GetErrorDetail in development = %q, want %q", got, testErr.Error())
	}

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got := GetErrorDetail(testErr)
	if got == testErr.Error() {
		t.Error("GetErrorDetail in production leaked the raw error detail")
	}
	if got == "" {
		t.Error("GetErrorDetail in production returned empty string, want generic message")
	}
}

func TestShouldShowDebugEndpoints(t *testing.T) {
	resetState(t)

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	SetDebugEnabled(false)
	if ShouldShowDebugEndpoints() {
		t.Error("ShouldShowDebugEndpoints() = true with debug off, want false")
	}

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if ShouldShowDebugEndpoints() {
		t.Error("ShouldShowDebugEndpoints() = true in development with debug off, want false")
	}

	SetDebugEnabled(true)
	if !ShouldShowDebugEndpoints() {
		t.Error("ShouldShowDebugEndpoints() = false with debug on, want true")
	}

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !ShouldShowDebugEndpoints() {
		t.Error("ShouldShowDebugEndpoints() = false in production with debug on, want true (AppModeProduction+AppModeDebug must be reachable)")
	}
	SetDebugEnabled(false)
}

func TestGetCacheHeaders(t *testing.T) {
	resetState(t)

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	dev := GetCacheHeaders()
	if dev.CacheControl != "no-cache, no-store, must-revalidate" {
		t.Errorf("development CacheControl = %q", dev.CacheControl)
	}
	if dev.Pragma != "no-cache" {
		t.Errorf("development Pragma = %q, want no-cache", dev.Pragma)
	}
	if dev.Expires != "0" {
		t.Errorf("development Expires = %q, want 0", dev.Expires)
	}

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	prod := GetCacheHeaders()
	if prod.CacheControl != "public, max-age=31536000, immutable" {
		t.Errorf("production CacheControl = %q", prod.CacheControl)
	}
	if prod.Pragma != "" {
		t.Errorf("production Pragma = %q, want empty", prod.Pragma)
	}
	if prod.Expires != "" {
		t.Errorf("production Expires = %q, want empty", prod.Expires)
	}
}

func TestGetLogLevel(t *testing.T) {
	resetState(t)

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := GetLogLevel(); got != "debug" {
		t.Errorf("getLogLevel() in development = %q, want debug", got)
	}

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := GetLogLevel(); got != "info" {
		t.Errorf("getLogLevel() in production = %q, want info", got)
	}
}

func TestShouldCacheTemplates(t *testing.T) {
	resetState(t)

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !ShouldCacheTemplates() {
		t.Error("ShouldCacheTemplates() = false in production, want true")
	}

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if ShouldCacheTemplates() {
		t.Error("ShouldCacheTemplates() = true in development, want false")
	}
}

func TestShouldEnableAutoReload(t *testing.T) {
	resetState(t)

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !ShouldEnableAutoReload() {
		t.Error("ShouldEnableAutoReload() = false in development, want true")
	}

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if ShouldEnableAutoReload() {
		t.Error("ShouldEnableAutoReload() = true in production, want false")
	}
}

func TestShouldEnableProfiling(t *testing.T) {
	resetState(t)

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	SetDebugEnabled(false)
	if ShouldEnableProfiling() {
		t.Error("ShouldEnableProfiling() = true in development with debug off, want false")
	}

	SetDebugEnabled(true)
	if !ShouldEnableProfiling() {
		t.Error("ShouldEnableProfiling() = false with debug on, want true")
	}

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !ShouldEnableProfiling() {
		t.Error("ShouldEnableProfiling() = false in production with debug on, want true (AppModeProduction+AppModeDebug must be reachable)")
	}
	SetDebugEnabled(false)
}

func TestSetDebugTogglesRuntimeProfiling(t *testing.T) {
	resetState(t)

	SetDebugEnabled(true)
	if !IsDebugEnabled() {
		t.Error("IsDebugEnabled() = false after SetDebugEnabled(true)")
	}

	SetDebugEnabled(false)
	if IsDebugEnabled() {
		t.Error("IsDebugEnabled() = true after SetDebugEnabled(false)")
	}
}

func TestGetPanicRecoveryMode(t *testing.T) {
	resetState(t)

	if err := SetAppMode("development"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := GetPanicRecoveryMode(); got != "verbose" {
		t.Errorf("GetPanicRecoveryMode() in development = %q, want verbose", got)
	}

	if err := SetAppMode("production"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := GetPanicRecoveryMode(); got != "graceful" {
		t.Errorf("GetPanicRecoveryMode() in production = %q, want graceful", got)
	}
}

func TestModeString(t *testing.T) {
	if AppModeDevelopment.String() != "development" {
		t.Errorf("AppModeDevelopment.String() = %q, want development", AppModeDevelopment.String())
	}
	if AppModeProduction.String() != "production" {
		t.Errorf("AppModeProduction.String() = %q, want production", AppModeProduction.String())
	}
	if AppModeDebug.String() != "debug" {
		t.Errorf("AppModeDebug.String() = %q, want debug", AppModeDebug.String())
	}
}

func TestGetAppModeString(t *testing.T) {
	resetState(t)
	if got := GetAppModeString(); got != "production" {
		t.Errorf("GetAppModeString() = %q, want production", got)
	}
	if err := SetAppMode("development"); err != nil {
		t.Fatal(err)
	}
	SetDebugEnabled(true)
	if got := GetAppModeString(); got != "development [debugging]" {
		t.Errorf("GetAppModeString() = %q, want development [debugging]", got)
	}
	if err := SetAppMode("debug"); err != nil {
		t.Fatal(err)
	}
	if got := GetAppModeString(); got != "debug [debugging]" {
		t.Errorf("GetAppModeString() for debug mode = %q, want debug [debugging]", got)
	}
}

func TestInitializeDebugFlagExplicitFalseOverridesModeDefault(t *testing.T) {
	resetState(t)
	if err := SetAppMode("debug"); err != nil {
		t.Fatal(err)
	}
	InitializeDebugFlag(false, true)
	if IsDebugEnabled() {
		t.Fatal("explicit --debug=false did not override the debug-mode default")
	}
	if GetAppModeString() != "debug" {
		t.Fatalf("GetAppModeString() = %q, want debug", GetAppModeString())
	}
}

func TestModeValidate(t *testing.T) {
	if err := AppModeProduction.ValidateAppMode(); err != nil {
		t.Errorf("AppModeProduction.ValidateAppMode() = %v, want nil", err)
	}
	if err := AppModeDevelopment.ValidateAppMode(); err != nil {
		t.Errorf("AppModeDevelopment.ValidateAppMode() = %v, want nil", err)
	}
	if err := AppMode(-1).ValidateAppMode(); err == nil {
		t.Error("AppMode(-1).ValidateAppMode(): expected error, got nil")
	}
}
