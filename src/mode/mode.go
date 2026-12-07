package mode

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/apimgr/airports/src/common/diagnostics"
	"github.com/apimgr/airports/src/config"
)

// AppMode identifies the application's runtime behavior.
type AppMode int

const (
	AppModeProduction AppMode = iota
	AppModeDevelopment
	AppModeDebug
)

var (
	// currentMode stores the active application mode
	currentMode AppMode = AppModeProduction
	// mu protects concurrent access to currentMode
	mu sync.RWMutex

	// debugEnabled stores whether debug mode is active
	debugEnabled  bool
	debugExplicit bool
	// debugMu protects concurrent access to debugEnabled
	debugMu sync.RWMutex
)

// GetAppMode returns the current application mode
func GetAppMode() AppMode {
	mu.RLock()
	defer mu.RUnlock()
	return currentMode
}

// SetAppMode sets the application mode
// Valid values: "production", "prod", "development", "dev", "devel", "debug".
// A debug mode selection applies the default debug state unless an explicit
// --debug or DEBUG value has already taken precedence.
func SetAppMode(mode string) error {
	parsed, err := ParseAppMode(mode)
	if err != nil {
		return err
	}

	mu.Lock()
	currentMode = parsed
	mu.Unlock()
	setDebugDefault(parsed == AppModeDebug)
	return nil
}

// SetAppModeFromValue applies a raw --mode/MODE value.
func SetAppModeFromValue(value string) error {
	if err := SetAppMode(value); err != nil {
		return err
	}
	return nil
}

// SetDebugEnabled enables or disables debug mode and toggles the runtime profiling
// rates that back the /debug/pprof/block and /debug/pprof/mutex endpoints.
// Per AI.md PART 6, block/mutex profiling is driven by the debug flag, not
// by the app mode.
func SetDebugEnabled(enabled bool) {
	setDebugExplicit(enabled)
}

// updateProfilingSettings enables or disables Go's block/mutex profilers.
// A rate of 1 samples every blocking/contention event (debug mode); 0
// disables sampling entirely (default, non-debug behavior).
func updateProfilingSettings(enabled bool) {
	if enabled {
		runtime.SetBlockProfileRate(1)
		runtime.SetMutexProfileFraction(1)
		return
	}
	runtime.SetBlockProfileRate(0)
	runtime.SetMutexProfileFraction(0)
}

// IsDebugEnabled returns true if debug mode is currently enabled
func IsDebugEnabled() bool {
	debugMu.RLock()
	defer debugMu.RUnlock()
	return debugEnabled
}

// ParseAppMode parses a mode string into a AppMode constant
// Accepts: "dev", "devel", "development", "prod", "production", "debug"
// (case-insensitive). SetAppModeFromValue also enables diagnostics for debug.
func ParseAppMode(s string) (AppMode, error) {
	normalized := strings.ToLower(strings.TrimSpace(s))

	switch normalized {
	case "development", "dev", "devel":
		return AppModeDevelopment, nil
	case "debug":
		return AppModeDebug, nil
	case "production", "prod":
		return AppModeProduction, nil
	default:
		return AppModeProduction, fmt.Errorf("invalid mode: %q (expected: production, prod, development, dev, devel, or debug)", s)
	}
}

// IsAppModeDev returns true if the current mode is Development
func IsAppModeDev() bool {
	return GetAppMode() == AppModeDevelopment || GetAppMode() == AppModeDebug
}

// IsAppModeProd returns true if the current mode is Production
func IsAppModeProd() bool {
	return GetAppMode() == AppModeProduction
}

// GetAppModeString returns the current mode with the diagnostics suffix.
func GetAppModeString() string {
	name := GetAppMode().String()
	if IsDebugEnabled() {
		name += " [debugging]"
	}
	return name
}

// Initialize sets the mode based on priority order:
// 1. CLI flag (passed as parameter)
// 2. MODE environment variable
// 3. Default: production
// A raw value of "debug" (either source) selects Debug mode and enables
// diagnostics — see SetAppModeFromValue. Callers should apply
// InitializeDebug afterward so an explicit --debug/DEBUG=true always wins
// over the alias.
func Initialize(cliMode string) error {
	return InitializeWithConfig(cliMode, "")
}

