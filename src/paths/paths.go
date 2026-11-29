package paths

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode"
)

const (
	// Organization name for directory structure
	OrgName = "apimgr"
	// InternalName is the stable on-disk name from IDEA.md.
	InternalName = defaultProjectName
)

// CreateTempDir creates an owner-only temporary directory in the project's
// OS temp namespace.
func CreateTempDir() (string, error) {
	base := filepath.Join(os.TempDir(), OrgName)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", fmt.Errorf("create project temp namespace: %w", err)
	}
	if err := os.Chmod(base, 0o700); err != nil {
		return "", fmt.Errorf("secure project temp namespace: %w", err)
	}
	dir, err := os.MkdirTemp(base, InternalName+"-")
	if err != nil {
		return "", fmt.Errorf("create project temp directory: %w", err)
	}
	return dir, nil
}

// goosFunc returns the OS target for every Get*Dir branch below, held in a
// package-level variable (defaulting to runtime.GOOS) so tests can force
// each Windows/Darwin/BSD/Linux branch on a single CI platform — those
// branches are otherwise unreachable when compiled and tested on Linux-only
// CI, since runtime.GOOS is fixed at compile time.
var goosFunc = func() string {
	return runtime.GOOS
}

// isBSD reports whether the current goosFunc() target is one of the BSD
// family targets this project builds for (freebsd/openbsd/netbsd/dragonfly).
// Per AI.md PART 4, BSD has its own privileged path set distinct from Linux.
func isBSD() bool {
	switch goosFunc() {
	case "freebsd", "openbsd", "netbsd", "dragonfly":
		return true
	default:
		return false
	}
}

// GetDefaultDirs returns OS-specific default directories based on privileges
// Uses {org}/{name} structure: /etc/apimgr/airports/, ~/.config/apimgr/airports/
// Per AI.md PART 4, Docker/container paths (/config, /data) take priority
// over the host-OS privileged/user split whenever running inside a container.
func GetDefaultDirs(projectName string) (configDir, dataDir, logsDir string) {
	if IsRunningInContainer() {
		configDir = filepath.Join("/config", projectName)
		dataDir = filepath.Join("/data", projectName)
		logsDir = filepath.Join("/data", "log", projectName)
		return configDir, dataDir, logsDir
	}

	if startedElevated {
		// Running with elevated privileges - use system directories with org/name structure
		switch {
		case goosFunc() == "windows":
			programData := os.Getenv("ProgramData")
			if programData == "" {
				programData = "C:\\ProgramData"
			}
			configDir = filepath.Join(programData, OrgName, projectName)
			dataDir = filepath.Join(programData, OrgName, projectName, "data")
			logsDir = filepath.Join(programData, OrgName, projectName, "logs")
		case goosFunc() == "darwin":
			configDir = filepath.Join("/Library/Application Support", OrgName, projectName)
			dataDir = filepath.Join("/Library/Application Support", OrgName, projectName, "data")
			logsDir = filepath.Join("/Library/Logs", OrgName, projectName)
		case isBSD():
			configDir = filepath.Join("/usr/local/etc", OrgName, projectName)
			dataDir = filepath.Join("/var/db", OrgName, projectName)
			logsDir = filepath.Join("/var/log", OrgName, projectName)
		default: // Linux
			configDir = filepath.Join("/etc", OrgName, projectName)
			dataDir = filepath.Join("/var/lib", OrgName, projectName)
			logsDir = filepath.Join("/var/log", OrgName, projectName)
		}
	} else {
		// Running as regular user - use user directories with org/name structure
		var homeDir string
		currentUser, err := user.Current()
		if err == nil {
			homeDir = currentUser.HomeDir
		} else {
			homeDir = os.Getenv("HOME")
			if homeDir == "" {
				homeDir = os.Getenv("USERPROFILE") // Windows fallback
			}
		}

		switch goosFunc() {
		case "windows":
			appData := os.Getenv("APPDATA")
			if appData == "" {
				appData = filepath.Join(homeDir, "AppData", "Roaming")
			}
			localAppData := os.Getenv("LOCALAPPDATA")
			if localAppData == "" {
				localAppData = filepath.Join(homeDir, "AppData", "Local")
			}
			configDir = filepath.Join(appData, OrgName, projectName)
			dataDir = filepath.Join(localAppData, OrgName, projectName)
			logsDir = filepath.Join(localAppData, OrgName, projectName, "logs")
		case "darwin": // macOS
			configDir = filepath.Join(homeDir, "Library", "Application Support", OrgName, projectName)
			dataDir = filepath.Join(homeDir, "Library", "Application Support", OrgName, projectName)
			logsDir = filepath.Join(homeDir, "Library", "Logs", OrgName, projectName)
		default: // Linux, BSD
			// Follow XDG Base Directory specification with org/name structure
			xdgConfig := os.Getenv("XDG_CONFIG_HOME")
			if xdgConfig == "" {
				xdgConfig = filepath.Join(homeDir, ".config")
			}
			xdgData := os.Getenv("XDG_DATA_HOME")
			if xdgData == "" {
				xdgData = filepath.Join(homeDir, ".local", "share")
			}

			configDir = filepath.Join(xdgConfig, OrgName, projectName)
			dataDir = filepath.Join(xdgData, OrgName, projectName)
			logsDir = filepath.Join(homeDir, ".local", "log", OrgName, projectName)
		}
	}

	return configDir, dataDir, logsDir
}

// EnsureDir creates a directory if it doesn't exist.
// Uses 0700 per AI.md PART 23/31 (config/data/log dirs are owner-only).
func EnsureDir(path string) error {
	permission := os.FileMode(0o700)
	if startedElevated {
		permission = 0o755
	}
	_, statErr := os.Stat(path)
	if err := os.MkdirAll(path, permission); err != nil {
		return err
	}
	if err := enforcePrivateACL(path); err != nil {
		return err
	}
	if err := os.Chmod(path, permission); err != nil {
		return err
	}
	testFile, err := os.CreateTemp(path, ".airports-write-test-")
	if err != nil {
		return fmt.Errorf("directory %s is not writable: %w", path, err)
	}
	testName := testFile.Name()
	if err := testFile.Chmod(0o600); err != nil {
		_ = testFile.Close()
		_ = os.Remove(testName)
		return err
	}
	if err := testFile.Close(); err != nil {
		_ = os.Remove(testName)
		return err
	}
	if err := os.Remove(testName); err != nil {
		return err
	}
	if os.IsNotExist(statErr) {
		log.Printf("Created directory: %s", path)
	}
	return nil
}

// SafeDirPath validates a filesystem path while preserving absolute paths.
func SafeDirPath(input string) (string, error) {
	if input == "" {
		return "", errors.New("empty path")
	}
	for _, character := range input {
		if unicode.IsControl(character) {
			return "", errors.New("invalid path characters")
		}
	}
	for _, segment := range strings.Split(filepath.ToSlash(input), "/") {
		if segment == ".." {
			return "", errors.New("path traversal")
		}
	}
	return filepath.Clean(input), nil
}

// EnsureDirs creates all required directories
func EnsureDirs(configDir, dataDir, logsDir string) error {
	if err := EnsureDir(configDir); err != nil {
		return err
	}
	if err := EnsureDir(dataDir); err != nil {
		return err
	}
	if err := EnsureDir(logsDir); err != nil {
		return err
	}
	return nil
}

// IsRunningInContainer checks if running inside this project's own runtime
// container. A generic container signal (/.dockerenv, /run/.containerenv)
// alone is not enough — the casjaysdev/go:latest build/test toolchain image
// also runs tini as PID 1 and would false-positive. Per docker-rules.md the
// app's own runtime container always mounts exactly /config and /data, so
// isAppRuntimeContainer() requires both as a second, more specific signal.
func IsRunningInContainer() bool {
	return isRunningInContainerFunc()
}

// isRunningInContainerFunc is the real detection logic behind
// IsRunningInContainer, held in a package-level variable so tests can
// override it to exercise every Get*Dir helper's container-path branch.
var isRunningInContainerFunc = func() bool {
	return isApplicationContainer(isSystemServiceManager(), isGenericContainer(), isAppRuntimeContainer())
}

func isApplicationContainer(systemManager, genericContainer, appBinary bool) bool {
	return !systemManager && genericContainer && appBinary
}