// InitializeWithConfig applies CLI, environment, configured-file, then default precedence.
func InitializeWithConfig(cliMode, configuredMode string) error {
	// Priority 1: CLI flag
	if cliMode != "" {
		return SetAppModeFromValue(cliMode)
	}

	// Priority 2: Environment variable
	if envMode := os.Getenv("MODE"); envMode != "" {
		return SetAppModeFromValue(envMode)
	}
	if configuredMode != "" {
		return SetAppModeFromValue(configuredMode)
	}

	// Priority 3: Default (already set to AppModeProduction)
	return nil
}

// InitializeDebug resolves debug mode using the AI.md PART 6 priority order:
//  1. --debug CLI flag (cliDebug, highest priority)
//  2. A non-empty DEBUG environment variable (truthy values; empty is unset)
//  3. --mode debug / MODE=debug alias (already applied by Initialize via
//     SetAppModeFromValue before this is called)
//  4. Default: false
//
// Call Initialize first so the MODE=debug alias's debug-on side effect is in
// place, then call InitializeDebug so an explicit --debug flag or DEBUG env
// var can override it in either direction (including turning it back off via
// MODE=debug DEBUG=false).
func InitializeDebug(cliDebug bool) {
	// Priority 1: CLI flag
	if cliDebug {
		setDebugExplicit(true)
		return
	}

	// Priority 2: A non-empty environment value; empty counts as unset while
	// non-empty falsey values still override MODE=debug.
	if envDebug, ok := os.LookupEnv("DEBUG"); ok && envDebug != "" {
		setDebugExplicit(config.IsTruthy(envDebug))
		return
	}

	// Priority 3: MODE=debug alias already applied by Initialize/SetAppModeFromValue;
	// leave debugEnabled as-is.
	// Priority 4: Default false (already the zero value) when nothing set it.
}

// InitializeDebugFlag resolves an explicitly supplied CLI value, including false,
// before consulting DEBUG or the MODE=debug default.
func InitializeDebugFlag(enabled, explicit bool) {
	if explicit {
		setDebugExplicit(enabled)
		return
	}
	InitializeDebug(false)
}

func setDebugExplicit(enabled bool) {
	debugMu.Lock()
	debugExplicit = true
	debugEnabled = enabled
	debugMu.Unlock()
	diagnostics.SetDebugModeEnabled(enabled)
	updateProfilingSettings(enabled)
}

// setDebugDefault applies a mode-derived default unless an explicit source won.
func setDebugDefault(enabled bool) {
	debugMu.Lock()
	if debugExplicit {
		debugMu.Unlock()
		return
	}
	debugEnabled = enabled
	debugMu.Unlock()
	diagnostics.SetDebugModeEnabled(enabled)
	updateProfilingSettings(enabled)
}

// ShouldShowDebugEndpoints returns true if debug endpoints should be enabled.
// Debug endpoints include /debug/pprof/*, /debug/vars, /debug/config,
// /debug/routes, /debug/cache, /debug/db, and /debug/scheduler. Gated on the
// independent debug flag (per AI.md PART 6), never on the app mode — so
// Production+Debug is a reachable state.
func ShouldShowDebugEndpoints() bool {
	return IsDebugEnabled()
}

// ShouldEnableProfiling returns true if profiling endpoints should be enabled.
// Gated on the independent debug flag, not the app mode — see
// ShouldShowDebugEndpoints.
func ShouldEnableProfiling() bool {
	return IsDebugEnabled()
}

// String returns the stable display name for an application mode.
func (appMode AppMode) String() string {
	switch appMode {
	case AppModeDevelopment:
		return "development"
	case AppModeDebug:
		return "debug"
	default:
		return "production"
	}
}

// ValidateAppMode checks that the enum contains a supported value.
func (appMode AppMode) ValidateAppMode() error {
	switch appMode {
	case AppModeProduction, AppModeDevelopment, AppModeDebug:
		return nil
	default:
		return errors.New("invalid mode")
	}
}