// isSystemServiceManager keeps a full-init system container on host defaults.
func isSystemServiceManager() bool {
	parentPID := os.Getppid()
	return hasSystemServiceManager(
		os.Getenv("INVOCATION_ID"),
		os.Getenv("RC_SVCNAME"),
		parentPID,
		pathExists("/run/systemd/system"),
		pathExists("/run/openrc"),
		isSystemContainer(),
	)
}

func hasSystemServiceManager(invocationID, openRCService string, parentPID int, systemdInit, openRCInit, systemContainer bool) bool {
	return invocationID != "" || openRCService != "" || ((parentPID == 1 || systemContainer) && (systemdInit || openRCInit))
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// isGenericContainer checks the container markers from AI.md PART 8.
func isGenericContainer() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv", "/dev/lxc"} {
		if pathExists(marker) {
			return true
		}
	}
	if hasContainerEnvironment(os.Getenv("container"), os.Getenv("KUBERNETES_SERVICE_HOST")) {
		return true
	}
	switch getParentProcessName() {
	case "tini", "dumb-init", "s6-svscan", "runsv", "runsvdir", "catatonit", "airports":
		return true
	}
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		content := strings.ToLower(string(data))
		for _, marker := range []string{"docker", "kubepods", "lxc"} {
			if strings.Contains(content, marker) {
				return true
			}
		}
	}
	return false
}

func hasContainerEnvironment(container, kubernetesServiceHost string) bool {
	return container != "" || kubernetesServiceHost != ""
}

func isSystemContainer() bool {
	if pathExists("/dev/lxc") {
		return true
	}
	switch os.Getenv("container") {
	case "lxc", "systemd-nspawn":
		return true
	default:
		return false
	}
}

func getParentProcessName() string {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(os.Getppid()), "comm"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// appBinaryPath is where docker/Dockerfile installs the built server binary
// in this project's own runtime image (project-rules.md, Binary row). The
// generic casjaysdev/go:latest build/test toolchain image mounts the source
// tree read/write but never installs a binary here, which is what makes this
// check specific to our own image rather than any tini-based container.
const appBinaryPath = "/usr/local/bin/airports"

// isAppRuntimeContainer reports whether this application is installed in the
// detected container. The toolchain image may have container markers but does
// not install this project's server binary, so it keeps host defaults in tests.
func isAppRuntimeContainer() bool {
	info, err := os.Stat(appBinaryPath)
	if err != nil || info.IsDir() {
		return false
	}
	return true
}

// currentHomeDir resolves the invoking user's home directory, falling back
// from os/user to HOME/USERPROFILE env vars.
func currentHomeDir() string {
	currentUser, err := user.Current()
	if err == nil {
		return currentUser.HomeDir
	}
	homeDir := os.Getenv("HOME")
	if homeDir == "" {
		homeDir = os.Getenv("USERPROFILE")
	}
	return homeDir
}

// isRootOrAdmin reports whether the process is running with elevated
// privileges, matching the check used in GetDefaultDirs.
func isRootOrAdmin() bool {
	return isRootOrAdminFunc()
}

// isRootOrAdminFunc is the real privilege-check logic behind isRootOrAdmin,
// held in a package-level variable so tests can force the unprivileged
// branch of every Get*Dir helper without needing a real non-root process.
var isRootOrAdminFunc = func() bool {
	if goosFunc() == "windows" {
		return os.Getenv("USERDOMAIN") == os.Getenv("COMPUTERNAME")
	}
	return os.Geteuid() == 0
}

var startedElevated = isRootOrAdmin()

// SetStartedElevated records the startup privilege state before privilege drop.
func SetStartedElevated(elevated bool) {
	startedElevated = elevated
}

const defaultProjectName = "airports"

// GetCacheDir returns the OS/privilege-appropriate cache directory per
// AI.md PART 4. Container paths take priority, matching GetDefaultDirs.
func GetCacheDir(projectName string) string {
	if IsRunningInContainer() {
		return filepath.Join("/data", projectName, "cache")
	}

	isRoot := startedElevated

	switch {
	case goosFunc() == "windows":
		if isRoot {
			programData := os.Getenv("ProgramData")
			if programData == "" {
				programData = "C:\\ProgramData"
			}
			return filepath.Join(programData, OrgName, projectName, "cache")
		}
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(currentHomeDir(), "AppData", "Local")
		}
		return filepath.Join(localAppData, OrgName, projectName, "cache")
	case goosFunc() == "darwin":
		if isRoot {
			return filepath.Join("/Library/Caches", OrgName, projectName)
		}
		return filepath.Join(currentHomeDir(), "Library", "Caches", OrgName, projectName)
	case isBSD(), goosFunc() == "linux":
		if isRoot {
			return filepath.Join("/var/cache", OrgName, projectName)
		}
		xdgCache := os.Getenv("XDG_CACHE_HOME")
		if xdgCache == "" {
			xdgCache = filepath.Join(currentHomeDir(), ".cache")
		}
		return filepath.Join(xdgCache, OrgName, projectName)
	default:
		return filepath.Join("/var/cache", OrgName, projectName)
	}
}

// GetPIDFile returns the OS/privilege-appropriate PID file path per AI.md
// PART 4.
func GetPIDFile(projectName string) string {
	if IsRunningInContainer() {
		return filepath.Join("/data", projectName, projectName+".pid")
	}

	isRoot := startedElevated

	switch {
	case goosFunc() == "windows":
		// Windows services are tracked by the Service Control Manager, not a
		// PID file, but a fallback location is still provided for tooling
		// that expects one.
		if isRoot {
			programData := os.Getenv("ProgramData")
			if programData == "" {
				programData = "C:\\ProgramData"
			}
			return filepath.Join(programData, OrgName, projectName, projectName+".pid")
		}
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(currentHomeDir(), "AppData", "Local")
		}
		return filepath.Join(localAppData, OrgName, projectName, projectName+".pid")
	case goosFunc() == "darwin":
		if isRoot {
			return filepath.Join("/var/run", OrgName, projectName+".pid")
		}
		return filepath.Join(currentHomeDir(), "Library", "Application Support", OrgName, projectName, projectName+".pid")
	case isBSD(), goosFunc() == "linux":
		if isRoot {
			return filepath.Join("/var/run", OrgName, projectName+".pid")
		}
		xdgData := os.Getenv("XDG_DATA_HOME")
		if xdgData == "" {
			xdgData = filepath.Join(currentHomeDir(), ".local", "share")
		}
		return filepath.Join(xdgData, OrgName, projectName, projectName+".pid")
	default:
		return filepath.Join("/var/run", OrgName, projectName+".pid")
	}
}

// GetBackupDir resolves --backup, BACKUP_DIR, and the system or user default.
func GetBackupDir(flagValue, dataDir string) string {
	if flagValue != "" {
		return flagValue
	}
	if envValue := os.Getenv("BACKUP_DIR"); envValue != "" {
		return envValue
	}
	if IsRunningInContainer() {
		return filepath.Join("/data", "backups", defaultProjectName)
	}
	if isWritableFunc(systemBackupDir()) {
		return systemBackupDir()
	}
	if startedElevated {
		return filepath.Join(dataDir, "backup")
	}
	return userBackupDir()
}

func systemBackupDir() string {
	switch goosFunc() {
	case "darwin":
		return filepath.Join("/Library/Backups", OrgName, defaultProjectName)
	case "windows":
		programData := os.Getenv("ProgramData")
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return filepath.Join(programData, "Backups", OrgName, defaultProjectName)
	case "freebsd", "openbsd", "netbsd", "dragonfly":
		return filepath.Join("/var/backups", OrgName, defaultProjectName)
	default:
		return filepath.Join("/mnt/Backups", OrgName, defaultProjectName)
	}
}

func userBackupDir() string {
	home := currentHomeDir()
	switch goosFunc() {
	case "darwin":
		return filepath.Join(home, "Library", "Backups", OrgName, defaultProjectName)
	case "windows":
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(localAppData, "Backups", OrgName, defaultProjectName)
	default:
		xdgData := os.Getenv("XDG_DATA_HOME")
		if xdgData == "" {
			xdgData = filepath.Join(home, ".local", "share")
		}
		return filepath.Join(xdgData, "Backups", OrgName, defaultProjectName)
	}
}

func isWritable(path string) bool {
	parent := filepath.Dir(path)
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() {
		return false
	}
	testFile, err := os.CreateTemp(parent, ".airports-write-test-*")
	if err != nil {
		return false
	}
	name := testFile.Name()
	if err := testFile.Close(); err != nil {
		_ = os.Remove(name)
		return false
	}
	return os.Remove(name) == nil
}

var isWritableFunc = isWritable

// GetSSLDir returns the OS/privilege-appropriate SSL certificate directory
// per AI.md PART 4 (contains letsencrypt/ and local/ subdirectories).
// Container paths take priority, matching GetDefaultDirs.
func GetSSLDir(projectName string) string {
	if IsRunningInContainer() {
		return filepath.Join("/config", projectName, "ssl")
	}

	isRoot := startedElevated

	switch {
	case goosFunc() == "windows":
		if isRoot {
			programData := os.Getenv("ProgramData")
			if programData == "" {
				programData = "C:\\ProgramData"
			}
			return filepath.Join(programData, OrgName, projectName, "ssl")
		}
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(currentHomeDir(), "AppData", "Roaming")
		}
		return filepath.Join(appData, OrgName, projectName, "ssl")
	case goosFunc() == "darwin":
		if isRoot {
			return filepath.Join("/Library/Application Support", OrgName, projectName, "ssl")
		}
		return filepath.Join(currentHomeDir(), "Library", "Application Support", OrgName, projectName, "ssl")
	case isBSD():
		if isRoot {
			return filepath.Join("/usr/local/etc", OrgName, projectName, "ssl")
		}
		xdgConfig := os.Getenv("XDG_CONFIG_HOME")
		if xdgConfig == "" {
			xdgConfig = filepath.Join(currentHomeDir(), ".config")
		}
		return filepath.Join(xdgConfig, OrgName, projectName, "ssl")
	case goosFunc() == "linux":
		if isRoot {
			return filepath.Join("/etc", OrgName, projectName, "ssl")
		}
		xdgConfig := os.Getenv("XDG_CONFIG_HOME")
		if xdgConfig == "" {
			xdgConfig = filepath.Join(currentHomeDir(), ".config")
		}
		return filepath.Join(xdgConfig, OrgName, projectName, "ssl")
	default:
		return filepath.Join("/etc", OrgName, projectName, "ssl")
	}
}

// GetSecurityDir returns the OS/privilege-appropriate directory for
// downloaded security databases (geoip/, blocklists/, cve/, trivy/) per
// AI.md PART 4. Container paths take priority, matching GetDefaultDirs.
// Note: on Darwin the security dir lives under an explicit "data"
// subdirectory even in the user (non-privileged) case, unlike the rest of
// the Darwin user paths where data and config directories coincide.
func GetSecurityDir(projectName string) string {
	if IsRunningInContainer() {
		return filepath.Join("/data", projectName, "security")
	}

	isRoot := startedElevated

	switch {
	case goosFunc() == "windows":
		if isRoot {
			programData := os.Getenv("ProgramData")
			if programData == "" {
				programData = "C:\\ProgramData"
			}
			return filepath.Join(programData, OrgName, projectName, "data", "security")
		}
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(currentHomeDir(), "AppData", "Local")
		}
		return filepath.Join(localAppData, OrgName, projectName, "security")
	case goosFunc() == "darwin":
		if isRoot {
			return filepath.Join("/Library/Application Support", OrgName, projectName, "data", "security")
		}
		return filepath.Join(currentHomeDir(), "Library", "Application Support", OrgName, projectName, "data", "security")
	case isBSD():
		if isRoot {
			return filepath.Join("/var/db", OrgName, projectName, "security")
		}
		xdgData := os.Getenv("XDG_DATA_HOME")
		if xdgData == "" {
			xdgData = filepath.Join(currentHomeDir(), ".local", "share")
		}
		return filepath.Join(xdgData, OrgName, projectName, "security")
	case goosFunc() == "linux":
		if isRoot {
			return filepath.Join("/var/lib", OrgName, projectName, "security")
		}
		xdgData := os.Getenv("XDG_DATA_HOME")
		if xdgData == "" {
			xdgData = filepath.Join(currentHomeDir(), ".local", "share")
		}
		return filepath.Join(xdgData, OrgName, projectName, "security")
	default:
		return filepath.Join("/var/lib", OrgName, projectName, "security")
	}
}

// GetTorDir returns the OS/privilege-appropriate directory for the
// dedicated Tor process this project's binary owns and manages (torrc,
// runtime data, and the hidden service's persistent ed25519 key) per
// AI.md PART 31 "TOR HIDDEN SERVICE". Container paths take priority,
// matching GetDefaultDirs.
func GetTorDir(projectName string) string {
	if IsRunningInContainer() {
		return filepath.Join("/data", projectName, "tor")
	}

	isRoot := startedElevated

	switch {
	case goosFunc() == "windows":
		if isRoot {
			programData := os.Getenv("ProgramData")
			if programData == "" {
				programData = "C:\\ProgramData"
			}
			return filepath.Join(programData, OrgName, projectName, "data", "tor")
		}
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(currentHomeDir(), "AppData", "Local")
		}
		return filepath.Join(localAppData, OrgName, projectName, "tor")
	case goosFunc() == "darwin":
		if isRoot {
			return filepath.Join("/Library/Application Support", OrgName, projectName, "data", "tor")
		}
		return filepath.Join(currentHomeDir(), "Library", "Application Support", OrgName, projectName, "data", "tor")
	case isBSD():
		if isRoot {
			return filepath.Join("/var/db", OrgName, projectName, "tor")
		}
		xdgData := os.Getenv("XDG_DATA_HOME")
		if xdgData == "" {
			xdgData = filepath.Join(currentHomeDir(), ".local", "share")
		}
		return filepath.Join(xdgData, OrgName, projectName, "tor")
	case goosFunc() == "linux":
		if isRoot {
			return filepath.Join("/var/lib", OrgName, projectName, "tor")
		}
		xdgData := os.Getenv("XDG_DATA_HOME")
		if xdgData == "" {
			xdgData = filepath.Join(currentHomeDir(), ".local", "share")
		}
		return filepath.Join(xdgData, OrgName, projectName, "tor")
	default:
		return filepath.Join("/var/lib", OrgName, projectName, "tor")
	}
}

// GetSQLiteDBPath returns the OS/privilege-appropriate directory containing
// the SQLite database file per AI.md PART 4. The database file itself is
// always named "server.db" per docker-rules.md. Container paths take
// priority and, uniquely, omit the project name segment — the container's
// SQLite path is the fixed "/data/db/sqlite/" regardless of project.
func GetSQLiteDBPath(projectName string) string {
	if IsRunningInContainer() {
		return filepath.Join("/data", "db", "sqlite")
	}

	isRoot := startedElevated

	switch {
	case goosFunc() == "windows":
		if isRoot {
			programData := os.Getenv("ProgramData")
			if programData == "" {
				programData = "C:\\ProgramData"
			}
			return filepath.Join(programData, OrgName, projectName, "db")
		}
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(currentHomeDir(), "AppData", "Local")
		}
		return filepath.Join(localAppData, OrgName, projectName, "db")
	case goosFunc() == "darwin":
		if isRoot {
			return filepath.Join("/Library/Application Support", OrgName, projectName, "db")
		}
		return filepath.Join(currentHomeDir(), "Library", "Application Support", OrgName, projectName, "db")
	case isBSD():
		if isRoot {
			return filepath.Join("/var/db", OrgName, projectName, "db")
		}
		xdgData := os.Getenv("XDG_DATA_HOME")
		if xdgData == "" {
			xdgData = filepath.Join(currentHomeDir(), ".local", "share")
		}
		return filepath.Join(xdgData, OrgName, projectName, "db")
	case goosFunc() == "linux":
		if isRoot {
			return filepath.Join("/var/lib", OrgName, projectName, "db")
		}
		xdgData := os.Getenv("XDG_DATA_HOME")
		if xdgData == "" {
			xdgData = filepath.Join(currentHomeDir(), ".local", "share")
		}
		return filepath.Join(xdgData, OrgName, projectName, "db")
	default:
		return filepath.Join("/var/lib", OrgName, projectName, "db")
	}
}
