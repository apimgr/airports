package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	ossignal "os/signal"
	"os/user"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // embed the IANA timezone database for TZ / scheduler.timezone (alpine ships no zoneinfo)

	"github.com/go-chi/chi/v5"
	"golang.org/x/mod/semver"
	"golang.org/x/term"

	"github.com/apimgr/airports/src/airports"
	"github.com/apimgr/airports/src/backup"
	"github.com/apimgr/airports/src/common/datasource"
	"github.com/apimgr/airports/src/common/display"
	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/common/terminal"
	urlvars "github.com/apimgr/airports/src/common/urlvars"
	commonversion "github.com/apimgr/airports/src/common/version"
	"github.com/apimgr/airports/src/config"
	airportdata "github.com/apimgr/airports/src/data"
	"github.com/apimgr/airports/src/db"
	"github.com/apimgr/airports/src/geoip"
	"github.com/apimgr/airports/src/i2p"
	"github.com/apimgr/airports/src/logging"
	"github.com/apimgr/airports/src/mode"
	"github.com/apimgr/airports/src/notify"
	"github.com/apimgr/airports/src/paths"
	"github.com/apimgr/airports/src/scheduler"
	compliancerequirements "github.com/apimgr/airports/src/security/compliance"
	"github.com/apimgr/airports/src/security/cve"
	"github.com/apimgr/airports/src/security/pgp"
	"github.com/apimgr/airports/src/security/trivy"
	"github.com/apimgr/airports/src/server"
	appbanner "github.com/apimgr/airports/src/server/banner"
	"github.com/apimgr/airports/src/shellcompl"
	appsignal "github.com/apimgr/airports/src/signal"
	"github.com/apimgr/airports/src/ssl"
	"github.com/apimgr/airports/src/svcmgr"
	"github.com/apimgr/airports/src/tor"
)

var (
	// Injected at build time via ldflags
	Version  = "devel"
	CommitID = "N/A"
	// BuildDate is derived from BuildEpoch in init(); "N/A" when BuildEpoch is unset
	BuildDate = "N/A"
	// BuildEpoch is the Unix build timestamp (seconds, UTC) set via -ldflags; "0" when unset
	BuildEpoch   = "0"
	OfficialSite = ""

	// Project info
	ProjectName = "airports"
	ProjectOrg  = "apimgr"

	// serverShellCommands and serverShellFlags feed shellcompl's generators
	// (PART 32 "Shell Completions") so completion scripts stay in sync with
	// the flags/subcommands actually implemented below.
	serverShellCommands = []string{"update", "service", "maintenance", "shell", "email", "tor", "scheduler"}
	serverShellFlags    = []string{
		"--help", "-h", "--version", "-v", "--status", "--mode", "--port", "--address",
		"--config", "--data", "--cache", "--log", "--pid", "--baseurl", "--daemon",
		"--debug", "--color", "--lang", "--backup", "--i2p",
		"--service", "--maintenance", "--update", "--shell",
	}

	// backupDirOverride holds the value of --backup {backup_dir} (PART 8/21:
	// --backup SETS the backup directory, it does not run a backup). Consulted
	// by resolveBackupDir() alongside BACKUP_DIR and the OS-standard default.
	backupDirOverride = ""
	backupDataDir     = ""
	resolvedBackupDir = ""
)

var diskLowState = struct {
	sync.Mutex
	volumes map[string]time.Time
}{volumes: make(map[string]time.Time)}

var databaseErrorState = struct {
	sync.Mutex
	failures         int
	since            time.Time
	lastNotification time.Time
}{}

var (
	errRestartForUpdate  = errors.New("staged update applied; restart required")
	updateRestartRequest = make(chan struct{}, 1)
	updateLogsDir        = ""
)

// buildEpoch parses the embedded BuildEpoch ldflag; 0 when unset or invalid.
// Passed to the updater's release-freshness check so a rolling channel tag
// can be compared against this binary's own build time.
func buildEpoch() int64 {
	return commonversion.ParseBuildEpoch(BuildEpoch)
}

// init derives BuildDate (RFC 3339 UTC) from the embedded BuildEpoch.
func init() {
	BuildDate = commonversion.BuildDateFromEpoch(BuildEpoch, BuildDate)
}

type runConfig struct {
	Port, Address, ConfigDir, DataDir, CacheDir, LogDir, PIDFile, BaseURL, Mode, BinaryName string
	Debug, DebugFlagSet, Daemon, EnableI2P, I2PFlagSet, Maintenance                         bool
	Color, Lang                                                                             string
	ColorSet                                                                                bool
	Version, CommitID, BuildEpoch, OfficialSite                                             string
	Listener                                                                                net.Listener
	Ready                                                                                   chan<- struct{}
	// skipPrivilegeDropForTest isolates lifecycle tests from process-wide UID/GID changes.
	skipPrivilegeDropForTest bool
}

type acceptReadyListener struct {
	net.Listener
	ready chan struct{}
	once  sync.Once
}

func (listener *acceptReadyListener) Accept() (net.Conn, error) {
	listener.once.Do(func() { close(listener.ready) })
	return listener.Listener.Accept()
}

func waitForStartupAddress(readAddress func() string) string {
	deadline := time.Now().Add(5 * time.Second)
	for {
		if address := strings.TrimSpace(readAddress()); address != "" {
			return address
		}
		if time.Now().After(deadline) {
			return ""
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func formatStartupDatetime(value time.Time) string {
	return value.Format("January 2, 2006 at 15:04:05 MST")
}

// ExitError carries the process status for a command that completed without
// starting the long-running server.
type ExitError struct{ Code int }

func (err ExitError) Error() string { return fmt.Sprintf("command exited with status %d", err.Code) }

// Run dispatches parsed CLI commands or runs the server with the supplied
// runtime configuration and cancellation context.
func Run(ctx context.Context, cfg config.ServerConfig) error {
	paths.SetStartedElevated(svcmgr.IsElevated())
	launch := cfg.Launch
	if launch.BinaryName == "" {
		launch.BinaryName = ProjectName
	}
	Version = firstNonEmpty(cfg.Version, Version)
	CommitID = firstNonEmpty(cfg.CommitID, CommitID)
	BuildEpoch = firstNonEmpty(cfg.BuildEpoch, BuildEpoch)
	BuildDate = commonversion.BuildDateFromEpoch(BuildEpoch, BuildDate)
	OfficialSite = firstNonEmpty(cfg.OfficialSite, OfficialSite)
	if launch.ShowHelp {
		printHelp(launch.BinaryName)
		return nil
	}
	if launch.ShowVersion {
		fmt.Println((commonversion.BuildInfo{Version: Version, CommitID: CommitID, BuildDate: BuildDate}).Format(launch.BinaryName))
		return nil
	}
	if launch.ShowStatus {
		return ExitError{Code: checkStatus()}
	}
	if launch.ShellFound {
		return ExitError{Code: shellcompl.HandleShellCompletion(os.Stdout, os.Stderr, launch.ShellAction, launch.ShellName, launch.BinaryName, serverShellCommands, serverShellFlags)}
	}
	if launch.ServiceFound && launch.ServiceAction == "help" {
		printServiceHelp()
		return nil
	}
	if launch.MaintenanceCommandFound && launch.MaintenanceAction == "help" {
		printMaintenanceHelp(launch.BinaryName)
		return nil
	}
	if launch.UpdateFound && launch.UpdateAction == "help" {
		printUpdateHelp(launch.BinaryName)
		return nil
	}
	backupDirOverride = launch.BackupDir
	_, defaultDataDir, defaultLogsDir := paths.GetDefaultDirs(ProjectName)
	backupDataDir = firstNonEmpty(launch.DataDir, os.Getenv("DATA_DIR"), defaultDataDir)
	updateLogsDir = firstNonEmpty(launch.LogDir, os.Getenv("LOG_DIR"), defaultLogsDir)
	if launch.ServiceFound {
		return handleServiceCommand(launch.ServiceAction)
	}
	if launch.MaintenanceCommandFound {
		switch launch.MaintenanceAction {
		case "backup":
			if launch.MaintenanceTarget == "test" || strings.HasPrefix(launch.MaintenanceTarget, "test ") {
				file := strings.TrimSpace(strings.TrimPrefix(launch.MaintenanceTarget, "test"))
				return testBackup(file, true)
			}
			return createBackup(launch.MaintenanceTarget, true, launch.BackupIncludeSSL, launch.BackupIncludeData)
		case "restore":
			return restoreBackup(launch.MaintenanceTarget, true)
		case "update":
			return checkAndUpdate()
		case "setup":
			return runMaintenanceSetup(launch.ConfigDir)
		case "compliance":
			if launch.MaintenanceTarget != "report" {
				return config.UsageError{Err: fmt.Errorf("invalid --maintenance compliance target %q (expected report)", launch.MaintenanceTarget)}
			}
			return runComplianceReport(launch.ConfigDir, launch.LogDir)
		case "mode":
			if launch.MaintenanceTarget == "" {
				return config.UsageError{Err: errors.New("missing target for --maintenance mode (expected production, development, or debug)")}
			}
			if _, err := mode.ParseAppMode(launch.MaintenanceTarget); err != nil {
				return config.UsageError{Err: fmt.Errorf("invalid --maintenance mode target %q: %w", launch.MaintenanceTarget, err)}
			}
			return runMaintenanceMode(launch.ConfigDir, launch.MaintenanceTarget)
		case "security":
			return runMaintenanceSecurity(launch.ConfigDir, launch.MaintenanceTarget)
		case "pgp":
			return runMaintenancePGP(launch.ConfigDir, launch.LogDir, launch.MaintenanceTarget)
		case "secret":
			return runMaintenanceSecret(launch.ConfigDir, launch.LogDir, launch.MaintenanceTarget)
		case "token":
			return runMaintenanceToken(launch.ConfigDir, launch.LogDir, launch.MaintenanceTarget)
		case "scheduler":
			return runMaintenanceScheduler(launch.ConfigDir, launch.DataDir, launch.LogDir, launch.MaintenanceTarget)
		case "data":
			return runMaintenanceData(launch.ConfigDir, launch.LogDir, launch.MaintenanceTarget)
		}
	}
	if launch.UpdateFound {
		switch launch.UpdateAction {
		case "check":
			return checkForUpdate()
		case "branch":
			return setUpdateBranch(launch.UpdateBranch)
		case "yes":
			return checkAndUpdate()
		default:
			return fmt.Errorf("invalid --update value %q (expected check, yes, or branch {stable|beta|devel})", launch.UpdateAction)
		}
	}
	if launch.SchedulerFound {
		return ExitError{Code: handleSchedulerCLI(launch.SchedulerAction, launch.SchedulerTaskID)}
	}
	if launch.EmailFound {
		return ExitError{Code: handleEmailCLI(launch.EmailAction, launch.EmailAddress, launch.EmailDryRun, launch.EmailParseError)}
	}
	if launch.TorFound {
		return ExitError{Code: handleTorCLI(launch.TorAction, launch.TorSubAction, launch.TorArgument)}
	}
	err := run(ctx, runConfig{
		Port: launch.Port, Address: launch.Address, ConfigDir: launch.ConfigDir, DataDir: launch.DataDir,
		CacheDir: launch.CacheDir, LogDir: launch.LogDir, PIDFile: launch.PIDFile, BaseURL: launch.BaseURL,
		Mode: launch.Mode, BinaryName: launch.BinaryName,
		Debug: launch.Debug, DebugFlagSet: launch.DebugFlagSet, Color: launch.Color, ColorSet: launch.ColorSet, Lang: launch.Lang,
		Maintenance: launch.Maintenance, Daemon: launch.Daemon, EnableI2P: launch.EnableI2P, I2PFlagSet: launch.I2PFlagSet,
		Version: Version, CommitID: CommitID, BuildEpoch: BuildEpoch, OfficialSite: OfficialSite,
	})
	if errors.Is(err, errRestartForUpdate) {
		return ExitError{Code: 75}
	}
	return err
}

// handleSchedulerCLI implements `{project_name} scheduler list|show|run|enable|disable|history`
// per AI.md PART 18 "CLI Commands". It opens server.db directly, registers
// the same 11 built-in tasks (without starting the ticker), and operates on
// persisted state — safe to run alongside an already-running server since
// all reads/writes go through server.db.
func handleSchedulerCLI(action, taskID string) int {
	return handleSchedulerCLIWithDirs(action, taskID, "", "", "")
}

func handleSchedulerCLIWithDirs(action, taskID, configOverride, dataOverride, logsOverride string) int {
	applyTZEnv()

	defaultConfigDir, defaultDataDir, defaultLogsDir := paths.GetDefaultDirs(ProjectName)
	configDir := firstNonEmpty(configOverride, os.Getenv("CONFIG_DIR"), defaultConfigDir)
	dataDir := firstNonEmpty(dataOverride, backupDataDir, os.Getenv("DATA_DIR"), defaultDataDir)
	logsDir := firstNonEmpty(logsOverride, os.Getenv("LOG_DIR"), defaultLogsDir)
	configPath := filepath.Join(configDir, "server.yml")

	cfg, err := config.LoadApplicationConfig(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to load configuration: %v\n", err)
		return 1
	}
	db.SetQueryLoggingEnabled(cfg.Server.Debug.LogQueries)
	cfg.Server.FQDN = resolveFQDN()

	var dbHandle db.Handle
	dbHandle, err = db.OpenStoreWithDataDir(cfg.Server.Database, ProjectName, dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to open database: %v\n", err)
		return 1
	}
	scheduler.SetQueryObserver(db.ObserveQuery)
	defer func() { _ = dbHandle.Close() }()

	if err := scheduler.EnsureSchema(dbHandle); err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to initialize scheduler schema: %v\n", err)
		return 1
	}

	catchUpWindow, parseErr := time.ParseDuration(cfg.Server.Scheduler.CatchUpWindow)
	if parseErr != nil || catchUpWindow <= 0 {
		catchUpWindow = time.Hour
	}
	sched := scheduler.NewSchedulerWithLocation(dbHandle, catchUpWindow, resolveSchedulerLocation(cfg.Server.Scheduler.Timezone))
	sched.SetNodeID(fmt.Sprintf("cli:%d", os.Getpid()))
	blockStore := server.NewBlockStore(cfg.Server.Security.BlockedIPs)
	portInt, _ := strconv.Atoi(cfg.Server.Port)
	torMgr := tor.NewTorManager(ProjectName, portInt, cfg.Server.Tor)
	deps := buildSchedulerDeps(cfg, configDir, dataDir, logsDir, false, dbHandle, nil, blockStore, cfg.Server.Port, torMgr, nil)
	defer func() { _ = deps.logMgr.Close() }()
	sched.SetLogger(func(level, format string, args ...any) {
		if err := deps.logMgr.Server().Write(fmt.Sprintf("%s %s", level, fmt.Sprintf(format, args...))); err != nil {
			_ = deps.logMgr.Error().Write(fmt.Sprintf("ERROR could not write scheduler log event: %v", err))
		}
	})
	registerSchedulerTasks(sched, cfg, deps)

	switch action {
	case "", "list":
		printSchedulerList(sched)
	case "show":
		if taskID == "" {
			fmt.Fprintln(os.Stderr, "Error: scheduler show requires a task id")
			return 1
		}
		st, ok := sched.GetScheduledTaskState(taskID)
		if !ok {
			fmt.Fprintf(os.Stderr, "Error: unknown task %q\n", taskID)
			return 1
		}
		printSchedulerTask(st)
	case "run":
		if taskID == "" {
			fmt.Fprintln(os.Stderr, "Error: scheduler run requires a task id")
			return 1
		}
		if err := sched.RunNow(taskID); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Printf("Task %q executed\n", taskID)
	case "enable":
		if taskID == "" {
			fmt.Fprintln(os.Stderr, "Error: scheduler enable requires a task id")
			return 1
		}
		if err := sched.Enable(taskID); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Printf("Task %q enabled\n", taskID)
	case "disable":
		if taskID == "" {
			fmt.Fprintln(os.Stderr, "Error: scheduler disable requires a task id")
			return 1
		}
		if err := sched.Disable(taskID); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Printf("Task %q disabled\n", taskID)
	case "history":
		if taskID == "" {
			fmt.Fprintln(os.Stderr, "Error: scheduler history requires a task id")
			return 1
		}
		entries, err := sched.History(taskID, 20)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		printSchedulerHistory(taskID, entries)
	default:
		fmt.Fprintf(os.Stderr, "Error: unknown scheduler command %q (expected list, show, run, enable, disable, or history)\n", action)
		return 1
	}
	return 0
}

func runMaintenanceScheduler(configDir, dataDir, logsDir, rawArgs string) error {
	args := strings.Fields(rawArgs)
	if len(args) != 2 || args[0] != "history" || strings.TrimSpace(args[1]) == "" {
		return errors.New("usage: --maintenance scheduler history <task>")
	}
	defaultConfigDir, defaultDataDir, defaultLogsDir := paths.GetDefaultDirs(ProjectName)
	configDir = firstNonEmpty(configDir, os.Getenv("CONFIG_DIR"), defaultConfigDir)
	dataDir = firstNonEmpty(dataDir, os.Getenv("DATA_DIR"), defaultDataDir)
	logsDir = firstNonEmpty(logsDir, os.Getenv("LOG_DIR"), defaultLogsDir)
	cfg, err := config.LoadApplicationConfig(filepath.Join(configDir, "server.yml"))
	if err != nil {
		return fmt.Errorf("load server configuration: %w", err)
	}
	if !svcmgr.IsElevated() {
		provided, err := promptBackupPassword("Operator token (server.token): ")
		if err != nil {
			return err
		}
		if cfg.Server.Token == "" || len(provided) != len(cfg.Server.Token) || subtle.ConstantTimeCompare([]byte(provided), []byte(cfg.Server.Token)) != 1 {
			return errors.New("scheduler maintenance denied: invalid operator token")
		}
	}
	return ExitError{Code: handleSchedulerCLIWithDirs(args[0], args[1], configDir, dataDir, logsDir)}
}

// notifyRecipient resolves the operator notification recipient per AI.md
// PART 17: server.notifications.email.reply_to > server.notifications.
// email.from.email > server.web.security.admin (security.txt contact).
// Returns "" when none are configured, in which case notify.Send correctly
// errors on the empty recipient and the caller should just log a warning.
func notifyRecipient(cfg *config.ApplicationConfig) string {
	return firstNonEmpty(
		cfg.Server.Notifications.Email.ReplyTo,
		cfg.Server.Notifications.Email.From.Email,
		cfg.Web.Security.Admin)
}

// handleEmailCLI implements PART 17 email test and dry-run commands.
func handleEmailCLI(action, address string, dryRun bool, parseErr error) int {
	if parseErr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", parseErr)
		return 1
	}
	if action != "test" {
		fmt.Fprintf(os.Stderr, "Error: unknown email command %q (expected test)\n", action)
		return 1
	}

	defaultConfigDir, _, _ := paths.GetDefaultDirs(ProjectName)
	configDir := firstNonEmpty(os.Getenv("CONFIG_DIR"), defaultConfigDir)
	configPath := filepath.Join(configDir, "server.yml")

	cfg, err := config.LoadApplicationConfig(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to load configuration: %v\n", err)
		return 1
	}

	if dryRun {
		previews, err := notify.PreviewEmailTemplates(configDir, cfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to preview email templates: %v\n", err)
			return 1
		}
		for index, preview := range previews {
			if index > 0 {
				fmt.Println()
			}
			fmt.Printf("Template: %s\nSubject: %s\n\n%s", preview.Name, preview.Subject, preview.Body)
			for _, warning := range preview.Warnings {
				fmt.Fprintf(os.Stderr, "Warning: template %s: %s\n", preview.Name, warning)
			}
		}
		return 0
	}

	recipient := firstNonEmpty(address, cfg.Server.Notifications.Email.ReplyTo)
	if recipient == "" {
		fmt.Fprintln(os.Stderr, "Error: no recipient address given and server.notifications.email.reply_to is empty")
		return 1
	}

	if !notify.CanSend(cfg) {
		fmt.Fprintln(os.Stderr, "Error: email notifications are disabled — no SMTP host configured or notifications not enabled")
		return 1
	}

	subjectTemplate, _, err := notify.LoadEmailTemplate(configDir, "test")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to load test email template: %v\n", err)
		return 1
	}
	variables := notify.GlobalVars(cfg)
	subjectTemplate, _ = notify.TranslateEmailTemplate(configDir, "test", subjectTemplate, "", cfg.Server.I18n.DefaultLanguage, variables)
	subject, _ := notify.Render(subjectTemplate, "", variables)
	subject = notify.TestEmailSubject(subject)
	if err := notify.Send(cfg, configDir, "test", recipient, nil); err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to send test email: %v\n", err)
		return 1
	}
	_, _, logsDir := paths.GetDefaultDirs(ProjectName)
	if err := writeDataAudit(logsDir, toLoggingConfig(cfg.Server.Logging), "notification.email_test_sent", "operator", "template=test"); err != nil {
		log.Printf("Warning: could not audit test email delivery: %v", err)
	}
	fmt.Printf("Test email sent to %s\nTemplate: test\nSubject: %s\n", recipient, subject)
	return 0
}

// errNoRunningTorServer is the exact literal AI.md PART 31 requires for
// tor restart/regenerate/vanity start/vanity apply/import-keys when no
// running server is detected — printed verbatim via the existing
// `fmt.Fprintf(os.Stderr, "Error: %v\n", err)` convention used throughout
// this file, not a paraphrase.
var errNoRunningTorServer = errors.New("no running server detected — start the server first")

// torServerBaseURL resolves the running server's loopback base URL using the
// identical discovery mechanism as --status (PART 31: "identical to how
// --status locates the running server ... no new discovery mechanism is
// introduced"): server.yml's configured port, probed over 127.0.0.1. Returns
// ("", false) when no server answers.
func torServerBaseURL() (string, bool) {
	defaultConfigDir, _, _ := paths.GetDefaultDirs(ProjectName)
	configDir := firstNonEmpty(os.Getenv("CONFIG_DIR"), defaultConfigDir)
	cfg, err := config.LoadApplicationConfig(filepath.Join(configDir, "server.yml"))
	if err != nil || cfg.Server.Port == "" {
		return "", false
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%s", cfg.Server.Port)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(baseURL + "/server/tor/status")
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	return baseURL, true
}

// torControlEnvelope mirrors the canonical {"ok":true,"data":...} /
// {"ok":false,"error","message"} response shape (AI.md PART 14) returned by
// every /server/tor/* handler.
type torControlEnvelope struct {
	OK      bool            `json:"ok"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Message string          `json:"message"`
}

// torControlRequest issues method against {baseURL}{path} (with an optional
// raw body) and decodes the canonical envelope, printing the operator-
// facing error message on failure.
func torControlRequest(method, baseURL, path string, body io.Reader) (torControlEnvelope, error) {
	req, err := http.NewRequest(method, baseURL+path, body)
	if err != nil {
		return torControlEnvelope{}, err
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return torControlEnvelope{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	var env torControlEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return torControlEnvelope{}, fmt.Errorf("failed to decode response: %w", err)
	}
	if !env.OK {
		return env, fmt.Errorf("%s: %s", env.Error, env.Message)
	}
	return env, nil
}

// printTorStatusData prints a decoded tor.TorRuntimeStatus payload in the same
// key/value style as the Tor section of `--status` output (PART 31 "CLI"
// table).
func printTorStatusData(data json.RawMessage) {
	var st struct {
		Enabled      bool   `json:"enabled"`
		Running      bool   `json:"running"`
		OnionAddress string `json:"onion_address"`
		VirtualPort  int    `json:"virtual_port"`
		ServerPort   int    `json:"server_port"`
	}
	_ = json.Unmarshal(data, &st)

	switch {
	case !st.Enabled:
		fmt.Println("Tor: disabled")
	case st.Running:
		fmt.Println("Tor: running")
		if st.OnionAddress != "" {
			fmt.Printf("Address: %s.onion\n", st.OnionAddress)
		}
		if st.VirtualPort != 0 {
			fmt.Printf("Virtual Port: %d\n", st.VirtualPort)
		}
	default:
		fmt.Println("Tor: enabled, not running")
	}
}

// handleTorCLI implements `{project_name} tor status|validate|restart|
// regenerate|vanity start <prefix>|vanity apply|import-keys <path>` per
// AI.md PART 31 "CLI-to-running-server control channel". status/validate
// fall back to on-disk state when no server is running (both are read-only);
// every other action requires a live server and exits 1 with the exact
// literal error text PART 31 specifies when none is detected.
func handleTorCLI(action, subAction, arg string) int {
	baseURL, running := torServerBaseURL()

	switch action {
	case "", "status":
		if running {
			env, err := torControlRequest(http.MethodGet, baseURL, "/server/tor/status", nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				return 1
			}
			printTorStatusData(env.Data)
			return 0
		}
		printTorStatusFromDisk()
		return 0

	case "validate":
		if running {
			if _, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/validate", nil); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Println("Tor configuration is valid")
			return 0
		}
		return validateTorFromDisk()

	case "restart":
		if !running {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errNoRunningTorServer)
			return 1
		}
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/restart", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Println("Tor restarted")
		printTorStatusData(env.Data)
		return 0

	case "regenerate":
		if !running {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errNoRunningTorServer)
			return 1
		}
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/regenerate", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Println("Tor address regenerated")
		printTorStatusData(env.Data)
		return 0

	case "vanity":
		if !running {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errNoRunningTorServer)
			return 1
		}
		switch subAction {
		case "start":
			if arg == "" {
				fmt.Fprintln(os.Stderr, "Error: tor vanity start requires a prefix")
				return 1
			}
			if _, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/vanity/start?prefix="+url.QueryEscape(arg), nil); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Printf("Vanity address search started for prefix %q\n", arg)
			return 0
		case "apply":
			env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/vanity/apply", nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Println("Vanity address applied")
			printTorStatusData(env.Data)
			return 0
		default:
			fmt.Fprintf(os.Stderr, "Error: unknown tor vanity command %q (expected start or apply)\n", subAction)
			return 1
		}

	case "import-keys":
		if !running {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errNoRunningTorServer)
			return 1
		}
		if arg == "" {
			fmt.Fprintln(os.Stderr, "Error: tor import-keys requires a file path")
			return 1
		}
		data, err := os.ReadFile(arg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to read key file: %v\n", err)
			return 1
		}
		env, err := torControlRequest(http.MethodPost, baseURL, "/server/tor/import-keys", bytes.NewReader(data))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Println("Tor keys imported")
		printTorStatusData(env.Data)
		return 0

	default:
		fmt.Fprintf(os.Stderr, "Error: unknown tor command %q (expected status, validate, restart, regenerate, vanity, or import-keys)\n", action)
		return 1
	}
}

// printTorStatusFromDisk implements the `tor status` read-only fallback
// (PART 31: "MAY fall back to reading on-disk state ... when no server is
// running") by reading {data_dir}/tor/site/hostname directly.
func printTorStatusFromDisk() {
	_, dataDir, _ := paths.GetDefaultDirs(ProjectName)
	hostname, err := os.ReadFile(filepath.Join(dataDir, "tor", "site", "hostname"))
	if err != nil {
		fmt.Println("Tor: disabled or not yet initialized")
		return
	}
	fmt.Println("Tor: not running (server stopped)")
	fmt.Printf("Address: %s\n", strings.TrimSpace(string(hostname)))
}

// validateTorFromDisk implements the `tor validate` read-only fallback by
// checking that {config_dir}/tor/torrc exists and is non-empty.
func validateTorFromDisk() int {
	configDir, _, _ := paths.GetDefaultDirs(ProjectName)
	info, err := os.Stat(filepath.Join(configDir, "tor", "torrc"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error: no torrc found — Tor has not been configured")
		return 1
	}
	if info.Size() == 0 {
		fmt.Fprintln(os.Stderr, "Error: torrc is empty")
		return 1
	}
	fmt.Println("Tor configuration is valid")
	return 0
}

func printSchedulerList(sched *scheduler.Scheduler) {
	states := sched.List()
	fmt.Printf("%-20s %-8s %-14s %-20s %-9s\n", "TASK", "ENABLED", "STATUS", "NEXT RUN", "RUNS/FAILS")
	for _, st := range states {
		next := "-"
		if !st.NextRun.IsZero() {
			next = st.NextRun.Format("2006-01-02 15:04:05")
		}
		status := st.LastStatus
		if status == "" {
			status = "never run"
		}
		fmt.Printf("%-20s %-8t %-14s %-20s %d/%d\n", st.ID, st.Enabled, status, next, st.RunCount, st.FailCount)
	}
}

func printSchedulerTask(st scheduler.TaskState) {
	fmt.Printf("Task:        %s\n", st.ID)
	fmt.Printf("Name:        %s\n", st.Name)
	fmt.Printf("Schedule:    %s\n", st.Schedule)
	fmt.Printf("Enabled:     %t\n", st.Enabled)
	if !st.LastRun.IsZero() {
		fmt.Printf("Last run:    %s\n", st.LastRun.Format(time.RFC3339))
	} else {
		fmt.Println("Last run:    never")
	}
	fmt.Printf("Last status: %s\n", st.LastStatus)
	if st.LastError != "" {
		fmt.Printf("Last error:  %s\n", st.LastError)
	}
	if !st.NextRun.IsZero() {
		fmt.Printf("Next run:    %s\n", st.NextRun.Format(time.RFC3339))
	}
	fmt.Printf("Run count:   %d\n", st.RunCount)
	fmt.Printf("Fail count:  %d\n", st.FailCount)
}

func printSchedulerHistory(taskID string, entries []scheduler.HistoryEntry) {
	fmt.Printf("History for %q:\n", taskID)
	if len(entries) == 0 {
		fmt.Println("  (no history)")
		return
	}
	for _, h := range entries {
		line := fmt.Sprintf("  %s  %-7s  %dms", h.RanAt.Format(time.RFC3339), h.Status, h.DurationMS)
		if h.Error != "" {
			line += "  error: " + h.Error
		}
		fmt.Println(line)
	}
}

func run(ctx context.Context, options runConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if options.Listener != nil {
		defer func() {
			if err := options.Listener.Close(); err != nil {
				log.Printf("Warning: could not close retained listener: %v", err)
			}
		}()
	}
	portFlag, addressFlag, configDirFlag, dataDirFlag := options.Port, options.Address, options.ConfigDir, options.DataDir
	cacheDirFlag, logDirFlag, pidFileFlag, baseURLFlag, modeFlag := options.CacheDir, options.LogDir, options.PIDFile, options.BaseURL, options.Mode
	debug, debugFlagSet, color, lang, maintenance := options.Debug, options.DebugFlagSet, options.Color, options.Lang, options.Maintenance
	daemon, enableI2P, i2PFlagSet := options.Daemon, options.EnableI2P, options.I2PFlagSet
	version := firstNonEmpty(options.Version, Version)
	commitID := firstNonEmpty(options.CommitID, CommitID)
	buildEpoch := firstNonEmpty(options.BuildEpoch, BuildEpoch)
	buildDate := commonversion.BuildDateFromEpoch(buildEpoch, BuildDate)
	officialSite := firstNonEmpty(options.OfficialSite, OfficialSite)
	previousSlogLogger := slog.Default()
	defer slog.SetDefault(previousSlogLogger)
	previousLogOutput := log.Writer()
	log.SetOutput(logging.NewSynchronizedWriter(previousLogOutput))
	defer log.SetOutput(previousLogOutput)

	// Apply the TZ env var (AI.md PART 8 "Runtime Variables") as early as
	// possible so every subsequent log timestamp and time.Now() call uses
	// it; applyTZEnv silently keeps the system default on an invalid value
	// per config-rules.md "invalid config value -> warn, never crash".
	applyTZEnv()

	// --daemon detaches from the terminal before any other startup work
	// (PART 8 "Server Binary Commands": "Daemonize (detach from terminal)").
	if daemon {
		if err := svcmgr.Daemonize(); err != nil {
			return fmt.Errorf("failed to daemonize: %w", err)
		}
	}

	// Propagate build-time version info into the server package so that
	// /server/about and /healthz return real values, not "dev"/"unknown".
	server.Version = version
	server.CommitID = commitID
	server.BuildDate = buildDate

	// Handle color flag (auto or any truthy/falsey value); resolveColorSetting also stores the
	// validated value into colorSetting for getEmoji to consult.
	resolvedColor, colorErr := resolveOutputColor(color, options.ColorSet, os.Getenv("AIRPORTS_OUTPUT_COLOR"))
	if colorErr != nil {
		return colorErr
	}
	color = resolvedColor
	if _, err := resolveColorSetting(color); err != nil {
		return err
	}

	terminal.WatchWindowSize(ctx)
	if maintenance {
		log.Printf("Starting %s API server v%s in MAINTENANCE mode (read-only)", ProjectName, version)
	} else {
		log.Printf("Starting %s API server v%s", ProjectName, version)
	}
	log.Printf("Commit: %s, Built: %s", commitID, buildDate)
	if officialSite != "" {
		log.Printf("Official site: %s", officialSite)
	}

	// Get OS-specific default directories
	defaultConfigDir, defaultDataDir, defaultLogsDir := paths.GetDefaultDirs(ProjectName)

	// Allow overrides via flags or environment variables
	configDir := firstNonEmpty(configDirFlag, os.Getenv("CONFIG_DIR"), defaultConfigDir)
	dataDir := firstNonEmpty(dataDirFlag, os.Getenv("DATA_DIR"), defaultDataDir)
	backupDataDir = dataDir
	resolvedBackupDir = ""
	resolvedBackupDir = paths.GetBackupDir(backupDirOverride, dataDir)
	logsDir := firstNonEmpty(logDirFlag, os.Getenv("LOG_DIR"), defaultLogsDir)
	cacheDir := firstNonEmpty(cacheDirFlag, os.Getenv("CACHE_DIR"), paths.GetCacheDir(ProjectName))
	dbDir := firstNonEmpty(os.Getenv("DATABASE_DIR"), paths.GetSQLiteDBPath(ProjectName))
	pidPath := firstNonEmpty(pidFileFlag, os.Getenv("PID_FILE"), paths.GetPIDFile(ProjectName))
	for _, override := range []struct {
		name  string
		value *string
	}{
		{name: "config", value: &configDir},
		{name: "data", value: &dataDir},
		{name: "backup", value: &resolvedBackupDir},
		{name: "log", value: &logsDir},
		{name: "cache", value: &cacheDir},
		{name: "pid", value: &pidPath},
	} {
		safe, err := paths.SafeDirPath(*override.value)
		if err != nil {
			return fmt.Errorf("invalid %s path: %w", override.name, err)
		}
		*override.value = safe
	}
	baseURL := ""
	inContainer := paths.IsRunningInContainer()
	paths.SetBinaryBaseName(ProjectName)
	startedElevated := svcmgr.IsElevated()
	stagedUpdateFailure := applyStagedUpdate(dataDir, startedElevated)

	// If running as root, create the dedicated system user/group BEFORE
	// creating directories, per AI.md PART 9/23 "Server Startup Sequence"
	// step 8a — the binary handles user/group creation during normal
	// startup; --service --install never does this itself. No-op on
	// Windows (Virtual Service Account, managed by the SCM) and skipped
	// entirely when not root, since useradd/dscl require privileges.
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		if err := svcmgr.EnsureSystemUser(); err != nil {
			log.Printf("Warning: failed to create system user: %v", err)
		}
	}

	// Reject configured symlink roots before generic directory setup can follow
	// them, then create the top-level runtime directories.
	if err := paths.ValidatePrivateRoots(configDir, dataDir); err != nil {
		return err
	}
	// Ensure directories exist
	if err := paths.EnsureDirs(configDir, dataDir, logsDir); err != nil {
		return fmt.Errorf("failed to create directories: %w", err)
	}
	// Repair every private path before reading server.yml or starting any child.
	if err := paths.EnsurePrivatePaths(configDir, dataDir); err != nil {
		return err
	}
	if err := paths.EnsureDir(cacheDir); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}
	if err := paths.EnsureDir(dbDir); err != nil {
		return fmt.Errorf("failed to create database directory: %w", err)
	}
	if err := paths.EnsureDir(resolvedBackupDir); err != nil {
		return fmt.Errorf("failed to create backup directory: %w", err)
	}
	if err := paths.EnsureDir(filepath.Dir(pidPath)); err != nil {
		return fmt.Errorf("failed to create PID directory: %w", err)
	}

	log.Printf("Config directory: %s", configDir)
	log.Printf("Data directory: %s", dataDir)
	log.Printf("Logs directory: %s", logsDir)
	log.Printf("Cache directory: %s", cacheDir)

	// Reserve the process ID before configuration loading, database startup,
	// scheduler startup, or overlay-network startup (AI.md PART 8 steps 11-12).
	pidCreated, err := writeServerPID(pidPath, inContainer, startedElevated)
	if err != nil {
		return err
	}
	if pidCreated {
		defer func() {
			if rmErr := os.Remove(pidPath); rmErr != nil {
				log.Printf("Warning: could not remove PID file %s: %v", pidPath, rmErr)
			}
		}()
	}

	// Load configuration from YAML file (.yml per BASE.md)
	configPath := filepath.Join(configDir, "server.yml")
	log.Printf("Loading configuration from: %s", configPath)

	cfg, err := config.LoadApplicationConfig(configPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}
	db.SetQueryLoggingEnabled(cfg.Server.Debug.LogQueries)
	if i2PFlagSet {
		cfg.Server.I2P.Enabled = enableI2P
	}
	outputEmojiSetting, err = resolveOutputEmoji(cfg.Output.Emoji, os.Getenv("AIRPORTS_OUTPUT_EMOJI"))
	if err != nil {
		return err
	}
	lang = i18n.ResolveOutputLanguage(lang, cfg.Server.Lang)
	log.Println("Configuration loaded successfully")
	if baseURLFlag != "" {
		var valid bool
		baseURL, valid = config.NormalizeBaseURL(baseURLFlag)
		if !valid {
			return fmt.Errorf("invalid --baseurl path %q", baseURLFlag)
		}
	} else {
		baseURL = cfg.Server.BaseURL
	}
	cfg.Server.BaseURL = baseURL

	// Resolve the static FQDN using AI.md PART 8's fallback order. Per-request
	// reverse-proxy headers are handled separately by server.publicBaseURL.
	if cfg.Server.Scheduler.Tasks.PublicIPRefresh.Enabled {
		urlvars.RefreshPublicIPs(ctx)
	}
	cfg.Server.FQDN = resolveFQDNWithMode(isDevelopmentMode(modeFlag))
	notify.WarnMissingOrigin(cfg)
	log.Printf("FQDN: %s", cfg.Server.FQDN)

	refreshSMTPStatus(cfg, true)
	log.Printf("email.configured=%t", notify.CanSend(cfg))

	reportStagedUpdate(dataDir, logsDir, configDir, cfg, stagedUpdateFailure)
	if stagedUpdateFailure != nil && stagedUpdateFailure.fatal {
		return fmt.Errorf("staged update recovery failed; startup stopped: %w", stagedUpdateFailure.cause)
	}

	// Resolve application mode per AI.md PART 6 priority: --mode flag, MODE
	// environment variable, then production. Mode is runtime-only and does not
	// persist into server.yml.
	if err := mode.InitializeWithConfig(modeFlag, cfg.Server.Mode); err != nil {
		log.Printf("Warning: invalid mode %q: %v", firstNonEmpty(modeFlag, os.Getenv("MODE")), err)
	}
	cfg.Server.Mode = mode.GetAppMode().String()

	// Resolve debug flag per AI.md PART 6 priority: --debug flag > DEBUG env
	// var > --mode debug/MODE=debug alias (already applied by Initialize
	// above) > default false.
	mode.InitializeDebugFlag(debug, debugFlagSet)
	if mode.IsDebugEnabled() {
		log.Println("Debug mode enabled")
	}
	startupLogManager := logging.NewLogManager(logsDir, toRuntimeLoggingConfig(cfg.Server, configDir))
	logLevel := cfg.Server.Logging.Level
	if strings.TrimSpace(logLevel) == "" {
		logLevel = mode.GetLogLevel()
	}
	slog.SetDefault(slog.New(logging.NewSlogHandler(startupLogManager, logging.ParseSlogLevel(logLevel))))
	defer func() {
		if closeErr := startupLogManager.Close(); closeErr != nil {
			log.Printf("Warning: error closing log files: %v", closeErr)
		}
	}()

	// Determine port: Flag > ENV > Config > (container default 80) > Random.
	// Per AI.md PART 4 "Container Port Behavior": the container's internal
	// default is always 0.0.0.0:80 (Docker maps a random 64xxx host port to
	// it) — containers never fall through to the host/local random-64xxx
	// port-selection behavior.
	port := firstNonEmpty(portFlag, os.Getenv("PORT"), cfg.Server.Port)
	if port == "" && inContainer {
		port = "80"
	}
	if port == "" {
		port, err = findRandomPort()
		if err != nil {
			return fmt.Errorf("failed to find available port: %w", err)
		}
		log.Printf("Selected random available port: %s", port)
		// Save to config for persistence
		if err := config.SetConfiguredServerPort(port); err != nil {
			log.Printf("Warning: Failed to save port to config: %v", err)
		}
	}

	// Determine listen address
	address := firstNonEmpty(addressFlag, os.Getenv("LISTEN"), cfg.Server.Address, "0.0.0.0")
	portBindings, err := parsePortSpec(port, cfg.Server.SSL.Enabled)
	if err != nil {
		return fmt.Errorf("invalid port configuration: %w", err)
	}
	port = portBindings[0].Port

	if inContainer {
		log.Println("Running in container environment")
	}

	// Bind the listen address while still privileged, then permanently drop
	// to the dedicated service user, per AI.md PART 5 "Privileged Port
	// Binding" Unix-Like Platforms steps 4-5: root binds any port, then
	// drops to an unprivileged UID/GID before data/DB loading and serving
	// begin. No-op on Windows, which uses a Virtual Service Account instead
	// of a runtime UID/GID switch (AI.md PART 23 "Windows Service Account").
	// Captured before any privilege drop below — svcmgr.IsElevated() reflects
	// the *live* EUID, which DropPrivileges permanently changes, so this must
	// be recorded now to know whether the process *started* elevated (used
	// later for the PID file permission decision, PART 8 Directory Validation
	// Rules: 0644 when root/system mode, 0600 in user mode).
	listeners := make([]net.Listener, len(portBindings))
	defer func() {
		for _, listener := range listeners {
			if listener != nil {
				_ = listener.Close()
			}
		}
	}()
	if options.Listener != nil {
		if len(portBindings) != 1 {
			return errors.New("an injected listener requires exactly one configured server port")
		}
		address, port, err = net.SplitHostPort(options.Listener.Addr().String())
		if err != nil {
			return fmt.Errorf("invalid injected listener address: %w", err)
		}
		portBindings[0].Port = port
		listeners[0] = options.Listener
	}
	if runtime.GOOS != "windows" && svcmgr.IsElevated() && !options.skipPrivilegeDropForTest {
		for i, binding := range portBindings {
			if listeners[i] != nil {
				continue
			}
			listeners[i], err = net.Listen("tcp", joinListenAddress(address, binding.Port))
			if err != nil {
				for _, listener := range listeners {
					if listener != nil {
						_ = listener.Close()
					}
				}
				return fmt.Errorf("failed to bind %s:%s: %w", address, binding.Port, err)
			}
		}

		uid, gid, idErr := svcmgr.ServiceUserIDs()
		if idErr != nil {
			return fmt.Errorf("failed to resolve service user for privilege drop: %w", idErr)
		}
		for _, dir := range []string{configDir, dataDir, logsDir, cacheDir, dbDir, resolvedBackupDir, filepath.Dir(pidPath)} {
			if chownErr := chownPathTree(dir, uid, gid); chownErr != nil {
				log.Printf("Warning: failed to chown %s to service user: %v", dir, chownErr)
			}
		}
		if dropErr := svcmgr.DropPrivileges(uid, gid); dropErr != nil {
			return fmt.Errorf("failed to drop privileges: %w", dropErr)
		}
		log.Printf("Dropped privileges to user %q (uid=%d, gid=%d)", ProjectName, uid, gid)
	}

	// Load airport data
	log.Println("Loading airport database...")
	airportSvc, err := airports.NewAirportDataService(airportdata.AirportsJSON)
	if err != nil {
		return fmt.Errorf("failed to load airports: %w", err)
	}
	stats := airportSvc.Stats()
	log.Printf("Loaded %d airports from %d countries", stats["total_airports"], stats["countries"])

	// Load GeoIP data (optional - continue without if fails). The GeoIP
	// service joins "geoip" onto the base directory it is given, so the base
	// must be {data_dir}/security to land databases in the spec-mandated
	// {data_dir}/security/geoip path (AI.md PART 19).
	log.Println("Loading GeoIP databases...")
	geoipSvc, err := geoip.NewGeoIPService(filepath.Join(dataDir, "security"))
	if err != nil {
		log.Printf("Warning: GeoIP initialization failed: %v", err)
		log.Println("GeoIP features will be unavailable")
		geoipSvc = nil
	} else {
		defer func() {
			if closeErr := geoipSvc.Close(); closeErr != nil {
				log.Printf("Warning: failed to close GeoIP databases: %v", closeErr)
			}
		}()
		log.Println("GeoIP databases loaded successfully")
	}

	// Open server.db and initialize the scheduler's persistent state per
	// AI.md PART 18 "Persistent State" — task status must survive restarts.
	var startupHTTPServers []*http.Server
	var startupSwitchers []*startupRouteSwitcher
	var dbHandle db.Handle
	var startupCacheHandle db.Handle
	legacyAppSecrets, _ := config.LegacyAppSecretsForImport()
	store, openErr := db.OpenStoreWithDataDir(cfg.Server.Database, ProjectName, dataDir, legacyAppSecrets)
	if openErr != nil {
		err = openErr
	} else {
		dbHandle = store
		err = initializeStartupDatabase(dbHandle, cfg, configDir)
	}
	if err != nil {
		if cached, ok := dbHandle.(*db.Store); ok && cached.CacheReady() {
			startupCacheHandle = dbHandle
		} else if dbHandle != nil {
			_ = dbHandle.Close()
		}
		dbHandle, startupHTTPServers, startupSwitchers, err = waitForStartupDatabaseRecovery(ctx, cfg, configDir, dataDir, address, portBindings, listeners, airportSvc, geoipSvc, startupLogManager, startupCacheHandle, legacyAppSecrets, err)
		if err != nil {
			if startupCacheHandle != nil {
				_ = startupCacheHandle.Close()
			}
			return fmt.Errorf("failed to recover database startup: %w", err)
		}
	}
	if store, ok := dbHandle.(*db.Store); ok && store.LegacyAppSecretsImported() {
		if removeErr := config.RemoveLegacyAppSecrets(); removeErr != nil {
			log.Printf("Warning: legacy application secrets were imported, but their configuration source could not be removed: %v", removeErr)
		}
	}
	if startupCacheHandle != nil {
		defer func() {
			if closeErr := startupCacheHandle.Close(); closeErr != nil {
				log.Printf("Warning: error closing startup cache database: %v", closeErr)
			}
		}()
	}
	scheduler.SetQueryObserver(db.ObserveQuery)
	defer func() {
		if closeErr := dbHandle.Close(); closeErr != nil {
			log.Printf("Warning: error closing database: %v", closeErr)
		}
	}()

	catchUpWindow, parseErr := time.ParseDuration(cfg.Server.Scheduler.CatchUpWindow)
	if parseErr != nil || catchUpWindow <= 0 {
		catchUpWindow = time.Hour
	}
	sched := scheduler.NewSchedulerWithLocation(dbHandle, catchUpWindow, resolveSchedulerLocation(cfg.Server.Scheduler.Timezone))
	sched.SetLogger(func(level, format string, args ...any) {
		line := fmt.Sprintf("%s %s", level, fmt.Sprintf(format, args...))
		if err := startupLogManager.Server().Write(line); err != nil {
			_ = startupLogManager.Error().Write(fmt.Sprintf("ERROR could not write scheduler log event: %v", err))
		}
	})

	// Lifecycle states are reported separately from the configured application
	// mode. The mode remains production/development/debug during maintenance.
	server.SetHealthRuntimeState(server.HealthRuntimeState{})
	if maintenance {
		server.SetHealthMaintenance(&server.MaintenanceHealthInfo{
			Reason: "operator_requested",
			SelfHealing: server.SelfHealingHealthStatus{
				Enabled: false,
			},
		})
	}
	// Construct the Tor manager once, before the server, so the exact same
	// *tor.TorManager instance can be shared between server.NewServer() (which
	// reports live Tor state via /server/healthz, AI.md PART 13) and the
	// scheduler deps (which start/stop the process, AI.md PART 31).
	portInt, _ := strconv.Atoi(port)
	torMgr := tor.NewTorManager(ProjectName, portInt, cfg.Server.Tor)
	i2pMgr := i2p.NewI2PManager(cfg.Server.I2P, i2p.I2PDirs{ConfigDir: configDir, DataDir: dataDir, LogDir: logsDir})
	if err := server.InitializeOwnerTokenSchema(dbHandle, cfg.Server.Tokens.CookieMaxAge); err != nil {
		return fmt.Errorf("initialize owner identity storage: %w", err)
	}

	// Create HTTP server
	srv := server.NewServer(airportSvc, geoipSvc, cfg, sched, dbHandle, dataDir, configDir, torMgr)
	srv.SetRemoteLogDelivery(startupLogManager.RemoteDelivery())
	srv.SetI2PManager(i2pMgr)
	defer func() {
		if closeErr := i2pMgr.StopI2PService(); closeErr != nil {
			log.Printf("Warning: error stopping I2P eepsite: %v", closeErr)
		}
	}()
	defer func() {
		if closeErr := srv.CloseCache(); closeErr != nil {
			log.Printf("Warning: error closing cache backend: %v", closeErr)
		}
	}()
	defer func() {
		if flushErr := srv.ShutdownRateLimitCounters(); flushErr != nil {
			log.Printf("Warning: error flushing rate-limit and owner-token counters: %v", flushErr)
		}
	}()

	// registerSchedulerTasks needs srv.BlockStore() so the scheduled
	// blocklist_update task shares the exact in-memory store the live HTTP
	// middleware enforces against — no restart required for updates to
	// take effect.
	schedDeps := buildSchedulerDeps(cfg, configDir, dataDir, logsDir, startedElevated, dbHandle, geoipSvc, srv.BlockStore(), port, torMgr, startupLogManager)
	srv.SetAccessLog(schedDeps.logMgr.Access())
	srv.SetErrorLog(schedDeps.logMgr.Error())
	srv.SetAuditLogger(schedDeps.logMgr)
	for _, key := range cfg.GeneratedSecretPaths() {
		if err := schedDeps.logMgr.WriteAudit(logging.AuditCategoryConfiguration, "event=config.secret_generated key="+strconv.Quote(key)); err != nil {
			log.Printf("Warning: could not write generated-secret audit event: %v", err)
		}
	}
	schedDeps.i2pMgr = i2pMgr
	srv.SetSecurityLog(schedDeps.logMgr.Security())
	if mirrorStore, ok := dbHandle.(*db.Store); ok {
		configureDatabaseMirrorObservability(ctx, mirrorStore, cfg, configDir, schedDeps.logMgr)
	}
	if triggered, cleanupErr := runDiskPressureCleanup(cfg.Server.Maintenance.Cleanup, dataDir, resolvedBackupDir, schedDeps.logMgr, time.Now(), backup.DiskUsage); cleanupErr != nil {
		log.Printf("Warning: maintenance disk-pressure cleanup failed: %v", cleanupErr)
	} else if triggered {
		log.Printf("Maintenance disk-pressure cleanup completed")
	}
	registerSchedulerTasks(sched, cfg, schedDeps)
	if cfg.Server.Security.Blocklists.Enabled {
		go func() {
			if updateErr := server.UpdateConfiguredBlocklists(srv.BlockStore(), filepath.Join(dataDir, "security"), cfg.Server.Security.Blocklists, false); updateErr != nil {
				log.Printf("Warning: startup blocklist refresh failed: %v", updateErr)
			}
			server.RefreshHealthChecks()
		}()
	}
	maintenanceRecovery := startMaintenanceRecovery(cfg, dbHandle, dataDir, configDir, logsDir, resolvedBackupDir, schedDeps.logMgr, maintenance)
	defer maintenanceRecovery.stop()

	var tlsConfig *tls.Config
	for _, binding := range portBindings {
		if !binding.TLS {
			continue
		}
		if schedDeps.sslMgr == nil {
			return fmt.Errorf("HTTPS port %s requires SSL configuration", binding.Port)
		}
		tlsConfig, err = schedDeps.sslMgr.GetTLSConfig([]string{cfg.Server.FQDN})
		if err != nil {
			return fmt.Errorf("failed to configure HTTPS on port %s: %w", binding.Port, err)
		}
		if tlsConfig == nil {
			return fmt.Errorf("HTTPS port %s requires SSL to be enabled", binding.Port)
		}
	}

	// Start scheduler
	sched.StartScheduler()
	defer sched.StopScheduler()
	if err := startupLogManager.Server().Write(fmt.Sprintf("INFO scheduler started; registered tasks: %s", strings.Join(sched.RegisteredTaskIDs(), ", "))); err != nil {
		_ = startupLogManager.Error().Write(fmt.Sprintf("ERROR could not write scheduler startup event: %v", err))
	}

	// --baseurl {path} mounts the entire router under a URL path prefix per
	// AI.md "Server Binary Commands" (default "/", i.e. no prefix/no-op).
	rootHandler := srv.Router()
	if baseURL != "/" {
		prefixed := chi.NewRouter()
		prefixed.Mount(baseURL, rootHandler)
		rootHandler = prefixed
		log.Printf("Mounted under base URL: %s", baseURL)
	}
	var torHTTPServer *http.Server
	var torStartDone chan struct{}
	var torStartCancel context.CancelFunc
	if cfg.Server.I2P.Enabled {
		if startErr := i2pMgr.StartI2PService(context.Background(), rootHandler); startErr != nil {
			log.Printf("Warning: I2P eepsite failed to start: %v", startErr)
		} else {
			srv.SetI2PManager(i2pMgr)
		}
	}

	httpServers := make([]*http.Server, len(portBindings))
	for i, binding := range portBindings {
		handler := rootHandler
		if !binding.TLS && httpsPortFromBindings(portBindings) != "" {
			if httpsPort := httpsPortFromBindings(portBindings); httpsPort != "" {
				handler = redirectHTTPToHTTPS(handler, cfg.Server.FQDN, httpsPort, srv.IsTrustedProxyRequest)
			}
		}
		if !binding.TLS && schedDeps.sslMgr != nil {
			handler = schedDeps.sslMgr.GetHTTPHandler(handler)
		}
		serverConfig := &http.Server{
			Addr:         joinListenAddress(address, binding.Port),
			Handler:      handler,
			ReadTimeout:  cfg.Server.Limits.ReadTimeoutDuration(),
			WriteTimeout: cfg.Server.Limits.WriteTimeoutDuration(),
			IdleTimeout:  cfg.Server.Limits.IdleTimeoutDuration(),
		}
		if binding.TLS && tlsConfig != nil {
			serverConfig.TLSConfig = tlsConfig.Clone()
		}
		if i < len(startupSwitchers) {
			startupSwitchers[i].Set(handler)
			httpServers[i] = startupHTTPServers[i]
		} else {
			httpServers[i] = serverConfig
		}
	}
	if len(startupSwitchers) > 0 {
		server.SetHealthMaintenance(nil)
	}
	for i, binding := range portBindings {
		if listeners[i] != nil {
			continue
		}
		listeners[i], err = net.Listen("tcp", joinListenAddress(address, binding.Port))
		if err != nil {
			for _, listener := range listeners {
				if listener != nil {
					_ = listener.Close()
				}
			}
			return fmt.Errorf("failed to bind %s:%s: %w", address, binding.Port, err)
		}
	}

	// Start one listener for each configured HTTP/HTTPS port.
	urls := make([]string, 0, len(portBindings))
	for _, binding := range portBindings {
		if serverURL := getServerAccessibleURL(binding.Port, cfg.Server.FQDN, binding.TLS); serverURL != "" {
			urls = append(urls, serverURL)
		}
	}
	for i, listener := range listeners {
		if i < len(startupSwitchers) {
			continue
		}
		serverConfig := httpServers[i]
		binding := portBindings[i]
		ready := make(chan struct{})
		readyListener := &acceptReadyListener{Listener: listener, ready: ready}
		go func(srv *http.Server, ln net.Listener, useTLS bool) {
			if serveErr := serveHTTPServer(context.Background(), srv, ln, useTLS, nil); serveErr != nil {
				fmt.Fprintf(os.Stderr, "Server error: %v\n", serveErr)
				os.Exit(1)
			}
		}(serverConfig, readyListener, binding.TLS)
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			return fmt.Errorf("HTTP listener %s did not begin accepting connections", serverConfig.Addr)
		}
	}
	forceColor := colorSetting == "yes"
	var forceColorSetting *bool
	if options.ColorSet && colorSetting != "auto" {
		forceColorSetting = &forceColor
	}
	var setupToken string
	for _, generated := range cfg.GeneratedSecretPaths() {
		if generated == "server.token" {
			setupToken = cfg.Server.Token
			break
		}
	}
	var onionAddress, i2pAddress string
	if schedDeps.torMgr != nil && schedDeps.torMgr.IsTorEnabled() {
		onionAddress = waitForStartupAddress(schedDeps.torMgr.OnionAddress)
		if onionAddress != "" && !strings.HasPrefix(onionAddress, "http://") {
			onionAddress = "http://" + onionAddress
		}
	}
	if cfg.Server.I2P.Enabled && cfg.Server.I2P.Expose && i2pMgr != nil && i2pMgr.IsI2PRunning() {
		i2pAddress = waitForStartupAddress(i2pMgr.EepsiteAddress)
		if i2pAddress != "" && !strings.HasPrefix(i2pAddress, "http://") {
			i2pAddress = "http://" + i2pAddress
		}
	}
	appbanner.PrintServerStartupBanner(appbanner.ServerBannerInfo{
		AppName: options.BinaryName, Version: Version, AppMode: mode.GetAppModeString(),
		StartupDatetime: formatStartupDatetime(time.Now()), URLs: urls,
		OnionURL: onionAddress, I2PURL: i2pAddress, AdminToken: setupToken,
		ForceColor: forceColorSetting, ConfigColor: cfg.Output.Color,
		ConfigEmoji: outputEmojiSetting, Lang: lang,
	})
	for _, listener := range listeners {
		log.Printf("Listening on %s", listener.Addr().String())
	}
	log.Printf("Mode: %s", mode.GetAppModeString())
	if onionAddress != "" {
		log.Printf("Tor: %s", onionAddress)
	}
	if i2pAddress != "" {
		log.Printf("I2P: %s", i2pAddress)
	}
	if err := markUpdateCandidateReady(dataDir); err != nil {
		return err
	}
	if options.Ready != nil {
		close(options.Ready)
	}
	if err := notify.Send(cfg, configDir, "startup", notifyRecipient(cfg), nil); err != nil {
		log.Printf("Warning: failed to send startup notification email: %v", err)
	}
	// Tor bootstrap is independent of clearnet startup. A missing Tor network
	// must never hold the public HTTP listener behind its bootstrap timeout.
	if schedDeps.torMgr != nil && schedDeps.torMgr.IsTorEnabled() {
		torStartDone = make(chan struct{})
		torStartContext, cancelTorStart := context.WithCancel(context.Background())
		torStartCancel = cancelTorStart
		go func() {
			defer close(torStartDone)
			bootstrapTimeout := time.Duration(cfg.Server.Tor.BootstrapTimeout) * time.Second
			if bootstrapTimeout <= 0 {
				bootstrapTimeout = 180 * time.Second
			}
			torContext, cancel := context.WithTimeout(torStartContext, bootstrapTimeout)
			defer cancel()
			if startErr := schedDeps.torMgr.StartTorService(torContext); startErr != nil {
				log.Printf("Warning: Tor hidden service failed to start: %v", startErr)
				return
			}
			log.Printf("Tor hidden service started: %s", schedDeps.torMgr.OnionAddress())
			torListener := schedDeps.torMgr.BackendListener()
			if torListener == nil {
				return
			}
			torHTTPServer = &http.Server{
				Handler:      rootHandler,
				ConnContext:  srv.TorConnContext,
				ReadTimeout:  cfg.Server.Limits.ReadTimeoutDuration(),
				WriteTimeout: cfg.Server.Limits.WriteTimeoutDuration(),
				IdleTimeout:  cfg.Server.Limits.IdleTimeoutDuration(),
			}
			go func(backendServer *http.Server, listener net.Listener) {
				if serveErr := backendServer.Serve(listener); serveErr != nil && serveErr != http.ErrServerClosed {
					log.Printf("Tor backend server error: %v", serveErr)
				}
			}(torHTTPServer, torListener)
			log.Printf("Tor backend listening on 127.0.0.1:%d", torListener.Addr().(*net.TCPAddr).Port)
		}()
	}

	// Start automatic config file watcher — polls server.yml for external
	// edits and hot-reloads without requiring SIGHUP, per AI.md PART 5
	// "Live Reload". Tor settings restart only the Tor child process.
	configWatchDone := make(chan struct{})
	defer close(configWatchDone)
	go watchConfigFile(configPath, cfg, srv, schedDeps.torMgr, configWatchDone, func(current *config.ApplicationConfig) {
		if err := refreshDNSCredentialsValidationState(dbHandle, current); err != nil {
			log.Printf("Warning: failed to refresh DNS credential validation state: %v", err)
		}
		maintenanceRecovery.updateConfig(current)
	})

	// Wait for shutdown, log-reopen, or status-dump signals. Configuration
	// reloads are owned by the file watcher; SIGHUP is ignored per AI.md PART 8.
	quit := make(chan os.Signal, 1)
	reopen := make(chan os.Signal, 1)
	statusDump := make(chan os.Signal, 1)
	ossignal.Notify(quit, appsignal.ShutdownSignals()...)
	appsignal.IgnoreConfigReloadSignal()
	if sigs := appsignal.LogReopenSignals(); len(sigs) > 0 {
		ossignal.Notify(reopen, sigs...)
	}
	if sigs := appsignal.StatusDumpSignals(); len(sigs) > 0 {
		ossignal.Notify(statusDump, sigs...)
	}

	updateRestart := false
	for {
		select {
		case <-reopen:
			// SIGUSR1: external log-rotation tools have moved active files;
			// close and reopen every managed writer immediately (AI.md PART 8).
			if err := schedDeps.logMgr.Reopen(); err != nil {
				log.Printf("SIGUSR1 received — one or more log files could not be reopened: %v", err)
			} else {
				log.Println("SIGUSR1 received — log files reopened")
			}
		case <-statusDump:
			// SIGUSR2: dump a concise runtime status snapshot to the log
			// (AI.md PART 8).
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			log.Printf("SIGUSR2 status dump — version=%s commit=%s goroutines=%d heap_alloc=%dKB",
				Version, CommitID, runtime.NumGoroutine(), mem.HeapAlloc/1024)
		case <-quit:
			goto shutdown
		case <-ctx.Done():
			goto shutdown
		case <-updateRestartRequest:
			updateRestart = true
			goto shutdown
		}
	}
shutdown:

	log.Println("Shutting down server...")
	server.SetHealthShuttingDown(true)
	if torStartCancel != nil {
		torStartCancel()
	}
	if torStartDone != nil {
		<-torStartDone
	}

	reason := "signal"
	if updateRestart {
		reason = "update restart"
	}
	if err := notify.Send(cfg, configDir, "shutdown", notifyRecipient(cfg), map[string]string{"reason": reason}); err != nil {
		log.Printf("Warning: failed to send shutdown notification email: %v", err)
	}

	// Graceful shutdown with 30 second timeout
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, httpServer := range httpServers {
		if err := httpServer.Shutdown(ctx); err != nil {
			return fmt.Errorf("server shutdown error: %w", err)
		}
	}
	if torHTTPServer != nil {
		if err := torHTTPServer.Shutdown(ctx); err != nil {
			return fmt.Errorf("tor backend shutdown error: %w", err)
		}
	}
	if schedDeps.torMgr != nil && schedDeps.torMgr.IsTorEnabled() {
		if stopErr := schedDeps.torMgr.StopTorService(); stopErr != nil {
			log.Printf("Warning: error stopping Tor hidden service: %v", stopErr)
		}
		if torListener := schedDeps.torMgr.BackendListener(); torListener != nil {
			if closeErr := torListener.Close(); closeErr != nil && closeErr != net.ErrClosed {
				log.Printf("Warning: error closing Tor backend listener: %v", closeErr)
			}
		}
	}

	log.Println("Server stopped")
	if updateRestart {
		return errRestartForUpdate
	}
	return nil
}

func chownPathTree(root string, uid, gid int) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := os.Lchown(path, uid, gid); err != nil {
			return err
		}
		return nil
	})
}

// watchConfigFile polls the config file, drop-ins, secrets and assets every 5
// seconds and hot-reloads the running server, per AI.md PART 5 "Live
// ReloadApplicationConfig": config files are the source of truth and changes must apply
// without a restart. Listener, TLS-listener, database and daemon settings are
// reported for the next process start; Tor settings restart only the Tor child.
func watchConfigFile(configPath string, initial *config.ApplicationConfig, srv *server.Server, torMgr *tor.TorManager, done <-chan struct{}, onReload func(*config.ApplicationConfig)) {
	lastStamp := configWatchStamp(configPath)

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	current := initial
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			stamp := configWatchStamp(configPath)
			if stamp == lastStamp {
				continue
			}
			lastStamp = stamp

			newCfg, loadErr := config.LoadApplicationConfig(configPath)
			if loadErr != nil {
				log.Printf("Config file watcher: reload failed: %v — keeping current config", loadErr)
				continue
			}

			warnRestartRequiredChanges(current, newCfg)
			if torMgr != nil && current.Server.Tor != newCfg.Server.Tor {
				go func(torConfig tor.TorConfig) {
					timeout := time.Duration(torConfig.BootstrapTimeout) * time.Second
					if timeout <= 0 {
						timeout = 180 * time.Second
					}
					ctx, cancel := context.WithTimeout(context.Background(), timeout)
					defer cancel()
					if err := torMgr.ReloadConfig(ctx, torConfig); err != nil {
						log.Printf("Warning: Tor configuration reload failed: %v", err)
					} else {
						log.Printf("Tor configuration reloaded")
					}
				}(newCfg.Server.Tor)
			}
			refreshSMTPStatus(newCfg, false)
			db.SetQueryLoggingEnabled(newCfg.Server.Debug.LogQueries)
			srv.ReloadConfig(newCfg)
			if onReload != nil {
				onReload(newCfg)
			}
			server.SetPendingRestartSettings(restartRequiredSettings(initial, newCfg))
			current = newCfg
			log.Println("Configuration hot-reloaded from file change")
		}
	}
}

func refreshSMTPStatus(cfg *config.ApplicationConfig, persistAutodetection bool) {
	smtp := &cfg.Server.Notifications.Email.SMTP
	if smtp.Host == "" {
		if host, port, ok := notify.Autodetect(cfg.Server.FQDN); ok {
			smtp.Host = host
			smtp.Port = port
			log.Printf("SMTP auto-detected: %s:%d", host, port)
			if persistAutodetection {
				if err := config.SaveCurrentApplicationConfig(); err != nil {
					log.Printf("Warning: failed to persist auto-detected SMTP settings: %v", err)
				}
			}
		} else {
			cfg.Server.Notifications.Email.Enabled = false
			log.Println("SMTP auto-detection found no server — email notifications disabled")
			return
		}
	}
	if notify.IsPrivateSMTPHost(smtp.Host) {
		log.Printf("SMTP host %s is a private address: TLS certificate verification skipped", smtp.Host)
	}
	if err := notify.TestConnection(smtp.Host, smtp.Port, smtp.Username, smtp.Password, smtp.TLS); err != nil {
		cfg.Server.Notifications.Email.Enabled = false
		log.Printf("Warning: configured SMTP connection test failed (%s:%d): %v — email disabled until the next configuration check", smtp.Host, smtp.Port, err)
		return
	}
	cfg.Server.Notifications.Email.Enabled = true
}

func configWatchStamp(configPath string) string {
	paths := []string{
		configPath,
		filepath.Join(filepath.Dir(configPath), "yaml.d"),
		filepath.Join(filepath.Dir(configPath), "secrets.yml"),
		filepath.Join(filepath.Dir(configPath), "assets"),
	}
	var stamp strings.Builder
	for _, path := range paths {
		_ = filepath.Walk(path, func(entryPath string, info os.FileInfo, err error) error {
			if err != nil {
				stamp.WriteString(entryPath)
				stamp.WriteString(":missing;")
				return nil
			}
			fmt.Fprintf(&stamp, "%s:%d:%d:%d;", entryPath, info.ModTime().UnixNano(), info.Size(), info.Mode())
			return nil
		})
	}
	return stamp.String()
}

// warnRestartRequiredChanges logs settings that AI.md PART 5 classifies as
// process-restart-only when the config file changes.
func warnRestartRequiredChanges(oldCfg, newCfg *config.ApplicationConfig) {
	changed := restartRequiredSettings(oldCfg, newCfg)
	if len(changed) > 0 {
		log.Printf("Warning: config changes require a restart to fully take effect: %s", strings.Join(changed, ", "))
	}
}

func restartRequiredSettings(oldCfg, newCfg *config.ApplicationConfig) []string {
	var changed []string
	if oldCfg.Server.Port != newCfg.Server.Port {
		changed = append(changed, "server.port")
	}
	if oldCfg.Server.Address != newCfg.Server.Address {
		changed = append(changed, "server.address")
	}
	if oldCfg.Server.Daemonize != newCfg.Server.Daemonize {
		changed = append(changed, "server.daemonize")
	}
	oldSSL, newSSL := oldCfg.Server.SSL, newCfg.Server.SSL
	if oldSSL.Enabled != newSSL.Enabled {
		changed = append(changed, "ssl.enabled")
	}
	if oldSSL.Cert != newSSL.Cert {
		changed = append(changed, "ssl.cert")
	}
	if oldSSL.Key != newSSL.Key {
		changed = append(changed, "ssl.key")
	}
	if oldSSL.MinVersion != newSSL.MinVersion {
		changed = append(changed, "ssl.min_version")
	}
	oldDB, newDB := oldCfg.Server.Database, newCfg.Server.Database
	if oldDB.Driver != newDB.Driver {
		changed = append(changed, "database.driver")
	}
	if oldDB.URL != newDB.URL {
		changed = append(changed, "database.url")
	}
	if oldDB.Pool.MaxOpen != newDB.Pool.MaxOpen {
		changed = append(changed, "database.pool.max_open")
	}
	if oldDB.Pool.MaxIdle != newDB.Pool.MaxIdle {
		changed = append(changed, "database.pool.max_idle")
	}
	if oldDB.Pool.MaxLifetime != newDB.Pool.MaxLifetime {
		changed = append(changed, "database.pool.max_lifetime")
	}
	if oldDB.Pool.MaxIdleTime != newDB.Pool.MaxIdleTime {
		changed = append(changed, "database.pool.max_idle_time")
	}
	return changed
}

func printHelp(binaryName string) {
	fmt.Printf("%s - Airport location information API server\n", binaryName)
	fmt.Println()
	fmt.Printf("Usage: %s [OPTIONS]\n", binaryName)
	fmt.Println()
	fmt.Println("Options:")
	fmt.Println("  --help, -h            Show this help message")
	fmt.Println("  --version, -v         Show version information")
	fmt.Println("  --status              Show server status and exit with code")
	fmt.Println("  --mode MODE           Run in production, development, or debug mode")
	fmt.Println("  --port PORT           Set port (default: random 64xxx)")
	fmt.Println("  --address ADDR        Listen address (default: 0.0.0.0)")
	fmt.Println("  --config DIR          Configuration directory")
	fmt.Println("  --data DIR            Data directory")
	fmt.Println("  --cache DIR           Cache directory")
	fmt.Println("  --log DIR             Log directory")
	fmt.Println("  --backup DIR          Backup directory")
	fmt.Println("  --pid FILE            PID file path")
	fmt.Println("  --baseurl PATH        URL path prefix (default: /)")
	fmt.Println("  --daemon              Daemonize (detach from terminal)")
	fmt.Println("  --debug               Enable debug mode")
	fmt.Println("  --color {auto|on|off} Color output (default: auto)")
	fmt.Println("  --lang CODE           Language code (e.g. en, es, zh, fr, ar, de, ja)")
	fmt.Println()
	fmt.Println("Shell Integration:")
	fmt.Println("  --shell completions [SHELL]  Print shell completions")
	fmt.Println("  --shell init [SHELL]         Print shell init command")
	fmt.Println("  --shell help                 Show shell help")
	fmt.Println()
	fmt.Println("Update Commands:")
	fmt.Println("  --update check        Check for updates")
	fmt.Println("  --update yes          Install available updates")
	fmt.Println("  --update branch NAME  Set update branch (stable, beta, devel)")
	fmt.Println()
	fmt.Println("Service Commands:")
	fmt.Println("  --service start       Start the service")
	fmt.Println("  --service stop        Stop the service")
	fmt.Println("  --service restart     Restart the service")
	fmt.Println("  --service reload      Reload configuration")
	fmt.Println("  --service --disable   Stop and disable the service")
	fmt.Println("  --service --install   Install as system service")
	fmt.Println("  --service --uninstall Remove system service")
	fmt.Println("  --service --help      Show service help")
	fmt.Println()
	fmt.Println("Scheduler Commands:")
	fmt.Println("  scheduler list                List all scheduled tasks")
	fmt.Println("  scheduler show <id>           Show a task's detailed status")
	fmt.Println("  scheduler run <id>            Run a task immediately")
	fmt.Println("  scheduler enable <id>         Enable a task")
	fmt.Println("  scheduler disable <id>        Disable a task")
	fmt.Println("  scheduler history <id>        Show a task's execution history")
	fmt.Println()
	fmt.Println("Email Commands:")
	fmt.Println("  --maintenance email test [--to ADDRESS]  Send a test email")
	fmt.Println("  --maintenance email test --dry-run       Preview and validate all email templates")
	fmt.Println()
	fmt.Println("Tor Commands:")
	fmt.Println("  --maintenance tor status                 Show Tor hidden service status")
	fmt.Println("  --maintenance tor validate               Validate the Tor configuration")
	fmt.Println("  --maintenance tor restart                Restart the Tor process")
	fmt.Println("  --maintenance tor regenerate             Generate a new onion address")
	fmt.Println("  --maintenance tor vanity start <prefix>  Search for a vanity onion address")
	fmt.Println("  --maintenance tor vanity apply           Apply the completed vanity search result")
	fmt.Println("  --maintenance tor import-keys <path>     Import an existing onion service key file")
	fmt.Println()
	fmt.Println("Maintenance / Admin:")
	fmt.Println("  --maintenance                 Start in maintenance mode (read-only)")
	fmt.Println("  --maintenance backup [path] [--include-ssl] [--include-data]   Create a backup now")
	fmt.Println("  --maintenance backup test [path]  Verify a backup and its incremental base")
	fmt.Println("  --maintenance restore <path>  Restore from backup archive")
	fmt.Println("  --maintenance update          Check for and install a server update")
	fmt.Println("  --maintenance help            Show maintenance command help")
	fmt.Println()
	fmt.Println("Environment Variables:")
	fmt.Println("  CONFIG_DIR            Configuration directory path")
	fmt.Println("  DATA_DIR              Data directory path")
	fmt.Println("  CACHE_DIR             Cache directory path")
	fmt.Println("  LOG_DIR               Logs directory path")
	fmt.Println("  BACKUP_DIR            Backup directory path")
	fmt.Println("  DATABASE_DIR          SQLite database directory path")
	fmt.Println("  PID_FILE              PID file path")
	fmt.Println("  PORT                  Server port")
	fmt.Println("  LISTEN                Listen address")
	fmt.Println("  MODE                  Application mode (production, development, debug)")
	fmt.Println("  DOMAIN                FQDN override (comma-separated, first entry wins)")
	fmt.Println("  TZ                    Server timezone (IANA name, e.g. America/New_York)")
	fmt.Println()
	fmt.Println("Configuration:")
	fmt.Printf("  Root: /etc/%s/%s/server.yml\n", paths.OrgName, ProjectName)
	fmt.Printf("  User: ~/.config/%s/%s/server.yml\n", paths.OrgName, ProjectName)
	fmt.Println()
	fmt.Println("Examples:")
	fmt.Printf("  %s                          # Start with defaults\n", binaryName)
	fmt.Printf("  %s --port 8080              # Start on port 8080\n", binaryName)
	fmt.Printf("  %s --maintenance            # Start in maintenance mode\n", binaryName)
	fmt.Printf("  %s --maintenance backup           # Create backup now\n", binaryName)
	fmt.Printf("  %s --maintenance backup test      # Verify the newest backup\n", binaryName)
	fmt.Printf("  %s --service --install      # Install as service\n", binaryName)
}

func printMaintenanceHelp(binaryName string) {
	fmt.Printf("%s maintenance operations\n", binaryName)
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Printf("  %s --maintenance {backup,restore,update,mode,setup,pgp,security,secret,token,data,compliance,scheduler,--help} [arguments]\n", binaryName)
	fmt.Println()
	fmt.Println("Commands:")
	fmt.Println("  backup [path] [--include-ssl] [--include-data]  Create a backup")
	fmt.Println("  restore <path>                 Restore a backup archive")
	fmt.Println("  update                         Check for and install a server update")
	fmt.Println("  mode {production|development|debug}  Set the application mode")
	fmt.Println("  security {list|show|export|update}  Manage coordinated-disclosure reports")
	fmt.Println("  setup                          Initialize first-run state or perform privileged recovery")
	fmt.Println("  pgp {generate|rotate|publish|export|import|delete} Manage the security keypair")
	fmt.Println("  secret rotate {name}           Rotate installation_secret, encryption_key, or metrics.{prometheus|grafana|loki}")
	fmt.Println("  token {list|revoke <prefix>}   List or revoke API tokens; list masks server.token")
	fmt.Println("  data {export|delete}           Export or delete stored user data")
	fmt.Println("  compliance report              Print the compliance summary")
	fmt.Println("  scheduler history <task>       Show a task's execution history")
	fmt.Println("  help                           Show this help")
	fmt.Println()
	fmt.Println("Sensitive commands require administrator authorization. Destructive operations may require typed confirmation.")
}

func modeChangeAuthorization(elevated, serviceUser bool) (requiresToken bool, err error) {
	if elevated {
		return false, nil
	}
	if serviceUser {
		return true, nil
	}
	return false, errors.New("mode changes require an administrator or the configured service account")
}

func maintenanceModeValue(value string) (string, error) {
	canonical := strings.ToLower(strings.TrimSpace(value))
	switch canonical {
	case "production", "development", "debug":
		return canonical, nil
	default:
		return "", fmt.Errorf("invalid mode %q (expected production, development, or debug)", value)
	}
}

func maintenanceOperatorTokenMatches(provided, configured string) bool {
	return provided != "" && configured != "" && len(provided) == len(configured) && subtle.ConstantTimeCompare([]byte(provided), []byte(configured)) == 1
}

func writeServerPID(pidPath string, inContainer, startedElevated bool) (bool, error) {
	if inContainer {
		return false, nil
	}
	if running, existingPID, err := paths.CheckPIDFile(pidPath); err != nil {
		log.Printf("Warning: could not check PID file %s: %v", pidPath, err)
	} else if running {
		return false, fmt.Errorf("already running (pid %d)", existingPID)
	}

	pidPerm := os.FileMode(0o600)
	if startedElevated {
		pidPerm = 0o644
	}
	if err := os.WriteFile(pidPath, fmt.Appendf(nil, "%d\n", os.Getpid()), pidPerm); err != nil {
		log.Printf("Warning: could not write PID file %s: %v", pidPath, err)
		return false, nil
	}
	return true, nil
}

func serverDatabaseIsEmpty(dbFile string) (bool, error) {
	if _, err := os.Stat(dbFile); errors.Is(err, os.ErrNotExist) {
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("inspect server database: %w", err)
	}
	databaseURL := url.URL{Scheme: "file", Path: filepath.ToSlash(dbFile)}
	query := databaseURL.Query()
	query.Set("mode", "ro")
	databaseURL.RawQuery = query.Encode()
	database, err := sql.Open("sqlite", databaseURL.String())
	if err != nil {
		return false, fmt.Errorf("open server database read-only: %w", err)
	}
	defer func() { _ = database.Close() }()
	if err := database.Ping(); err != nil {
		return false, fmt.Errorf("read server database: %w", err)
	}
	tableQuery := `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`
	started := time.Now()
	rows, err := database.Query(tableQuery)
	if err != nil {
		db.LogQuery(tableQuery, 0, started, 0, err)
		return false, fmt.Errorf("inspect server database tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	tableRows := int64(0)
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			db.LogQuery(tableQuery, 0, started, tableRows, err)
			return false, fmt.Errorf("read server database table: %w", err)
		}
		tableRows++
		quotedTable := `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
		var hasRows bool
		query := `SELECT EXISTS(SELECT 1 FROM ` + quotedTable + ` LIMIT 1)`
		if table == "app_secrets" {
			query = `SELECT EXISTS(SELECT 1 FROM "app_secrets" WHERE name NOT IN ('installation_secret', 'cookie_signing_key', 'csrf_token_secret') LIMIT 1)`
		}
		started := time.Now()
		if err := database.QueryRow(query).Scan(&hasRows); err != nil {
			db.LogQuery(query, 0, started, 0, err)
			return false, fmt.Errorf("inspect server database table %q: %w", table, err)
		}
		db.LogQuery(query, 0, started, 1, nil)
		if hasRows {
			return false, nil
		}
	}
	if err := rows.Err(); err != nil {
		db.LogQuery(tableQuery, 0, started, tableRows, err)
		return false, fmt.Errorf("read server database tables: %w", err)
	}
	db.LogQuery(tableQuery, 0, started, tableRows, nil)
	return true, nil
}

func confirmConfigurationReset() error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("resetting an initialized server requires an interactive confirmation")
	}
	fmt.Fprint(os.Stderr, "This resets server.yml to defaults. Type RESET to continue: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && len(line) == 0 {
		return fmt.Errorf("read reset confirmation: %w", err)
	}
	if strings.TrimSpace(line) != "RESET" {
		return errors.New("setup cancelled")
	}
	return nil
}

func runMaintenanceSetup(configDir string) error {
	if configDir == "" {
		configDir = firstNonEmpty(os.Getenv("CONFIG_DIR"))
	}
	if configDir == "" {
		configDir, _, _ = paths.GetDefaultDirs(ProjectName)
	}
	dbDir := firstNonEmpty(os.Getenv("DATABASE_DIR"), paths.GetSQLiteDBPath(ProjectName))
	dbEmpty, err := serverDatabaseIsEmpty(filepath.Join(dbDir, "server.db"))
	if err != nil {
		return err
	}
	if !dbEmpty && !svcmgr.IsElevated() {
		return errors.New("setup already completed; edit server.yml and restart, or run maintenance setup as root")
	}
	if !dbEmpty {
		if err := confirmConfigurationReset(); err != nil {
			return err
		}
	}

	configPath := filepath.Join(configDir, "server.yml")
	if err := config.SaveApplicationConfig(configPath, config.DefaultApplicationConfig()); err != nil {
		return fmt.Errorf("reset server configuration: %w", err)
	}
	if _, err := config.LoadApplicationConfig(configPath); err != nil {
		return fmt.Errorf("initialize default server secrets: %w", err)
	}
	fmt.Printf("Server configuration reset to defaults: %s\n", configPath)
	return nil
}

func runComplianceReport(configDir, logsDir string) error {
	defaultConfigDir, defaultDataDir, defaultLogsDir := paths.GetDefaultDirs(ProjectName)
	configDir = firstNonEmpty(configDir, os.Getenv("CONFIG_DIR"), defaultConfigDir)
	logsDir = firstNonEmpty(logsDir, os.Getenv("LOG_DIR"), defaultLogsDir)
	configPath := filepath.Join(configDir, "server.yml")
	cfg, err := config.LoadApplicationConfig(configPath)
	if err != nil {
		return fmt.Errorf("load server configuration: %w", err)
	}
	if !svcmgr.IsElevated() {
		provided, err := promptBackupPassword("Operator token (server.token): ")
		if err != nil {
			return err
		}
		if cfg.Server.Token == "" || len(provided) != len(cfg.Server.Token) || subtle.ConstantTimeCompare([]byte(provided), []byte(cfg.Server.Token)) != 1 {
			return errors.New("compliance maintenance denied: invalid operator token")
		}
	}
	dataDir := firstNonEmpty(backupDataDir, os.Getenv("DATA_DIR"), defaultDataDir)
	database, err := db.OpenStoreWithDataDir(cfg.Server.Database, ProjectName, dataDir)
	if err != nil {
		return fmt.Errorf("open server database: %w", err)
	}
	defer func() { _ = database.Close() }()
	backupDir := paths.GetBackupDir("", firstNonEmpty(os.Getenv("DATA_DIR"), defaultDataDir))
	owners, resources, activeTokens, openReports, recentEvents, lastBackup, err := complianceCounts(database, backupDir, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("collect compliance summary: %w", err)
	}

	generatedAt := time.Now().UTC()
	complianceMode := "disabled"
	if cfg.Server.Compliance.IsEnabled() {
		complianceMode = "enabled"
	}
	standards := make([]string, 0, 11)
	for _, standard := range []struct {
		name    string
		enabled bool
	}{
		{"gdpr", cfg.Server.Compliance.GDPR},
		{"ccpa", cfg.Server.Compliance.CCPA},
		{"hipaa", cfg.Server.Compliance.HIPAA},
		{"soc2", cfg.Server.Compliance.SOC2},
		{"pci_dss", cfg.Server.Compliance.PCIDSS},
		{"iso27001", cfg.Server.Compliance.ISO27001},
		{"fedramp", cfg.Server.Compliance.FedRAMP},
		{"lgpd", cfg.Server.Compliance.LGPD},
		{"pipeda", cfg.Server.Compliance.PIPEDA},
		{"appi", cfg.Server.Compliance.APPI},
		{"pdpa", cfg.Server.Compliance.PDPA},
	} {
		if standard.enabled {
			standards = append(standards, standard.name)
		}
	}
	backupEncryption := "not configured"
	if cfg.Server.Backup.EncryptionPassword != "" {
		backupEncryption = "configured"
	}
	transportEncryption := "not configured"
	if cfg.Server.SSL.Enabled {
		transportEncryption = "configured"
	}
	auditCfg := toLoggingConfig(cfg.Server.Logging)
	auditCfg.Audit.Events = logging.AuditEventsConfig{
		Configuration: cfg.Server.Logging.Audit.Events.Configuration,
		Security:      cfg.Server.Logging.Audit.Events.Security,
		Backup:        cfg.Server.Logging.Audit.Events.Backup,
		Server:        cfg.Server.Logging.Audit.Events.Server,
	}
	auditManager := logging.NewLogManager(logsDir, auditCfg)
	defer func() {
		if closeErr := auditManager.Close(); closeErr != nil {
			log.Printf("Warning: could not close compliance report audit log: %v", closeErr)
		}
	}()
	auditIntegrity := auditManager.AuditIntegrity()
	fmt.Println("Airports compliance summary")
	fmt.Printf("Generated at: %s\n", generatedAt.Format(time.RFC3339))
	fmt.Printf("Compliance mode: %s\n", complianceMode)
	if len(standards) == 0 {
		fmt.Println("Enabled standards: none")
	} else {
		fmt.Printf("Enabled standards: %s\n", strings.Join(standards, ", "))
	}
	fmt.Println("Consent state: client-side only")
	effectiveRequirements := compliancerequirements.Resolve(cfg.Server.Compliance)
	if effectiveRequirements.AuditRetentionYears > 0 {
		fmt.Printf("Minimum audit retention: %d years\n", effectiveRequirements.AuditRetentionYears)
	}
	if effectiveRequirements.BreachNotification {
		if effectiveRequirements.BreachNotificationHours > 0 {
			fmt.Printf("Breach notification: required; shortest specified deadline=%d hours\n", effectiveRequirements.BreachNotificationHours)
		} else {
			fmt.Println("Breach notification: required; enabled standards define no common numeric deadline")
		}
	}
	fmt.Printf("Matrix requirements: encrypt_at_rest=%t encrypt_in_transit=%t erasure=%t portability=%t consent=%t access_logging=%t data_residency=%t strong_auth=%t token_policy=%t session_timeout=%t vulnerability_scanning=%t\n",
		effectiveRequirements.EncryptAtRest,
		effectiveRequirements.EncryptInTransit,
		effectiveRequirements.RightToErasure,
		effectiveRequirements.DataPortability,
		effectiveRequirements.ConsentTracking,
		effectiveRequirements.AccessLogging,
		effectiveRequirements.DataResidency,
		effectiveRequirements.StrongAuthentication,
		effectiveRequirements.TokenPolicy,
		effectiveRequirements.SessionTimeoutRequired,
		effectiveRequirements.VulnerabilityScanning,
	)
	fmt.Printf("Data retention: %s\n", firstNonEmpty(cfg.Server.Privacy.Retention.Period, "not configured"))
	if cfg.Server.Compliance.GDPR {
		regions := "not configured"
		if len(cfg.Server.Compliance.GDPRAllowedRegions) > 0 {
			regions = strings.Join(cfg.Server.Compliance.GDPRAllowedRegions, ", ")
		}
		fmt.Printf("GDPR allowed data regions: %s\n", regions)
	}
	if cfg.Server.Compliance.FedRAMP {
		fmt.Printf("FedRAMP impact level: %s\n", firstNonEmpty(cfg.Server.Compliance.FedRAMPImpactLevel, "not configured"))
		fmt.Println("FedRAMP data residency: US-only required; deployment location is not verified by this report")
	}
	dpoContact := strings.TrimSpace(cfg.Server.Contact.DPO.Email)
	if dpoContact == "" {
		dpoContact = strings.TrimSpace(cfg.Server.Contact.General.Email)
	}
	dpoStatus := "not configured"
	if dpoContact != "" {
		dpoStatus = "configured"
	}
	fmt.Printf("DPO contact: %s\n", dpoStatus)
	fmt.Printf("CCPA opt-out applicable: %t\n", cfg.Server.Privacy.Data.Sold)
	fmt.Printf("Backup retention: daily=%d weekly=%d monthly=%d yearly=%d\n", cfg.Server.Backup.Retention.MaxBackups, cfg.Server.Backup.Retention.KeepWeekly, cfg.Server.Backup.Retention.KeepMonthly, cfg.Server.Backup.Retention.KeepYearly)
	fmt.Printf("Audit logging: enabled=%t retention=%s categories=configuration:%t,security:%t,backup:%t,server:%t\n",
		cfg.Server.Logging.Audit.Enabled,
		firstNonEmpty(cfg.Server.Logging.Audit.Keep, "none"),
		cfg.Server.Logging.Audit.Events.Configuration,
		cfg.Server.Logging.Audit.Events.Security,
		cfg.Server.Logging.Audit.Events.Backup,
		cfg.Server.Logging.Audit.Events.Server,
	)
	if auditIntegrity.Intact {
		fmt.Printf("Audit log integrity: intact (%d entries)\n", auditIntegrity.Entries)
	} else {
		fmt.Printf("Audit log integrity: broken at %s:%d\n", auditIntegrity.File, auditIntegrity.Line)
	}
	fmt.Printf("Security report retention: %d days\n", cfg.Server.Security.Reports.RetentionDays)
	fmt.Printf("Counts: owners=%d resources=%d active_tokens=%d open_security_reports=%d\n", owners, resources, activeTokens, openReports)
	fmt.Printf("Compliance events in last 30 days: %d\n", recentEvents)
	fmt.Printf("Last backup: %s\n", lastBackup)
	fmt.Printf("Backup encryption: %s\n", backupEncryption)
	fmt.Printf("TLS configuration: %s\n", transportEncryption)

	generatedBy := "unknown"
	if currentUser, userErr := user.Current(); userErr == nil && currentUser.Username != "" {
		generatedBy = currentUser.Username
	}
	auditLine := fmt.Sprintf("event=compliance.report_generated report_type=summary generated_by=%s", strconv.Quote(generatedBy))
	if err := recordComplianceEvent(database, "compliance.report_generated", "", "report_type=summary"); err != nil {
		return fmt.Errorf("record compliance report event: %w", err)
	}
	if err := auditManager.WriteAudit(logging.AuditCategoryServer, auditLine); err != nil {
		return fmt.Errorf("write compliance report audit event: %w", err)
	}
	return nil
}

func checkStatus() int {
	// Try to connect to health endpoint
	defaultConfigDir, _, _ := paths.GetDefaultDirs(ProjectName)
	configDir := firstNonEmpty(os.Getenv("CONFIG_DIR"), defaultConfigDir)
	configPath := filepath.Join(configDir, "server.yml")

	cfg, err := config.LoadApplicationConfig(configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Status: Not configured")
		return 1
	}
	port := firstNonEmpty(cfg.Server.Port, os.Getenv("PORT"))
	if port == "" && paths.IsRunningInContainer() {
		port = "80"
	}
	if port == "" {
		fmt.Fprintln(os.Stderr, "Status: Not configured")
		return 1
	}

	statusClient := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%s/server/healthz", port), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Status: Not running (port %s)\n", port)
		return 1
	}
	req.Header.Set("User-Agent", "airports-cli/"+Version)
	resp, err := statusClient.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Status: Not running (port %s)\n", port)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()

	var health struct {
		Status   string `json:"status"`
		Features struct {
			I2P struct {
				Enabled  bool   `json:"enabled"`
				Running  bool   `json:"running"`
				Hostname string `json:"hostname"`
				Provider string `json:"provider"`
			} `json:"i2p"`
		} `json:"features"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		fmt.Fprintln(os.Stderr, "Status: Unhealthy (invalid health response)")
		return 1
	}
	if resp.StatusCode == http.StatusOK {
		fmt.Printf("Status: Running on port %s\n", port)
		if health.Status != "" {
			fmt.Printf("Health: %s\n", health.Status)
		}
		if health.Features.I2P.Enabled {
			fmt.Printf("I2P: enabled=%t running=%t provider=%s hostname=%s\n", health.Features.I2P.Enabled, health.Features.I2P.Running, health.Features.I2P.Provider, health.Features.I2P.Hostname)
		}
		return 0
	}

	fmt.Fprintf(os.Stderr, "Status: Unhealthy (HTTP %d)\n", resp.StatusCode)
	return 1
}

// serviceEscalationActions maps each service subcommand needing root/admin
// to a human-readable action description used in escalation prompts, per
// AI.md PART 5 "Commands Requiring Escalation" table. The help subcommand
// is handled before this map because it is read-only.
var serviceEscalationActions = map[string]string{
	"start":     "Starting the service",
	"stop":      "Stopping the service",
	"restart":   "Restarting the service",
	"reload":    "Reloading the service",
	"disable":   "Disabling the service",
	"install":   "Installing the service",
	"uninstall": "Uninstalling the service",
}

func handleServiceCommand(cmd string) error {
	rawCommand := strings.TrimSpace(cmd)
	switch rawCommand {
	case "--install":
		cmd = "install"
	case "--uninstall":
		cmd = "uninstall"
	case "--disable":
		cmd = "disable"
	case "--help", "help":
		printServiceHelp()
		return nil
	case "install", "uninstall", "disable", "status", "enable", "logs":
		return fmt.Errorf("unknown service command: %s", rawCommand)
	default:
		cmd = rawCommand
	}
	if !svcmgr.IsElevated() && svcmgr.UserServiceInstalled() {
		switch cmd {
		case "install":
			return svcmgr.InstallUserService()
		case "start", "stop", "restart", "reload", "disable":
			return svcmgr.UserServiceAction(cmd)
		case "uninstall":
			return svcmgr.UninstallUserService()
		}
	}
	if action, needsEscalation := serviceEscalationActions[cmd]; needsEscalation {
		if err := svcmgr.HandleEscalation(action); err != nil {
			if cmd == "install" && !svcmgr.IsElevated() {
				fmt.Println("Installing user service instead...")
				return svcmgr.InstallUserService()
			}
			return err
		}
	}

	switch cmd {
	case "start":
		return svcmgr.StartSystemService()
	case "stop":
		return svcmgr.StopSystemService()
	case "restart":
		return svcmgr.RestartSystemService()
	case "reload":
		return svcmgr.ReloadSystemService()
	case "disable":
		return svcmgr.DisableSystemService()
	case "install":
		// Per AI.md PART 23 the install flow must detect the init system,
		// write the service file, enable it, AND start it. Install() writes
		// and enables; start it immediately afterwards.
		if err := svcmgr.InstallSystemService(); err != nil {
			return err
		}
		return svcmgr.StartSystemService()
	case "uninstall":
		return svcmgr.UninstallSystemService()
	default:
		return fmt.Errorf("unknown service command: %s", cmd)
	}
}

// schedulerDeps bundles every subsystem a scheduled task handler may need,
// per AI.md PART 18 "Built-in Tasks". Constructed once at startup (see
// buildSchedulerDeps) and shared by both call sites: the live server's run()
// and the standalone `scheduler run <id>` CLI path in handleSchedulerCLI.
type schedulerDeps struct {
	db              db.Handle
	geoipSvc        *geoip.GeoIPService
	cveSvc          *cve.CVEService
	trivySvc        *trivy.Service
	blockStore      *server.BlockStore
	logMgr          *logging.LogManager
	torMgr          *tor.TorManager
	i2pMgr          *i2p.I2PManager
	sslMgr          *ssl.SSLManager
	fqdn            string
	healthURL       string
	configDir       string
	dataDir         string
	logsDir         string
	backupDir       string
	startedElevated bool
}

// toLoggingConfig bridges config.LoggingConfig (server.yml's `server.logs`
// schema, PART 11 "Logging" § Configuration) to logging.LogManagerConfig, the log
// rotation subsystem's own shape. Only Audit and Debug expose an `enabled`
// toggle in server.yml (matching PART 11 — every other log type is always
// on), so Access/Server/Error/Security are always mapped Enabled: true.
func toLoggingConfig(lc config.LoggingConfig) logging.LogManagerConfig {
	auditCompress := lc.Compress
	if lc.Audit.Compress != nil {
		auditCompress = *lc.Audit.Compress
	}
	result := logging.LogManagerConfig{
		Level: lc.Level,
		Access: logging.AccessFileConfig{
			FileConfig: logging.FileConfig{
				Enabled:  true,
				Filename: lc.Access.Filename,
				Format:   lc.Access.Format,
				Custom:   lc.Access.Custom,
				Rotate:   lc.Access.Rotate,
				Keep:     lc.Access.Keep,
				Compress: lc.Compress,
			},
			LogHealthChecks: lc.Access.LogHealthChecks,
		},
		Server: logging.FileConfig{
			Enabled:  true,
			Filename: lc.Server.Filename,
			Format:   lc.Server.Format,
			Custom:   lc.Server.Custom,
			Rotate:   lc.Server.Rotate,
			Keep:     lc.Server.Keep,
			Compress: lc.Compress,
		},
		App: logging.FileConfig{
			Enabled:  true,
			Filename: lc.App.Filename,
			Format:   lc.App.Format,
			Custom:   lc.App.Custom,
			Rotate:   lc.App.Rotate,
			Keep:     lc.App.Keep,
			Compress: lc.Compress,
		},
		Auth: logging.FileConfig{
			Enabled:  true,
			Filename: lc.Auth.Filename,
			Format:   lc.Auth.Format,
			Custom:   lc.Auth.Custom,
			Rotate:   lc.Auth.Rotate,
			Keep:     lc.Auth.Keep,
			Compress: lc.Compress,
		},
		Error: logging.FileConfig{
			Enabled:  true,
			Filename: lc.Error.Filename,
			Format:   lc.Error.Format,
			Custom:   lc.Error.Custom,
			Rotate:   lc.Error.Rotate,
			Keep:     lc.Error.Keep,
			Compress: lc.Compress,
		},
		Audit: logging.AuditFileConfig{
			FileConfig: logging.FileConfig{
				Enabled:  lc.Audit.Enabled,
				Filename: lc.Audit.Filename,
				Format:   lc.Audit.Format,
				Custom:   lc.Audit.Custom,
				Rotate:   lc.Audit.Rotate,
				Keep:     lc.Audit.Keep,
				Compress: auditCompress,
			},
		},
		Security: logging.FileConfig{
			Enabled:  true,
			Filename: lc.Security.Filename,
			Format:   lc.Security.Format,
			Custom:   lc.Security.Custom,
			Rotate:   lc.Security.Rotate,
			Keep:     lc.Security.Keep,
			Compress: lc.Compress,
		},
		Debug: logging.FileConfig{
			Enabled:  lc.Debug.Enabled,
			Filename: lc.Debug.Filename,
			Format:   lc.Debug.Format,
			Custom:   lc.Debug.Custom,
			Rotate:   lc.Debug.Rotate,
			Keep:     lc.Debug.Keep,
			Compress: lc.Compress,
		},
	}
	return result
}

func toRuntimeLoggingConfig(settings config.ServerSettings, configDir string) logging.LogManagerConfig {
	result := toLoggingConfig(settings.Logging)
	loki := settings.Metrics.Loki
	syslog := settings.Logging.Syslog
	result.Remote = logging.RemoteConfig{
		Loki:    logging.LokiConfig{Enabled: loki.Enabled, Debug: loki.Debug, URL: loki.URL, Tenant: loki.Tenant, Environment: loki.Environment, Token: loki.Token.Push, Username: loki.Username, Password: loki.Password},
		Syslog:  logging.SyslogConfig{Enabled: syslog.Enabled, ForwardDebug: syslog.ForwardDebug, TLSVerifyPeer: syslog.TLSVerifyPeer, Address: syslog.Address, Transport: syslog.Transport, AppName: syslog.AppName, Facility: int(syslog.Facility), ConfigDir: configDir, CAFile: syslog.TLSCAFile, ClientCertFile: syslog.TLSClientCertFile, ClientKeyFile: syslog.TLSClientKeyFile},
		Secrets: configuredRemoteSecrets(settings),
	}
	return result
}

func referencedConnectionTLSFiles(settings config.ServerSettings) []string {
	seen := make(map[string]struct{}, 6)
	var files []string
	for _, name := range []string{settings.Cache.TLSCA, settings.Cache.TLSCert, settings.Cache.TLSKey, settings.Logging.Syslog.TLSCAFile, settings.Logging.Syslog.TLSClientCertFile, settings.Logging.Syslog.TLSClientKeyFile} {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		files = append(files, name)
	}
	return files
}

func configuredRemoteSecrets(settings config.ServerSettings) []string {
	seen := make(map[string]struct{})
	var secrets []string
	var walk func(reflect.Value, bool)
	walk = func(value reflect.Value, secretContext bool) {
		if !value.IsValid() {
			return
		}
		for value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface {
			if value.IsNil() {
				return
			}
			value = value.Elem()
		}
		switch value.Kind() {
		case reflect.Struct:
			typeOf := value.Type()
			for index := 0; index < value.NumField(); index++ {
				fieldName := strings.ToLower(strings.ReplaceAll(typeOf.Field(index).Name, "_", ""))
				isSecret := secretContext || strings.Contains(fieldName, "token") || strings.Contains(fieldName, "password") || strings.Contains(fieldName, "secret") || strings.Contains(fieldName, "credential") || strings.Contains(fieldName, "apikey") || fieldName == "encryptionkey" || fieldName == "username"
				walk(value.Field(index), isSecret)
			}
		case reflect.Slice, reflect.Array:
			for index := 0; index < value.Len(); index++ {
				walk(value.Index(index), secretContext)
			}
		case reflect.String:
			if secretContext {
				secret := strings.TrimSpace(value.String())
				if secret != "" {
					if _, ok := seen[secret]; !ok {
						seen[secret] = struct{}{}
						secrets = append(secrets, secret)
					}
				}
			}
		}
	}
	walk(reflect.ValueOf(settings), false)
	for _, raw := range []string{settings.Database.URL, settings.Cache.URL} {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.User == nil {
			continue
		}
		if username := parsed.User.Username(); username != "" {
			if _, ok := seen[username]; !ok {
				seen[username] = struct{}{}
				secrets = append(secrets, username)
			}
		}
		if password, ok := parsed.User.Password(); ok && password != "" {
			if _, found := seen[password]; !found {
				seen[password] = struct{}{}
				secrets = append(secrets, password)
			}
		}
	}
	return secrets
}

// toSSLConfig bridges config.SSLConfig (server.yml's `server.ssl` schema) to
// ssl.SSLManagerConfig, the SSL/Let's Encrypt subsystem's own shape. certPath is the
// on-disk directory the ssl package uses for both the autocert cache and
// manually-placed certificates (paths.GetSSLDir), never a config value.
// encryptionKey is server.security.encryption_key, used to decrypt
// cfg.LetsEncrypt.DNSCredentials (per-value enc:v1 entries) into the
// plaintext provider credential map the ssl package needs, per AI.md PART 15
// "Provider Credential Storage". If decryption fails, the failure is logged
// and DNSCredentials is left empty rather than aborting startup.
func toSSLConfig(cfg config.SSLConfig, encryptionKey string, certPath string) ssl.SSLManagerConfig {
	var dnsCreds map[string]string
	if len(cfg.LetsEncrypt.DNSCredentials) > 0 {
		decrypted, err := ssl.DecryptDNSCredentialsMap(encryptionKey, cfg.LetsEncrypt.DNSCredentials)
		if err != nil {
			log.Printf("Warning: failed to decrypt dns-01 provider credentials: %v", err)
		} else {
			dnsCreds = decrypted
		}
	}

	return ssl.SSLManagerConfig{
		Enabled:  cfg.Enabled,
		CertPath: certPath,
		LetsEncrypt: ssl.LetsEncryptConfig{
			Enabled:        cfg.LetsEncrypt.Enabled,
			Email:          cfg.LetsEncrypt.Email,
			Challenge:      ssl.ParseChallenge(cfg.LetsEncrypt.Challenge),
			Staging:        cfg.LetsEncrypt.Staging,
			DNSProvider:    cfg.LetsEncrypt.DNSProvider,
			DNSCredentials: dnsCreds,
		},
	}
}

// buildSchedulerDeps constructs every subsystem registerSchedulerTasks needs.
// blockStore is passed in rather than constructed here so the live server
// path can share the exact instance the HTTP middleware enforces against
// (see server.Server.BlockStore) — the CLI-only scheduler path constructs
// its own standalone store instead, since it has no running server to share
// with. listenPort is used only to build the self health-check URL; it may
// be empty in the CLI-only path, in which case healthcheck_self becomes a
// no-op. torMgr is constructed once by the caller (so the exact same
// *tor.TorManager instance can also be shared with server.NewServer(), letting
// /server/healthz report the live Tor state) and simply attached here.
func buildSchedulerDeps(cfg *config.ApplicationConfig, configDir, dataDir, logsDir string, startedElevated bool, database db.Handle, geoipSvc *geoip.GeoIPService, blockStore *server.BlockStore, listenPort string, torMgr *tor.TorManager, logManager *logging.LogManager) schedulerDeps {
	deps := schedulerDeps{
		db:              database,
		geoipSvc:        geoipSvc,
		blockStore:      blockStore,
		fqdn:            cfg.Server.FQDN,
		torMgr:          torMgr,
		configDir:       configDir,
		dataDir:         dataDir,
		logsDir:         logsDir,
		backupDir:       paths.GetBackupDir(backupDirOverride, dataDir),
		startedElevated: startedElevated,
	}

	securityDir := filepath.Join(dataDir, "security")
	if cveSvc, err := cve.NewCVEService(securityDir, cfg.Server.CVE.APIKey); err != nil {
		log.Printf("Warning: CVE service unavailable: %v", err)
	} else {
		deps.cveSvc = cveSvc
	}
	if err := server.RegisterHealthCheck("cve_nvd", false, func() string {
		if deps.cveSvc == nil {
			return "error"
		}
		return deps.cveSvc.HealthStatus(72*time.Hour, time.Now())
	}); err != nil {
		log.Printf("Warning: failed to register NVD health check: %v", err)
	}
	if cfg.Data.Trivy.Enabled {
		if trivySvc, err := trivy.NewService(securityDir, cfg.Data.Trivy.Source); err != nil {
			log.Printf("Warning: Trivy database unavailable: %v", err)
		} else {
			deps.trivySvc = trivySvc
		}
		if err := server.RegisterHealthCheck("trivy_db", false, func() string {
			if deps.trivySvc == nil {
				return "error"
			}
			return deps.trivySvc.HealthStatus(72*time.Hour, time.Now())
		}); err != nil {
			log.Printf("Warning: failed to register Trivy health check: %v", err)
		}
	}

	deps.logMgr = logManager
	if deps.logMgr == nil {
		deps.logMgr = logging.NewLogManager(logsDir, toLoggingConfig(cfg.Server.Logging))
	}
	if err := refreshDNSCredentialsValidationState(database, cfg); err != nil {
		log.Printf("Warning: failed to refresh DNS credential validation state: %v", err)
	}

	sslCfg := toSSLConfig(cfg.Server.SSL, cfg.Server.Security.EncryptionKey, paths.GetSSLDir(ProjectName))
	if sslCfg.LetsEncrypt.Challenge == "dns-01" && sslCfg.LetsEncrypt.DNSProvider != "" {
		if err := ssl.ValidateDNSProviderCredentials(sslCfg.LetsEncrypt.DNSProvider, sslCfg.LetsEncrypt.DNSCredentials); err != nil {
			log.Printf("Warning: dns-01 provider %q credentials invalid: %v", sslCfg.LetsEncrypt.DNSProvider, err)
		} else {
			log.Printf("dns-01 provider %q credentials validated", sslCfg.LetsEncrypt.DNSProvider)
		}
	}

	sslMgr := ssl.NewSSLManager(sslCfg)
	if cfg.Server.SSL.Enabled && cfg.Server.SSL.LetsEncrypt.Enabled && cfg.Server.FQDN != "" {
		if _, err := sslMgr.GetTLSConfig([]string{cfg.Server.FQDN}); err != nil {
			log.Printf("Warning: Let's Encrypt initialization failed: %v", err)
		} else if cfg.Server.SSL.LetsEncrypt.Challenge == "dns-01" {
			if err := recordDNSCredentialsValidated(database, cfg, time.Now().UTC()); err != nil {
				log.Printf("Warning: failed to persist DNS credential validation time: %v", err)
			}
		}
	}
	deps.sslMgr = sslMgr

	if listenPort != "" {
		deps.healthURL = fmt.Sprintf("http://127.0.0.1:%s/server/healthz", listenPort)
	}

	return deps
}

// registerSchedulerTasks wires the configured built-in tasks from AI.md PART 18.
func registerSchedulerTasks(sched *scheduler.Scheduler, cfg *config.ApplicationConfig, deps schedulerDeps) {
	tasks := cfg.Server.Scheduler.Tasks
	taskTimeout := func(id string) time.Duration {
		value := ""
		switch id {
		case "ssl_renewal":
			value = tasks.SSLRenewal.Timeout
		case "geoip_update":
			value = tasks.GeoIPUpdate.Timeout
		case "public_ip_refresh":
			value = tasks.PublicIPRefresh.Timeout
		case "blocklist_update":
			value = tasks.BlocklistUpdate.Timeout
		case "cve_update":
			value = tasks.CVEUpdate.Timeout
		case "update_check":
			value = tasks.UpdateCheck.Timeout
		case "disk_check":
			value = tasks.DiskCheck.Timeout
		case "database_check":
			value = tasks.DatabaseCheck.Timeout
		case "token_cleanup":
			value = tasks.TokenCleanup.Timeout
		case "log_rotation":
			value = tasks.LogRotation.Timeout
		case "backup_daily":
			value = tasks.Backup.Timeout
		case "backup_hourly":
			value = tasks.BackupHourly.Timeout
		case "healthcheck_self":
			value = tasks.HealthCheck.Timeout
		case "tor_health":
			value = tasks.TorHealth.Timeout
		case "cookie_key_rotation":
			value = tasks.CookieKeyRotation.Timeout
		case "keyserver_retry":
			value = tasks.KeyserverRetry.Timeout
		case "security_cleanup":
			value = tasks.SecurityCleanup.Timeout
		case "ip_block_cleanup":
			value = tasks.IPBlockCleanup.Timeout
		case "health_probe":
			value = tasks.HealthProbe.Timeout
		case "i2p_health":
			value = tasks.I2PHealth.Timeout
		}
		timeout, err := time.ParseDuration(value)
		if err != nil || timeout <= 0 {
			return time.Hour
		}
		return timeout
	}

	mustRegister := func(id, name, schedule string, enabledDefault, retryOnFail bool, retryDelayStr string, handler func(context.Context) error, locations ...*time.Location) {
		retryDelay := time.Minute * 5
		if retryDelayStr != "" {
			if d, err := time.ParseDuration(retryDelayStr); err == nil && d > 0 {
				retryDelay = d
			}
		}
		// Wrap every task handler with a generic scheduler_error notification
		// (AI.md PART 17/18). A more specific event (backup_failed,
		// ssl_renewal_failed) suppresses this duplicate by wrapping its own
		// returned error with notify.ErrSuppressScheduler.
		wrapped := func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			err := handler(ctx)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil && !errors.Is(err, notify.ErrSuppressScheduler) {
				nextRun := ""
				if next := sched.NextRun(id); !next.IsZero() {
					nextRun = next.Format(time.RFC1123)
				}
				if sendErr := notify.Send(cfg, deps.configDir, "scheduler_error", notifyRecipient(cfg), map[string]string{
					"task_id":   id,
					"task_name": name,
					"error":     err.Error(),
					"next_run":  nextRun,
				}); sendErr != nil {
					log.Printf("Warning: failed to send scheduler_error notification email: %v", sendErr)
				}
			}
			return err
		}
		var err error
		if len(locations) > 0 {
			err = sched.RegisterTaskWithLocationContext(id, name, schedule, enabledDefault, retryOnFail, retryDelay, locations[0], wrapped, taskTimeout(id))
		} else {
			err = sched.RegisterTaskContext(id, name, schedule, enabledDefault, retryOnFail, retryDelay, wrapped, taskTimeout(id))
		}
		if err != nil {
			log.Printf("scheduler: failed to register task %q: %v", id, err)
		}
	}

	mustRegister("geoip_update", "GeoIP database update", tasks.GeoIPUpdate.Schedule,
		tasks.GeoIPUpdate.Enabled, tasks.GeoIPUpdate.RetryOnFail, tasks.GeoIPUpdate.RetryDelay,
		func(ctx context.Context) error {
			if deps.geoipSvc == nil {
				return fmt.Errorf("geoip service unavailable")
			}
			updateErr := deps.geoipSvc.UpdateDatabasesContext(ctx)
			server.RefreshHealthChecks()
			return updateErr
		})

	mustRegister("public_ip_refresh", "Public IP refresh", tasks.PublicIPRefresh.Schedule,
		tasks.PublicIPRefresh.Enabled, tasks.PublicIPRefresh.RetryOnFail, tasks.PublicIPRefresh.RetryDelay,
		func(ctx context.Context) error {
			urlvars.RefreshPublicIPs(ctx)
			return nil
		})

	mustRegister("blocklist_update", "IP blocklist update", tasks.BlocklistUpdate.Schedule,
		tasks.BlocklistUpdate.Enabled, tasks.BlocklistUpdate.RetryOnFail, tasks.BlocklistUpdate.RetryDelay,
		func(ctx context.Context) error {
			if deps.blockStore == nil {
				return fmt.Errorf("blocklist store unavailable")
			}
			if !cfg.Server.Security.Blocklists.AutoUpdate {
				return nil
			}
			updateErr := server.UpdateConfiguredBlocklistsContext(ctx, deps.blockStore, filepath.Join(deps.dataDir, "security"), cfg.Server.Security.Blocklists, false)
			server.RefreshHealthChecks()
			return updateErr
		})

	mustRegister("cve_update", "CVE database update", tasks.CVEUpdate.Schedule,
		tasks.CVEUpdate.Enabled, tasks.CVEUpdate.RetryOnFail, tasks.CVEUpdate.RetryDelay,
		func(ctx context.Context) error {
			if deps.cveSvc == nil {
				return fmt.Errorf("cve service unavailable")
			}
			updateErr := deps.cveSvc.UpdateCVEFeedContext(ctx)
			if deps.trivySvc != nil {
				updateErr = errors.Join(updateErr, deps.trivySvc.UpdateContext(ctx))
			}
			server.RefreshHealthChecks()
			return updateErr
		})

	mustRegister("health_dataset_refresh", "Refresh data set health checks", "@every 1m", true, true, "1m", func(ctx context.Context) error {
		server.RefreshHealthChecks()
		return nil
	})

	mustRegister("update_check", "Update check", tasks.UpdateCheck.Schedule,
		tasks.UpdateCheck.Enabled, tasks.UpdateCheck.RetryOnFail, tasks.UpdateCheck.RetryDelay,
		func(ctx context.Context) error {
			return runScheduledUpdateCheckWithContext(ctx, cfg, deps.configDir, deps.dataDir, deps.logsDir, deps.startedElevated, &http.Client{Timeout: 30 * time.Second})
		})

	mustRegister("disk_check", "Disk space low check", tasks.DiskCheck.Schedule,
		tasks.DiskCheck.Enabled, tasks.DiskCheck.RetryOnFail, tasks.DiskCheck.RetryDelay,
		func(ctx context.Context) error {
			return runDiskLowCheckContext(ctx, cfg, deps.configDir, []string{deps.dataDir, deps.logsDir, deps.backupDir}, time.Now())
		})

	mustRegister("database_check", "Database connection probe", tasks.DatabaseCheck.Schedule,
		tasks.DatabaseCheck.Enabled, tasks.DatabaseCheck.RetryOnFail, tasks.DatabaseCheck.RetryDelay,
		func(ctx context.Context) error {
			return runDatabaseConnectionCheckContext(ctx, deps.db, cfg, deps.configDir, time.Now())
		})

	mustRegister("token_cleanup", "Expired token cleanup", tasks.TokenCleanup.Schedule,
		tasks.TokenCleanup.Enabled, tasks.TokenCleanup.RetryOnFail, tasks.TokenCleanup.RetryDelay,
		func(ctx context.Context) error {
			if err := server.CleanupExpiredContactChallengesContext(ctx, deps.db, time.Now()); err != nil {
				return err
			}
			return server.CleanupOwnerTokenDataContext(ctx, deps.db, cfg.Server.Tokens.IdlePurgeDays, time.Now())
		})

	mustRegister("security_cleanup", "Security report and retired PGP key cleanup", tasks.SecurityCleanup.Schedule,
		tasks.SecurityCleanup.Enabled, tasks.SecurityCleanup.RetryOnFail, tasks.SecurityCleanup.RetryDelay,
		func(ctx context.Context) error {
			return CleanupSecurityReportsContext(ctx, deps.db, deps.configDir, time.Now().UTC(), cfg.Server.Security.Reports.RetentionDays)
		})

	mustRegister("cookie_key_rotation", "Cookie signing key rotation", tasks.CookieKeyRotation.Schedule,
		tasks.CookieKeyRotation.Enabled, tasks.CookieKeyRotation.RetryOnFail, tasks.CookieKeyRotation.RetryDelay,
		func(ctx context.Context) error {
			if deps.db == nil || deps.logMgr == nil {
				return fmt.Errorf("cookie key rotation dependencies unavailable")
			}
			_, err := rotateCookieSigningKey(ctx, deps.db, deps.logMgr, time.Now().UTC())
			return err
		})

	mustRegister("keyserver_retry", "PGP keyserver retry", tasks.KeyserverRetry.Schedule,
		tasks.KeyserverRetry.Enabled, tasks.KeyserverRetry.RetryOnFail, tasks.KeyserverRetry.RetryDelay,
		func(ctx context.Context) error {
			return retryPendingPGPKeyserversContext(ctx, deps.db, deps.configDir, cfg.Web.Security.Keyservers, deps.logMgr, time.Now().UTC())
		})

	mustRegister("ip_block_cleanup", "Expired IP block cleanup", tasks.IPBlockCleanup.Schedule,
		tasks.IPBlockCleanup.Enabled, tasks.IPBlockCleanup.RetryOnFail, tasks.IPBlockCleanup.RetryDelay,
		func(ctx context.Context) error {
			if deps.blockStore == nil {
				return fmt.Errorf("IP block store unavailable")
			}
			deps.blockStore.ReleaseExpired(server.NewAllowlistLookup(cfg.Server.Security.Allowlist))
			return nil
		})

	mustRegister("health_probe", "Application health probe", tasks.HealthProbe.Schedule,
		tasks.HealthProbe.Enabled, tasks.HealthProbe.RetryOnFail, tasks.HealthProbe.RetryDelay,
		func(ctx context.Context) error {
			server.RefreshHealthChecks()
			return nil
		})

	mustRegister("log_rotation", "Log rotation", tasks.LogRotation.Schedule,
		tasks.LogRotation.Enabled, tasks.LogRotation.RetryOnFail, tasks.LogRotation.RetryDelay,
		func(ctx context.Context) error {
			if deps.logMgr == nil {
				return fmt.Errorf("log manager unavailable")
			}
			return deps.logMgr.Rotate()
		}, time.UTC)

	mustRegister("backup_daily", "Daily backup", cfg.Server.Scheduler.Tasks.Backup.Schedule,
		cfg.Server.Scheduler.Tasks.Backup.Enabled, cfg.Server.Scheduler.Tasks.Backup.RetryOnFail, cfg.Server.Scheduler.Tasks.Backup.RetryDelay,
		func(ctx context.Context) error {
			return createBackupContext(ctx, "", false, false, false)
		})

	mustRegister("backup_hourly", "Hourly incremental backup", tasks.BackupHourly.Schedule,
		tasks.BackupHourly.Enabled, tasks.BackupHourly.RetryOnFail, tasks.BackupHourly.RetryDelay,
		func(ctx context.Context) error {
			return createIncrementalBackupAtContext(ctx, "hourly", time.Now().UTC())
		})

	mustRegister("ssl_renewal", "SSL certificate renewal", tasks.SSLRenewal.Schedule,
		tasks.SSLRenewal.Enabled, tasks.SSLRenewal.RetryOnFail, tasks.SSLRenewal.RetryDelay,
		func(ctx context.Context) error {
			if deps.sslMgr == nil || deps.fqdn == "" {
				return nil
			}
			renewed, err := deps.sslMgr.RenewIfNeededContext(ctx, []string{deps.fqdn})
			if err != nil {
				expiryDate := ""
				expiresIn := ""
				if expiry, expErr := deps.sslMgr.CertificateExpiry(deps.fqdn); expErr == nil {
					expiryDate = expiry.Format(time.RFC1123)
					expiresIn = fmt.Sprintf("%d", int(time.Until(expiry).Hours()/24))
				}
				nextRetry := ""
				if next := sched.NextRun("ssl_renewal"); !next.IsZero() {
					nextRetry = next.Format(time.RFC1123)
				}
				if sendErr := notify.Send(cfg, deps.configDir, "ssl_renewal_failed", notifyRecipient(cfg), map[string]string{
					"fqdn":        deps.fqdn,
					"error":       err.Error(),
					"expiry_date": expiryDate,
					"expires_in":  expiresIn,
					"next_retry":  nextRetry,
				}); sendErr != nil {
					log.Printf("Warning: failed to send ssl_renewal_failed notification email: %v", sendErr)
				}
				return fmt.Errorf("%w: %w", err, notify.ErrSuppressScheduler)
			}

			if renewed {
				if cfg.Server.SSL.LetsEncrypt.Challenge == "dns-01" {
					if err := recordDNSCredentialsValidated(deps.db, cfg, time.Now().UTC()); err != nil {
						log.Printf("Warning: failed to persist DNS credential validation time: %v", err)
					}
				}
				if setErr := config.SetSSLLastExpiryWarningDays(0); setErr != nil {
					log.Printf("Warning: failed to reset ssl expiry warning state: %v", setErr)
				}
				validUntil := ""
				if expiry, expErr := deps.sslMgr.CertificateExpiry(deps.fqdn); expErr == nil {
					validUntil = expiry.Format(time.RFC1123)
				}
				if sendErr := notify.Send(cfg, deps.configDir, "ssl_renewed", notifyRecipient(cfg), map[string]string{
					"fqdn":        deps.fqdn,
					"valid_until": validUntil,
				}); sendErr != nil {
					log.Printf("Warning: failed to send ssl_renewed notification email: %v", sendErr)
				}
				return nil
			}

			expiry, expErr := deps.sslMgr.CertificateExpiry(deps.fqdn)
			if expErr != nil {
				return nil
			}
			daysLeft := int(time.Until(expiry).Hours() / 24)
			thresholds := []int{30, 14, 7, 3, 1}
			lastWarned := cfg.Server.SSL.LastExpiryWarningDays
			for _, threshold := range thresholds {
				if daysLeft > threshold {
					continue
				}
				if lastWarned != 0 && lastWarned <= threshold {
					break
				}
				log.Printf("SSL certificate for %s expires in %d day(s) (%s)", deps.fqdn, daysLeft, expiry.Format(time.RFC1123))
				if threshold <= 7 {
					if sendErr := notify.Send(cfg, deps.configDir, "ssl_expiring", notifyRecipient(cfg), map[string]string{
						"fqdn":        deps.fqdn,
						"expires_in":  fmt.Sprintf("%d", daysLeft),
						"expiry_date": expiry.Format(time.RFC1123),
					}); sendErr != nil {
						log.Printf("Warning: failed to send ssl_expiring notification email: %v", sendErr)
					}
				}
				if setErr := config.SetSSLLastExpiryWarningDays(threshold); setErr != nil {
					log.Printf("Warning: failed to persist ssl expiry warning state: %v", setErr)
				}
				break
			}
			return nil
		})

	mustRegister("healthcheck_self", "Self health check", tasks.HealthCheck.Schedule,
		tasks.HealthCheck.Enabled, tasks.HealthCheck.RetryOnFail, tasks.HealthCheck.RetryDelay,
		func(ctx context.Context) error {
			if deps.healthURL == "" {
				return nil
			}
			client := &http.Client{Timeout: 10 * time.Second}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, deps.healthURL, nil)
			if err != nil {
				return fmt.Errorf("self health check request failed: %w", err)
			}
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("self health check failed: %w", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("self health check returned status %d", resp.StatusCode)
			}
			return nil
		})

	mustRegister("tor_health", "Tor hidden service health check", tasks.TorHealth.Schedule,
		tasks.TorHealth.Enabled, tasks.TorHealth.RetryOnFail, tasks.TorHealth.RetryDelay,
		func(ctx context.Context) error {
			if deps.torMgr == nil || !deps.torMgr.IsTorEnabled() {
				return nil
			}
			return deps.torMgr.HealthCheck()
		})
	if cfg.Server.I2P.Enabled {
		mustRegister("i2p_health", "I2P eepsite health check", tasks.I2PHealth.Schedule,
			tasks.I2PHealth.Enabled, tasks.I2PHealth.RetryOnFail, tasks.I2PHealth.RetryDelay, func(ctx context.Context) error {
				if deps.i2pMgr == nil {
					return fmt.Errorf("I2P manager is unavailable")
				}
				return deps.i2pMgr.HealthCheck()
			})
	}
}

func runDiskLowCheckContext(ctx context.Context, cfg *config.ApplicationConfig, configDir string, directories []string, now time.Time) error {
	settings := cfg.Server.Notifications.DiskLow
	if !settings.Enabled {
		return nil
	}
	type volumeUsage struct {
		path        string
		usedPercent int
		free        uint64
		total       uint64
	}
	volumes := make(map[string]volumeUsage)
	for _, directory := range directories {
		if err := ctx.Err(); err != nil {
			return err
		}
		if directory == "" {
			continue
		}
		total, free, err := backup.DiskUsage(directory)
		if err != nil {
			return fmt.Errorf("measure filesystem for %q: %w", directory, err)
		}
		if total == 0 {
			continue
		}
		key, err := diskVolumeKey(directory, total, free)
		if err != nil {
			return fmt.Errorf("identify filesystem for %q: %w", directory, err)
		}
		if _, exists := volumes[key]; exists {
			continue
		}
		used := total - free
		volumes[key] = volumeUsage{path: directory, usedPercent: int((used*100 + total/2) / total), free: free, total: total}
	}
	repeat, err := time.ParseDuration(settings.Repeat)
	if err != nil || repeat <= 0 {
		repeat = 24 * time.Hour
	}
	for key, usage := range volumes {
		diskLowState.Lock()
		lastNotice, notified := diskLowState.volumes[key]
		if usage.usedPercent <= settings.ThresholdPercent-5 {
			if notified {
				delete(diskLowState.volumes, key)
				diskLowState.Unlock()
				slog.Info("Disk space recovered", "path", usage.path, "used_percent", usage.usedPercent, "threshold_percent", settings.ThresholdPercent)
				continue
			}
			diskLowState.Unlock()
			continue
		}
		if usage.usedPercent < settings.ThresholdPercent || notified && now.Sub(lastNotice) < repeat {
			diskLowState.Unlock()
			continue
		}
		diskLowState.volumes[key] = now
		diskLowState.Unlock()
		slog.Warn("Disk space low", "path", usage.path, "used_percent", usage.usedPercent, "free_bytes", usage.free, "threshold_percent", settings.ThresholdPercent)
		vars := notify.GlobalVars(cfg)
		vars["path"] = usage.path
		vars["used_percent"] = strconv.Itoa(usage.usedPercent)
		vars["free"] = humanBytes(usage.free)
		vars["threshold_percent"] = strconv.Itoa(settings.ThresholdPercent)
		if sendErr := notify.Send(cfg, configDir, "disk_low", notifyRecipient(cfg), vars); sendErr != nil {
			log.Printf("Warning: failed to send disk_low notification email: %v", sendErr)
		}
	}
	return nil
}

func runDatabaseConnectionCheck(database db.Handle, cfg *config.ApplicationConfig, configDir string, now time.Time) error {
	return runDatabaseConnectionCheckContext(context.Background(), database, cfg, configDir, now)
}

func runDatabaseConnectionCheckContext(parent context.Context, database db.Handle, cfg *config.ApplicationConfig, configDir string, now time.Time) error {
	settings := cfg.Server.Notifications.DatabaseError
	if !settings.Enabled {
		return nil
	}
	if mirror, ok := database.(interface{ MirrorStatus() db.MirrorStatus }); ok {
		switch mirror.MirrorStatus() {
		case db.MirrorStatusDegraded, db.MirrorStatusReplaying, db.MirrorStatusSyncing:
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	probeErr := db.HealthProbe(ctx, database)
	cancel()

	databaseErrorState.Lock()
	if probeErr == nil {
		recovered := databaseErrorState.failures > 0
		databaseErrorState.failures = 0
		databaseErrorState.since = time.Time{}
		databaseErrorState.lastNotification = time.Time{}
		databaseErrorState.Unlock()
		if recovered {
			slog.Info("Database connection recovered")
		}
		return nil
	}
	if databaseErrorState.failures == 0 {
		databaseErrorState.since = now
	}
	databaseErrorState.failures++
	failures := databaseErrorState.failures
	since := databaseErrorState.since
	repeat, err := time.ParseDuration(settings.Repeat)
	if err != nil || repeat <= 0 {
		repeat = 24 * time.Hour
	}
	shouldNotify := failures >= settings.Failures && (databaseErrorState.lastNotification.IsZero() || now.Sub(databaseErrorState.lastNotification) >= repeat)
	if shouldNotify {
		databaseErrorState.lastNotification = now
	}
	databaseErrorState.Unlock()
	if !shouldNotify {
		return nil
	}
	message := sanitizeDatabaseProbeError(probeErr, cfg.Server.Database.URL, cfg.Server.Database.Token)
	slog.Warn("Database connection problem", "failures", failures, "since", since.UTC().Format(time.RFC3339), "error", message)
	vars := notify.GlobalVars(cfg)
	vars["error"] = message
	vars["since"] = since.UTC().Format(time.RFC3339)
	if sendErr := notify.Send(cfg, configDir, "database_error", notifyRecipient(cfg), vars); sendErr != nil {
		log.Printf("Warning: failed to send database_error notification email: %v", sendErr)
	}
	return nil
}

func configureDatabaseMirrorObservability(ctx context.Context, store *db.Store, cfg *config.ApplicationConfig, configDir string, logManager *logging.LogManager) {
	if store == nil || logManager == nil {
		return
	}
	var stateMu sync.Mutex
	var outageSince time.Time
	var lastError string
	var outageActive bool
	var lastNotification time.Time
	var conflictsAtOutage int64
	writeDegraded := func(errText string, now time.Time, sendNotification bool) {
		if errText == "" {
			errText = "connection failed"
		}
		errText = sanitizeDatabaseProbeError(errors.New(errText), cfg.Server.Database.URL, cfg.Server.Database.Token)
		line := fmt.Sprintf("Database degraded: the remote database is unreachable (%s); running from the local SQLite mirror. Fix the remote database now: writes are kept locally and synced when it returns.", errText)
		log.Printf("ERROR %s", line)
		_ = logManager.Error().Write("ERROR " + line)
		_ = logManager.Server().Write("ERROR " + line)
		if sendNotification {
			vars := notify.GlobalVars(cfg)
			vars["error"] = errText
			vars["since"] = now.UTC().Format(time.RFC3339)
			if err := notify.Send(cfg, configDir, "database_error", notifyRecipient(cfg), vars); err != nil {
				log.Printf("Warning: failed to send database_error notification email: %v", err)
			}
		}
	}
	handleStatus := func(change db.MirrorStatusChange) {
		now := time.Now()
		stateMu.Lock()
		switch change.Current {
		case db.MirrorStatusDegraded:
			if !outageActive {
				outageSince = now
				lastError = change.Error
				outageActive = true
				lastNotification = now
				conflictsAtOutage = store.SyncConflictCount()
				stateMu.Unlock()
				writeDegraded(change.Error, now, true)
				if err := logManager.WriteAudit(logging.AuditCategoryServer, fmt.Sprintf("event=database.degraded since=%q error=%q", now.UTC().Format(time.RFC3339), sanitizeDatabaseProbeError(errors.New(change.Error), cfg.Server.Database.URL, cfg.Server.Database.Token))); err != nil {
					log.Printf("Warning: could not write database.degraded audit event: %v", err)
				}
				return
			}
			stateMu.Unlock()
		case db.MirrorStatusHealthy:
			if !outageActive {
				stateMu.Unlock()
				return
			}
			since := outageSince
			duration := now.Sub(since).Round(time.Second)
			conflicts := store.SyncConflictCount() - conflictsAtOutage
			if conflicts < 0 {
				conflicts = 0
			}
			outageActive = false
			outageSince = time.Time{}
			lastNotification = time.Time{}
			stateMu.Unlock()
			line := fmt.Sprintf("Database connection recovered, mirror synced; degraded duration=%s conflicts=%d", duration, conflicts)
			log.Printf("INFO %s", line)
			_ = logManager.Server().Write("INFO " + line)
			replayed := store.LastSyncReplayedCount()
			if err := logManager.WriteAudit(logging.AuditCategoryServer, fmt.Sprintf("event=database.recovered since=%q duration=%q replayed=%d conflicts=%d", since.UTC().Format(time.RFC3339), duration.String(), replayed, conflicts)); err != nil {
				log.Printf("Warning: could not write database.recovered audit event: %v", err)
			}
			vars := notify.GlobalVars(cfg)
			vars["since"] = since.UTC().Format(time.RFC3339)
			vars["duration"] = duration.String()
			vars["replayed"] = strconv.FormatInt(replayed, 10)
			vars["conflicts"] = strconv.FormatInt(conflicts, 10)
			if err := notify.Send(cfg, configDir, "database_recovered", notifyRecipient(cfg), vars); err != nil {
				log.Printf("Warning: failed to send database_recovered notification email: %v", err)
			}
		default:
			stateMu.Unlock()
		}
	}
	store.SetMirrorStatusHandler(handleStatus)
	store.SetSyncConflictHandler(func(conflict db.SyncConflict) {
		line := fmt.Sprintf("event=database.sync_conflict table=%q row_key=%q local_updated_at=%q remote_updated_at=%q", conflict.Table, conflict.RowKey, conflict.LocalUpdatedAt, conflict.RemoteUpdatedAt)
		if err := logManager.WriteAudit(logging.AuditCategoryServer, line); err != nil {
			log.Printf("Warning: could not write database.sync_conflict audit event: %v", err)
		}
	})
	if store.MirrorStatus() == db.MirrorStatusDegraded {
		handleStatus(db.MirrorStatusChange{Previous: db.MirrorStatusUnavailable, Current: db.MirrorStatusDegraded, Error: store.LastMirrorError()})
	}
	go func() {
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				stateMu.Lock()
				active, since, errText := outageActive, outageSince, lastError
				shouldNotify := false
				if status := store.MirrorStatus(); status == db.MirrorStatusHealthy || status == db.MirrorStatusUnavailable {
					active = false
				}
				if active && errText == "" {
					errText = "connection failed"
				}
				repeat, err := time.ParseDuration(cfg.Server.Notifications.DatabaseError.Repeat)
				if err != nil || repeat <= 0 {
					repeat = 24 * time.Hour
				}
				if active && cfg.Server.Notifications.DatabaseError.Enabled && (lastNotification.IsZero() || now.Sub(lastNotification) >= repeat) {
					shouldNotify = true
					lastNotification = now
				}
				stateMu.Unlock()
				if active {
					writeDegraded(errText, since, shouldNotify)
				}
			}
		}
	}()
}

func sanitizeDatabaseProbeError(err error, databaseURL, token string) string {
	message := err.Error()
	if databaseURL != "" {
		message = strings.ReplaceAll(message, databaseURL, "[database endpoint]")
	}
	if token != "" {
		message = strings.ReplaceAll(message, token, "xxxxx")
	}
	return message
}

func diskVolumeKey(path string, total, free uint64) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	system := reflect.ValueOf(info.Sys())
	if system.Kind() == reflect.Pointer && !system.IsNil() {
		system = system.Elem()
	}
	if system.IsValid() && system.Kind() == reflect.Struct {
		device := system.FieldByName("Dev")
		if device.IsValid() && device.CanUint() {
			return fmt.Sprintf("device:%d", device.Uint()), nil
		}
	}
	if volume := filepath.VolumeName(path); volume != "" {
		return "volume:" + strings.ToLower(volume), nil
	}
	return fmt.Sprintf("capacity:%d:%d", total, free), nil
}

func humanBytes(value uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	size := float64(value)
	unit := 0
	for size >= 1024 && unit < len(units)-1 {
		size /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d %s", value, units[unit])
	}
	return fmt.Sprintf("%.1f %s", size, units[unit])
}

func printServiceHelp() {
	fmt.Println("Service Commands:")
	fmt.Println()
	fmt.Println("  --install   Install, enable, and start the system service")
	fmt.Println("  --uninstall Stop and remove the service and all server data after confirmation")
	fmt.Println("  start       Start the service")
	fmt.Println("  stop        Stop the service")
	fmt.Println("  restart     Restart the service")
	fmt.Println("  reload      Reload configuration")
	fmt.Println("  --disable   Stop and disable the service")
	fmt.Println("  --help      Show this help")
	fmt.Println()
	fmt.Println("Supported service managers:")
	fmt.Println("  Linux:   systemd, OpenRC, runit")
	fmt.Println("  macOS:   launchd")
	fmt.Println("  Windows: Windows Service Manager")
	fmt.Println("  BSD:     rc.d")
}

func printUpdateHelp(binaryName string) {
	fmt.Printf("%s update commands\n", binaryName)
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Printf("  %s --update [check|yes|branch {stable|beta|devel}|--help]\n", binaryName)
	fmt.Println()
	fmt.Println("Commands:")
	fmt.Println("  check                 Check for an available update")
	fmt.Println("  yes                   Download and install an available update")
	fmt.Println("  branch {stable|beta|devel}  Select the update channel (daily/rolling/dev/development alias devel)")
	fmt.Println("  --help                Show this help")
}

// promptBackupPassword interactively reads a password from the terminal via
// golang.org/x/term.ReadPassword, per binary-rules.md "NEVER accept a backup
// password via CLI flag — interactive prompt only". Returns "" (no error) on
// non-interactive stdin (piped/redirected), since encryption is optional
// unless compliance mode requires it — the caller enforces that gate.
func promptBackupPassword(prompt string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", nil
	}
	fmt.Fprint(os.Stderr, prompt)
	pw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("failed to read password: %w", err)
	}
	return string(pw), nil
}

// resolveBackupDir applies the --backup {backup_dir} > BACKUP_DIR env var >
// OS-standard default priority chain (AI.md PART 8: --backup SETS the
// backup directory; it does not run a backup — see --maintenance backup).
func resolveBackupDir() string {
	if resolvedBackupDir != "" {
		return resolvedBackupDir
	}
	dataDir := backupDataDir
	if dataDir == "" {
		_, dataDir, _ = paths.GetDefaultDirs(ProjectName)
	}
	return paths.GetBackupDir(backupDirOverride, dataDir)
}

func runDiskPressureCleanup(cleanup config.CleanupConfig, dataDir, backupDir string, logs *logging.LogManager, now time.Time, diskUsage func(string) (uint64, uint64, error)) (bool, error) {
	if dataDir == "" || diskUsage == nil {
		return false, fmt.Errorf("maintenance cleanup requires a data directory and disk-usage provider")
	}
	total, free, err := diskUsage(dataDir)
	if err != nil {
		return false, fmt.Errorf("check data filesystem usage: %w", err)
	}
	if total == 0 || free > total {
		return false, nil
	}
	usedPercent := float64(total-free) / float64(total) * 100
	if usedPercent <= float64(cleanup.DiskThreshold) {
		return false, nil
	}
	cutoff := now.Add(-time.Duration(cleanup.LogRetentionDays) * 24 * time.Hour)
	deletedLogs, logErr := logs.PruneRotatedBefore(cutoff)
	deletedTempFiles, tempErr := pruneProjectTempFiles(now.Add(-24*time.Hour), os.TempDir())
	var backupErr error
	if backupDir != "" {
		if info, statErr := os.Stat(backupDir); statErr == nil && info.IsDir() {
			_, backupErr = backup.ApplyRetention(backupDir, ProjectName, backup.RetentionConfig{MaxBackups: cleanup.BackupKeepCount})
		} else if statErr != nil && !os.IsNotExist(statErr) {
			backupErr = fmt.Errorf("inspect cached backup directory: %w", statErr)
		}
	}
	var freed uint64
	if afterTotal, afterFree, statErr := diskUsage(dataDir); statErr == nil && afterTotal == total && afterFree > free {
		freed = afterFree - free
	}
	log.Printf("Maintenance disk-pressure cleanup: usage=%.1f%% removed_rotated_logs=%d removed_temp_files=%d estimated_freed_bytes=%d", usedPercent, deletedLogs, deletedTempFiles, freed)
	return true, errors.Join(logErr, tempErr, backupErr)
}

// pruneProjectTempFiles removes only expired regular files inside this
// project's namespaced OS temp directories. Symlinks and directories are
// preserved so cleanup cannot escape the project temp namespace.
func pruneProjectTempFiles(cutoff time.Time, tempRoot string) (int, error) {
	orgRoot := filepath.Join(tempRoot, paths.OrgName)
	orgInfo, err := os.Lstat(orgRoot)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("inspect project temp namespace: %w", err)
	}
	if !orgInfo.IsDir() || orgInfo.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("project temp namespace is not a real directory")
	}

	entries, err := os.ReadDir(orgRoot)
	if err != nil {
		return 0, fmt.Errorf("read project temp namespace: %w", err)
	}
	removed := 0
	var cleanupErr error
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ProjectName+"-") || !entry.IsDir() {
			continue
		}
		dir := filepath.Join(orgRoot, entry.Name())
		info, statErr := os.Lstat(dir)
		if statErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("inspect project temp directory: %w", statErr))
			continue
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		walkErr := filepath.WalkDir(dir, func(file string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			fileInfo, infoErr := d.Info()
			if infoErr != nil {
				return infoErr
			}
			if !fileInfo.Mode().IsRegular() || !fileInfo.ModTime().Before(cutoff) {
				return nil
			}
			if removeErr := os.Remove(file); removeErr != nil {
				return removeErr
			}
			removed++
			return nil
		})
		if walkErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("prune project temp directory %q: %w", entry.Name(), walkErr))
		}
	}
	return removed, cleanupErr
}

func snapshotDatabaseForBackup(ctx context.Context, cfg config.DatabaseConfig, dataDir, destination string) error {
	store, err := db.OpenStoreWithDataDir(cfg, ProjectName, dataDir)
	if err != nil {
		return err
	}
	snapshotErr := store.Snapshot(ctx, destination)
	closeErr := store.Close()
	return errors.Join(snapshotErr, closeErr)
}

func backupDatabaseSnapshot(cfg config.DatabaseConfig, dataDir string) func(context.Context, string) error {
	if cfg.Driver == "libsql" || cfg.Driver == "turso" {
		return nil
	}
	return func(ctx context.Context, destination string) error {
		return snapshotDatabaseForBackup(ctx, cfg, dataDir, destination)
	}
}

func exportAppSecretsForBackup(ctx context.Context, cfg config.DatabaseConfig, dataDir string) ([]byte, error) {
	store, err := db.OpenStoreWithDataDir(cfg, ProjectName, dataDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = store.Close() }()
	rows, err := store.QueryContext(ctx, `SELECT name, value FROM app_secrets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	secrets := make(map[string]string)
	for rows.Next() {
		var name string
		var value []byte
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		secrets[name] = string(value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(secrets) == 0 {
		return nil, errors.New("app_secrets table is empty")
	}
	return json.Marshal(secrets)
}

func restoreAppSecrets(ctx context.Context, cfg config.DatabaseConfig, dataDir string, data []byte) error {
	var secrets map[string]string
	if err := json.Unmarshal(data, &secrets); err != nil || len(secrets) == 0 {
		return errors.New("backup app_secrets.json is invalid")
	}
	store, err := db.OpenStoreWithDataDir(cfg, ProjectName, dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	return store.WriteMapped(ctx, func(tx *sql.Tx, table func(string) string) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table("app_secrets")); err != nil {
			return err
		}
		for name, value := range secrets {
			if _, err := tx.ExecContext(ctx, `INSERT INTO `+table("app_secrets")+` (name, value) VALUES (?, ?)`, name, value); err != nil {
				return err
			}
		}
		return nil
	})
}

func prepareRemoteRestore(ctx context.Context, cfg config.DatabaseConfig, dataDir string, manifest *backup.Manifest, readArchiveFile func(string) ([]byte, error)) (backup.RestorePlan, error) {
	plan := backup.RestorePlan{ApplyAppSecrets: true}
	if cfg.Driver != "libsql" && cfg.Driver != "turso" {
		return plan, nil
	}
	store, err := db.OpenStoreWithDataDir(cfg, ProjectName, dataDir)
	if err != nil {
		return backup.RestorePlan{}, err
	}
	defer func() { _ = store.Close() }()
	empty, err := remoteDatabaseIsEmpty(ctx, store)
	if err != nil {
		return backup.RestorePlan{}, err
	}
	plan.ApplyAppSecrets = empty

	archivedSecretsBytes, err := readArchiveFile("data/db/app_secrets.json")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return backup.RestorePlan{}, err
	}
	var archivedSecrets map[string]string
	if len(archivedSecretsBytes) > 0 {
		if err := json.Unmarshal(archivedSecretsBytes, &archivedSecrets); err != nil {
			return backup.RestorePlan{}, err
		}
	}
	var liveInstallationSecret string
	if err := store.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE name = 'installation_secret'`).Scan(&liveInstallationSecret); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return backup.RestorePlan{}, err
	}
	archivedInstallationSecret := archivedSecrets["installation_secret"]
	installationSecretMismatch := liveInstallationSecret != "" && archivedInstallationSecret != "" && subtle.ConstantTimeCompare([]byte(liveInstallationSecret), []byte(archivedInstallationSecret)) != 1

	var liveFingerprint string
	if err := store.QueryRowContext(ctx, `SELECT fingerprint FROM pgp_metadata WHERE id = 1`).Scan(&liveFingerprint); err != nil && !errors.Is(err, sql.ErrNoRows) && !isMissingDatabaseTableError(err) {
		return backup.RestorePlan{}, err
	}
	var archivedFingerprint string
	archivedPublic, err := readArchiveFile("config/security/pgp.pub.asc")
	if err == nil {
		archivedFingerprint, err = pgp.Fingerprint(archivedPublic)
		if err != nil {
			return backup.RestorePlan{}, fmt.Errorf("read archived PGP fingerprint: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return backup.RestorePlan{}, err
	}
	pgpFingerprintMismatch := liveFingerprint != "" && archivedFingerprint != "" && liveFingerprint != archivedFingerprint
	if !empty && (installationSecretMismatch || pgpFingerprintMismatch) {
		mismatch := "installation_secret"
		if pgpFingerprintMismatch && !installationSecretMismatch {
			mismatch = "pgp_fingerprint"
		} else if pgpFingerprintMismatch {
			mismatch = "installation_secret,pgp_fingerprint"
		}
		log.Printf("WARN restore.key_material_kept mismatch=%s", mismatch)
		plan.ApplyAppSecrets = false
		plan.SkipPaths = []string{"config/security/pgp."}
	}
	if empty && manifest.SourceDriver == "sqlite" {
		if _, err := readArchiveFile("data/db/sqlite/server.db"); err == nil {
			plan.SeedSQLite = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return backup.RestorePlan{}, err
		}
	}
	return plan, nil
}

func remoteDatabaseIsEmpty(ctx context.Context, store *db.Store) (bool, error) {
	for _, table := range []string{"api_tokens", "captcha_challenges", "compliance_events", "owner_cookie_migrations", "owners", "pgp_metadata", "pgp_rotation_journal", "rate_limits", "scheduler_history", "scheduler_tasks", "security_reports", "security_thanks", "server_state"} {
		var hasRows bool
		query := `SELECT EXISTS(SELECT 1 FROM ` + table + ` LIMIT 1)`
		if err := store.QueryRowContext(ctx, query).Scan(&hasRows); err != nil {
			if isMissingDatabaseTableError(err) {
				continue
			}
			return false, fmt.Errorf("inspect remote database table %q: %w", table, err)
		}
		if hasRows {
			return false, nil
		}
	}
	var hasAdditionalSecrets bool
	if err := store.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM app_secrets WHERE name NOT IN ('installation_secret', 'cookie_signing_key', 'csrf_token_secret') LIMIT 1)`).Scan(&hasAdditionalSecrets); err != nil {
		return false, err
	}
	return !hasAdditionalSecrets, nil
}

func isMissingDatabaseTableError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such table") || strings.Contains(message, "does not exist") || strings.Contains(message, "unknown table")
}

func seedRemoteDatabaseFromSQLite(ctx context.Context, cfg config.DatabaseConfig, dataDir string, snapshot []byte) error {
	tempDir, err := paths.CreateTempDir()
	if err != nil {
		return fmt.Errorf("prepare SQLite seed directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()
	snapshotPath := filepath.Join(tempDir, "server.db")
	if err := os.WriteFile(snapshotPath, snapshot, 0o600); err != nil {
		return fmt.Errorf("write temporary SQLite seed: %w", err)
	}
	source, err := sql.Open("sqlite", snapshotPath)
	if err != nil {
		return fmt.Errorf("open SQLite backup: %w", err)
	}
	defer func() { _ = source.Close() }()
	if err := source.PingContext(ctx); err != nil {
		return fmt.Errorf("read SQLite backup: %w", err)
	}
	store, err := db.OpenStoreWithDataDir(cfg, ProjectName, dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	empty, err := remoteDatabaseIsEmpty(ctx, store)
	if err != nil {
		return err
	}
	if !empty {
		return errors.New("remote database gained data during restore preparation; refusing SQLite seed")
	}
	rows, err := source.QueryContext(ctx, `SELECT name, sql FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return err
	}
	type tableSchema struct{ name, statement string }
	var schemas []tableSchema
	for rows.Next() {
		var schema tableSchema
		if err := rows.Scan(&schema.name, &schema.statement); err != nil {
			_ = rows.Close()
			return err
		}
		schemas = append(schemas, schema)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, schema := range schemas {
		if schema.statement == "" {
			continue
		}
		statement := strings.Replace(schema.statement, "CREATE TABLE ", "CREATE TABLE IF NOT EXISTS ", 1)
		if _, err := store.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("prepare remote table %q: %w", schema.name, err)
		}
		query := `SELECT * FROM ` + quoteSQLIdentifier(schema.name)
		sourceRows, err := source.QueryContext(ctx, query)
		if err != nil {
			return fmt.Errorf("read SQLite table %q: %w", schema.name, err)
		}
		columns, err := sourceRows.Columns()
		if err != nil {
			_ = sourceRows.Close()
			return err
		}
		quotedColumns := make([]string, len(columns))
		placeholders := make([]string, len(columns))
		for i, column := range columns {
			quotedColumns[i] = quoteSQLIdentifier(column)
			placeholders[i] = "?"
		}
		insert := `INSERT OR REPLACE INTO ` + quoteSQLIdentifier(schema.name) + ` (` + strings.Join(quotedColumns, ",") + `) VALUES (` + strings.Join(placeholders, ",") + `)`
		err = store.WriteMapped(ctx, func(tx *sql.Tx, table func(string) string) error {
			for sourceRows.Next() {
				values := make([]any, len(columns))
				valuePointers := make([]any, len(columns))
				for i := range values {
					valuePointers[i] = &values[i]
				}
				if err := sourceRows.Scan(valuePointers...); err != nil {
					return err
				}
				mappedInsert := strings.Replace(insert, quoteSQLIdentifier(schema.name), quoteSQLIdentifier(table(schema.name)), 1)
				if _, err := tx.ExecContext(ctx, mappedInsert, values...); err != nil {
					return err
				}
			}
			return sourceRows.Err()
		})
		closeErr := sourceRows.Close()
		if err != nil {
			return errors.Join(fmt.Errorf("seed remote table %q: %w", schema.name, err), closeErr)
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func quoteSQLIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// createBackup builds a backup archive via the src/backup package (AI.md
// PART 21) and applies retention afterward. An empty fileLocation resolves
// to {backup_dir}/{project}_backup_{date}.tar.gz[.enc], matching the
// scheduled-task naming convention. interactive controls whether a missing
// encryption password is prompted for (never for scheduled/non-TTY calls).
func createBackup(fileLocation string, interactive, includeSSL, includeData bool) error {
	return createBackupContext(context.Background(), fileLocation, interactive, includeSSL, includeData)
}

func createBackupContext(ctx context.Context, fileLocation string, interactive, includeSSL, includeData bool) error {
	configDir, dataDir, _ := paths.GetDefaultDirs(ProjectName)
	cfg := config.GetApplicationConfig()
	snapshotAt := time.Now().UTC()

	password := cfg.Server.Backup.EncryptionPassword
	if password == "" && interactive {
		var err error
		password, err = promptBackupPassword("Backup encryption password (leave blank for unencrypted): ")
		if err != nil {
			return err
		}
	}

	if cfg.Server.Compliance.IsEnabled() && password == "" {
		if !interactive {
			log.Printf("WARN: scheduled backup skipped — a server.compliance standard is enabled but no server.backup.encryption_password is configured")
			return nil
		}
		return fmt.Errorf("compliance mode requires an encryption password — set server.backup.encryption_password or enter one when prompted")
	}

	backupDir := resolveBackupDir()
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return fmt.Errorf("failed to create backup directory: %w", err)
	}

	isScheduledDefaultLocation := fileLocation == "" && !interactive
	if fileLocation == "" {
		date := snapshotAt.Format("2006-01-02")
		ext := "tar.gz"
		if password != "" {
			ext = "tar.gz.enc"
		}
		if isScheduledDefaultLocation {
			fileLocation = filepath.Join(backupDir, fmt.Sprintf("%s_backup_%s.%s", ProjectName, date, ext))
		} else {
			fileLocation = filepath.Join(backupDir, fmt.Sprintf("%s_backup_%s_%s.%s", ProjectName, date, snapshotAt.Format("150405"), ext))
		}
		if _, err := os.Stat(fileLocation); err == nil {
			stem := fmt.Sprintf("%s_backup_%s_%s", ProjectName, date, snapshotAt.Format("150405"))
			fileLocation = filepath.Join(backupDir, stem+"."+ext)
			for suffix := 1; ; suffix++ {
				if _, statErr := os.Stat(fileLocation); os.IsNotExist(statErr) {
					break
				} else if statErr != nil {
					return fmt.Errorf("inspect backup destination %s: %w", fileLocation, statErr)
				}
				fileLocation = filepath.Join(backupDir, fmt.Sprintf("%s_%d.%s", stem, suffix, ext))
			}
		}
	}

	fmt.Printf("Creating backup: %s\n", fileLocation)
	if backupDatabaseSnapshot(cfg.Server.Database, dataDir) == nil {
		log.Printf("INFO backup.remote driver=%s database=provider-managed", cfg.Server.Database.Driver)
	}
	backupOpts := backup.BackupArchiveOptions{
		Context:          ctx,
		ConfigDir:        configDir,
		DataDir:          dataDir,
		DatabaseSnapshot: backupDatabaseSnapshot(cfg.Server.Database, dataDir),
		AppSecrets: func(ctx context.Context) ([]byte, error) {
			return exportAppSecretsForBackup(ctx, cfg.Server.Database, dataDir)
		},
		IncludeSSL:         includeSSL,
		ConnectionTLSFiles: referencedConnectionTLSFiles(cfg.Server),
		ExternalTLSFiles:   externalTLSFiles(cfg.Server, configDir),
		IncludeData:        includeData,
		EncryptionPassword: password,
		ComplianceEnabled:  cfg.Server.Compliance.IsEnabled(),
		AppVersion:         Version,
		SourceDriver:       cfg.Server.Database.Driver,
		CreatedBy:          ProjectName,
		SnapshotAt:         snapshotAt,
	}
	pairCreated := false
	if isScheduledDefaultLocation {
		var err error
		pairCreated, err = createScheduledBackupPair(fileLocation, backupDir, password, backupOpts, cfg)
		if err != nil {
			if sendErr := notify.Send(cfg, configDir, "backup_failed", notifyRecipient(cfg), map[string]string{"filename": filepath.Base(fileLocation), "error": err.Error()}); sendErr != nil {
				log.Printf("Warning: failed to send backup_failed notification email: %v", sendErr)
			}
			return fmt.Errorf("scheduled backup pair failed: %w: %w", err, notify.ErrSuppressScheduler)
		}
	}
	if !pairCreated {
		if err := backup.CreateBackupArchive(fileLocation, backupOpts); err != nil {
			if sendErr := notify.Send(cfg, configDir, "backup_failed", notifyRecipient(cfg), map[string]string{
				"filename": filepath.Base(fileLocation),
				"error":    err.Error(),
			}); sendErr != nil {
				log.Printf("Warning: failed to send backup_failed notification email: %v", sendErr)
			}
			return fmt.Errorf("%w: %w", err, notify.ErrSuppressScheduler)
		}

		if err := backup.VerifyWithLimits(fileLocation, password, configuredRestoreLimits(cfg)); err != nil {
			_ = os.Remove(fileLocation)
			if sendErr := notify.Send(cfg, configDir, "backup_failed", notifyRecipient(cfg), map[string]string{
				"filename": filepath.Base(fileLocation),
				"error":    err.Error(),
			}); sendErr != nil {
				log.Printf("Warning: failed to send backup_failed notification email: %v", sendErr)
			}
			return fmt.Errorf("backup verification failed, removed: %w: %w", err, notify.ErrSuppressScheduler)
		}
	}

	maxTotalSize, err := backupMaxTotalSizeBytes(cfg, backupDir)
	if err != nil {
		log.Printf("Warning: invalid server.backup.retention.max_total_size: %v", err)
	}
	deleted, err := backup.ApplyRetention(backupDir, ProjectName, backup.RetentionConfig{
		MaxBackups:   cfg.Server.Backup.Retention.MaxBackups,
		KeepWeekly:   cfg.Server.Backup.Retention.KeepWeekly,
		KeepMonthly:  cfg.Server.Backup.Retention.KeepMonthly,
		KeepYearly:   cfg.Server.Backup.Retention.KeepYearly,
		MaxTotalSize: maxTotalSize,
	})
	if err != nil {
		log.Printf("Warning: backup retention sweep failed: %v", err)
	} else if len(deleted) > 0 {
		log.Printf("Backup retention removed %d old backup(s): %s", len(deleted), strings.Join(deleted, ", "))
	}

	backupSize := ""
	if info, statErr := os.Stat(fileLocation); statErr == nil {
		backupSize = fmt.Sprintf("%d", info.Size())
	}
	if sendErr := notify.Send(cfg, configDir, "backup_complete", notifyRecipient(cfg), map[string]string{
		"filename": filepath.Base(fileLocation),
		"size":     backupSize,
	}); sendErr != nil {
		log.Printf("Warning: failed to send backup_complete notification email: %v", sendErr)
	}

	fmt.Printf("Backup created successfully: %s\n", fileLocation)
	return nil
}

func externalTLSFiles(settings config.ServerSettings, configDir string) map[string]string {
	if strings.TrimSpace(settings.SSL.Cert) == "" {
		return nil
	}
	sslDir, err := filepath.Abs(filepath.Join(configDir, "ssl"))
	if err != nil {
		return nil
	}
	files := make(map[string]string, 2)
	for name, configured := range map[string]string{"cert": settings.SSL.Cert, "key": settings.SSL.Key} {
		configured = strings.TrimSpace(configured)
		if configured == "" {
			continue
		}
		path, err := filepath.Abs(configured)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(sslDir, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		files[name] = path
	}
	return files
}

func createScheduledBackupPair(fullPath, backupDir, password string, opts backup.BackupArchiveOptions, cfg *config.ApplicationConfig) (bool, error) {
	basePath, baseManifest, err := latestFullBackup(backupDir, password)
	if err != nil {
		return false, err
	}
	if basePath == "" {
		log.Printf("INFO: skipping daily incremental backup: no previous full backup")
		return false, nil
	}
	matched, corrupt, err := backupPasswordMatchesBase(basePath, password)
	if err != nil {
		return false, err
	}
	if corrupt {
		log.Printf("WARN: skipping daily incremental backup: previous full backup header is corrupt: %s", filepath.Base(basePath))
		return false, nil
	}
	if !matched {
		log.Printf("INFO: skipping daily incremental backup because backup encryption password changed")
		return false, nil
	}
	if baseManifest == nil {
		log.Printf("WARN: skipping daily incremental backup because previous full backup is corrupt: %s", filepath.Base(basePath))
		return false, nil
	}
	ext := "tar.gz"
	if password != "" {
		ext = "tar.gz.enc"
	}
	incPath := filepath.Join(backupDir, fmt.Sprintf("%s-daily.%s", ProjectName, ext))
	incTemp, err := createTemporaryBackupPath(backupDir, ProjectName+"-daily", ext)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := os.Remove(incTemp); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("WARN: failed to remove temporary incremental backup %s: %v", incTemp, err)
		}
	}()
	fullTemp, err := createTemporaryBackupPath(backupDir, ProjectName+"-full", ext)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := os.Remove(fullTemp); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("WARN: failed to remove temporary full backup %s: %v", fullTemp, err)
		}
	}()
	incOpts := opts
	incOpts.BackupType = "incremental"
	incOpts.BaseBackup = filepath.Base(basePath)
	incOpts.BaseArchivePath = basePath
	incOpts.BaseSHA256 = baseManifest.Checksum
	if err := backup.CreateBackupPair(incTemp, fullTemp, incOpts); err != nil {
		return false, err
	}
	limits := configuredRestoreLimits(cfg)
	if err := backup.VerifyWithLimits(incTemp, password, limits); err != nil {
		return false, fmt.Errorf("daily incremental verification: %w", err)
	}
	if err := backup.VerifyWithLimits(fullTemp, password, limits); err != nil {
		return false, fmt.Errorf("full backup verification: %w", err)
	}
	if err := finalizeBackupPair(fullTemp, fullPath, incTemp, incPath, backupDir); err != nil {
		return false, err
	}
	previousExt := "tar.gz"
	if ext == "tar.gz" {
		previousExt = "tar.gz.enc"
	}
	previousPath := filepath.Join(backupDir, fmt.Sprintf("%s-daily.%s", ProjectName, previousExt))
	if previousPath != incPath {
		if err := os.Remove(previousPath); err != nil && !os.IsNotExist(err) {
			log.Printf("Warning: could not remove replaced daily incremental %s: %v", previousPath, err)
		}
	}
	return true, nil
}

func finalizeBackupPair(fullTemp, fullPath, incTemp, incPath, backupDir string) error {
	return finalizeBackupPairWithRename(fullTemp, fullPath, incTemp, incPath, backupDir, os.Rename)
}

func finalizeBackupPairWithRename(fullTemp, fullPath, incTemp, incPath, backupDir string, rename func(string, string) error) error {
	fullBackup, hadFull, err := stageBackupForReplacement(fullPath, "full", backupDir, rename)
	if err != nil {
		return fmt.Errorf("stage previous full backup: %w", err)
	}
	incBackup, hadIncremental, err := stageBackupForReplacement(incPath, "incremental", backupDir, rename)
	if err != nil {
		rollbackErr := restoreBackupPair(fullPath, fullBackup, hadFull, incPath, incBackup, hadIncremental, false, rename)
		return errors.Join(fmt.Errorf("stage previous daily incremental: %w", err), rollbackErr)
	}
	if err := rename(fullTemp, fullPath); err != nil {
		rollbackErr := restoreBackupPair(fullPath, fullBackup, hadFull, incPath, incBackup, hadIncremental, false, rename)
		return errors.Join(fmt.Errorf("finalize full backup: %w", err), rollbackErr)
	}
	if err := rename(incTemp, incPath); err != nil {
		rollbackErr := restoreBackupPair(fullPath, fullBackup, hadFull, incPath, incBackup, hadIncremental, true, rename)
		return errors.Join(fmt.Errorf("finalize daily incremental: %w", err), rollbackErr)
	}
	removeBackupRollbackFile(fullBackup)
	removeBackupRollbackFile(incBackup)
	return nil
}

func stageBackupForReplacement(destination, label, backupDir string, rename func(string, string) error) (string, bool, error) {
	if _, err := os.Lstat(destination); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	backupPath, err := createTemporaryBackupPath(backupDir, ProjectName+"-rollback-"+label, backupArchiveExtension(destination))
	if err != nil {
		return "", false, err
	}
	if err := rename(destination, backupPath); err != nil {
		cleanupErr := os.Remove(backupPath)
		if cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
			return "", false, errors.Join(err, fmt.Errorf("remove unused rollback path %s: %w", backupPath, cleanupErr))
		}
		return "", false, err
	}
	return backupPath, true, nil
}

func backupArchiveExtension(path string) string {
	if strings.HasSuffix(path, ".tar.gz.enc") {
		return "tar.gz.enc"
	}
	return "tar.gz"
}

func restoreBackupPair(fullPath, fullBackup string, hadFull bool, incPath, incBackup string, hadIncremental, fullInstalled bool, rename func(string, string) error) error {
	var rollbackErrors []error
	canRestoreFull := true
	if fullInstalled {
		if err := os.Remove(fullPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			canRestoreFull = false
			rollbackErrors = append(rollbackErrors, fmt.Errorf("remove newly finalized full backup: %w", err))
		}
	}
	if hadFull && canRestoreFull {
		if err := rename(fullBackup, fullPath); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("restore previous full backup from %s: %w", fullBackup, err))
		}
	}
	if hadIncremental {
		if err := rename(incBackup, incPath); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("restore previous daily incremental from %s: %w", incBackup, err))
		}
	}
	return errors.Join(rollbackErrors...)
}

func removeBackupRollbackFile(path string) {
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("WARN: failed to remove backup rollback file %s: %v", path, err)
	}
}

func createTemporaryBackupPath(directory, prefix, extension string) (string, error) {
	file, err := os.CreateTemp(directory, "."+prefix+"-pending-*"+"."+extension)
	if err != nil {
		return "", err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return path, nil
}

// createIncrementalBackup creates or replaces the fixed-name "{project}-{kind}"
// incremental backup file ({project_name}-{kind}.tar.gz[.enc]) in the
// default backup directory, per AI.md PART 21 "Backup Files Created" —
// kind is "daily" (called from createBackup's scheduled-location path) or
// "hourly" (called directly by the backup_hourly task). Unlike the dated
// full backup, this file is always exactly one, replaced on every
// successful run, and never subject to count-based retention (backup.
// ApplyRetention only matches the "{project}_backup_" prefix). A
// verification failure removes only the failed incremental and leaves every
// existing backup — full or incremental — untouched, matching the full
// backup's own fail-safe behavior.
func createIncrementalBackup(kind string) error {
	return createIncrementalBackupAt(kind, time.Now().UTC())
}

func createIncrementalBackupAt(kind string, snapshotAt time.Time) error {
	return createIncrementalBackupAtContext(context.Background(), kind, snapshotAt)
}

func createIncrementalBackupAtContext(ctx context.Context, kind string, snapshotAt time.Time) error {
	configDir, dataDir, _ := paths.GetDefaultDirs(ProjectName)
	cfg := config.GetApplicationConfig()

	password := cfg.Server.Backup.EncryptionPassword
	if cfg.Server.Compliance.IsEnabled() && password == "" {
		// Same compliance gate as the full backup (PART 21 "Compliance Mode
		// Enforcement"); the full-backup task already warns for this run.
		return nil
	}

	backupDir := resolveBackupDir()
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return fmt.Errorf("failed to create backup directory: %w", err)
	}
	basePath, baseManifest, err := latestFullBackup(backupDir, password)
	if err != nil {
		return err
	}
	if basePath == "" {
		if kind == "daily" {
			log.Printf("INFO: skipping daily incremental backup: no previous full backup")
		}
		return nil
	}
	if matched, corrupt, err := backupPasswordMatchesBase(basePath, password); err != nil {
		return err
	} else if corrupt {
		log.Printf("WARN: skipping %s incremental backup: previous full backup header is corrupt: %s", kind, filepath.Base(basePath))
		return nil
	} else if !matched {
		log.Printf("INFO: skipping %s incremental backup because backup encryption password changed", kind)
		return nil
	}
	if baseManifest == nil {
		log.Printf("WARN: skipping %s incremental backup because previous full backup is corrupt: %s", kind, filepath.Base(basePath))
		return nil
	}

	ext := "tar.gz"
	if password != "" {
		ext = "tar.gz.enc"
	}
	fileLocation := filepath.Join(backupDir, fmt.Sprintf("%s-%s.%s", ProjectName, kind, ext))
	tempFile, err := os.CreateTemp(backupDir, "."+ProjectName+"-"+kind+"-pending-*"+"."+ext)
	if err != nil {
		return fmt.Errorf("create incremental temporary file: %w", err)
	}
	tempLocation := tempFile.Name()
	if err := tempFile.Close(); err != nil {
		_ = os.Remove(tempLocation)
		return err
	}
	if err := os.Remove(tempLocation); err != nil {
		return err
	}

	if err := backup.CreateBackupArchive(tempLocation, backup.BackupArchiveOptions{
		Context:          ctx,
		ConfigDir:        configDir,
		DataDir:          dataDir,
		DatabaseSnapshot: backupDatabaseSnapshot(cfg.Server.Database, dataDir),
		AppSecrets: func(ctx context.Context) ([]byte, error) {
			return exportAppSecretsForBackup(ctx, cfg.Server.Database, dataDir)
		},
		IncludeSSL:         false,
		ConnectionTLSFiles: referencedConnectionTLSFiles(cfg.Server),
		IncludeData:        false,
		EncryptionPassword: password,
		ComplianceEnabled:  cfg.Server.Compliance.IsEnabled(),
		AppVersion:         Version,
		SourceDriver:       cfg.Server.Database.Driver,
		CreatedBy:          ProjectName,
		BackupType:         "incremental",
		SnapshotAt:         snapshotAt,
		BaseBackup:         filepath.Base(basePath),
		BaseArchivePath:    basePath,
		BaseSHA256:         baseManifest.Checksum,
	}); err != nil {
		_ = os.Remove(tempLocation)
		if sendErr := notify.Send(cfg, configDir, "backup_failed", notifyRecipient(cfg), map[string]string{
			"filename": filepath.Base(fileLocation),
			"error":    err.Error(),
		}); sendErr != nil {
			log.Printf("Warning: failed to send backup_failed notification email: %v", sendErr)
		}
		return fmt.Errorf("%s incremental backup failed: %w", kind, err)
	}

	if err := backup.VerifyWithLimits(tempLocation, password, configuredRestoreLimits(cfg)); err != nil {
		_ = os.Remove(tempLocation)
		if sendErr := notify.Send(cfg, configDir, "backup_failed", notifyRecipient(cfg), map[string]string{
			"filename": filepath.Base(fileLocation),
			"error":    err.Error(),
		}); sendErr != nil {
			log.Printf("Warning: failed to send backup_failed notification email: %v", sendErr)
		}
		return fmt.Errorf("%s incremental backup verification failed, removed: %w", kind, err)
	}
	if err := os.Rename(tempLocation, fileLocation); err != nil {
		_ = os.Remove(tempLocation)
		return fmt.Errorf("%s incremental backup finalize failed: %w", kind, err)
	}
	previousExt := "tar.gz"
	if ext == "tar.gz" {
		previousExt = "tar.gz.enc"
	}
	previousLocation := filepath.Join(backupDir, fmt.Sprintf("%s-%s.%s", ProjectName, kind, previousExt))
	if previousLocation != fileLocation {
		if err := os.Remove(previousLocation); err != nil && !os.IsNotExist(err) {
			log.Printf("Warning: could not remove replaced incremental %s: %v", previousLocation, err)
		}
	}

	backupSize := ""
	if info, statErr := os.Stat(fileLocation); statErr == nil {
		backupSize = fmt.Sprintf("%d", info.Size())
	}
	if sendErr := notify.Send(cfg, configDir, "backup_complete", notifyRecipient(cfg), map[string]string{
		"filename": filepath.Base(fileLocation),
		"size":     backupSize,
	}); sendErr != nil {
		log.Printf("Warning: failed to send backup_complete notification email: %v", sendErr)
	}

	fmt.Printf("%s incremental backup created successfully: %s\n", kind, fileLocation)
	return nil
}

func latestFullBackup(backupDir, password string) (string, *backup.Manifest, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return "", nil, err
	}
	prefix := ProjectName + "_backup_"
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) || !isBackupArchiveFile(name) {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "", nil, nil
	}
	sort.Strings(names)
	for i := len(names) - 1; i >= 0; i-- {
		path := filepath.Join(backupDir, names[i])
		manifest, err := backup.ReadManifest(path, password)
		if err == nil {
			if manifest.Type == "full" {
				return path, manifest, nil
			}
			return path, nil, nil
		}
		if strings.HasSuffix(names[i], ".enc") || err != nil {
			return path, nil, nil
		}
	}
	return "", nil, nil
}

func newestBackupBySnapshot(backupDir string) (string, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return "", fmt.Errorf("no backups found in %s: %w", backupDir, err)
	}
	var newestByTime os.FileInfo
	var newestPath string
	var newestManifestPath string
	var newestSnapshot time.Time
	hasEncrypted := false
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !isBackupArchiveFile(name) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(backupDir, name)
		if newestByTime == nil || info.ModTime().After(newestByTime.ModTime()) {
			newestByTime, newestPath = info, path
		}
		if strings.HasSuffix(strings.ToLower(name), ".enc") {
			hasEncrypted = true
			continue
		}
		manifest, err := backup.ReadManifest(path, "")
		if err != nil {
			continue
		}
		snapshot, err := time.Parse(time.RFC3339, manifest.SnapshotAt)
		if err == nil && (newestManifestPath == "" || snapshot.After(newestSnapshot)) {
			newestSnapshot, newestManifestPath = snapshot, path
		}
	}
	if newestPath == "" {
		return "", fmt.Errorf("no backup files found")
	}
	// Encrypted manifests require the operator-supplied password. Select by
	// filesystem modification time when any encrypted archive is present.
	if !hasEncrypted && newestManifestPath != "" {
		return newestManifestPath, nil
	}
	return newestPath, nil
}

func isBackupArchiveFile(name string) bool {
	return strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tar.gz.enc")
}

func backupPasswordMatchesBase(path, password string) (matched, corrupt bool, err error) {
	if strings.HasSuffix(strings.ToLower(path), ".enc") {
		blob, readErr := os.ReadFile(path)
		if readErr != nil {
			return false, false, readErr
		}
		header, parseErr := backup.ParseEncryptionHeader(blob)
		if parseErr != nil {
			return false, true, nil
		}
		if password == "" {
			return false, false, nil
		}
		matched, matchErr := backup.PasswordMatchesHeader(password, header)
		return matched, false, matchErr
	}
	return password == "", false, nil
}

// backupMaxTotalSizeBytes resolves server.backup.retention.max_total_size
// (percent or absolute string) to a byte count via the backup package's
// parser. Falls back to 0 (disabled) on parse failure.
func backupMaxTotalSizeBytes(cfg *config.ApplicationConfig, backupDir string) (int64, error) {
	value := cfg.Server.Backup.Retention.MaxTotalSize
	if value == "" {
		return 0, nil
	}
	return backup.ParseMaxTotalSize(value, backupDir)
}

func configuredRestoreLimits(cfg *config.ApplicationConfig) backup.RestoreLimits {
	if cfg == nil {
		cfg = config.DefaultApplicationConfig()
	}
	settings := cfg.Server.Restore
	return backup.RestoreLimits{
		MaxArchiveSize:  settings.MaxArchiveBytes(),
		MaxExpandedSize: settings.MaxExpandedBytes(),
		MaxFiles:        settings.MaxFiles,
		MaxFileSize:     settings.MaxFileBytes(),
		MaxRatio:        settings.MaxRatio,
	}
}

func authorizeRestoreWithConfirmation(configDir string, interactive, terminal bool, readInput func(string, int) (string, error)) error {
	dbIsEmpty := true
	dbFile := filepath.Join(paths.GetSQLiteDBPath(ProjectName), "server.db")
	if info, err := os.Stat(dbFile); err == nil && info.Size() > 0 {
		dbIsEmpty = false
	}

	runningAsRoot := os.Geteuid() == 0

	configuredToken := ""
	if !dbIsEmpty && !runningAsRoot {
		cfg, err := config.LoadApplicationConfig(filepath.Join(configDir, "server.yml"))
		if err != nil {
			return fmt.Errorf("restore: cannot read server.yml to authorize: %w", err)
		}
		configuredToken = cfg.Server.Token
	}

	providedToken := ""
	if !dbIsEmpty && !runningAsRoot && configuredToken != "" && interactive {
		var err error
		providedToken, err = promptBackupPassword("Operator token (server.token): ")
		if err != nil {
			return err
		}
	}

	authorization, err := backup.AuthorizeRestore(dbIsEmpty, runningAsRoot, providedToken, configuredToken)
	if err != nil {
		return err
	}
	if authorization == backup.RestoreAllowedRoot && !dbIsEmpty {
		if err := confirmRootRestore(interactive, terminal, readInput); err != nil {
			return err
		}
	}
	return nil
}

func confirmRootRestore(interactive, terminal bool, readInput func(string, int) (string, error)) error {
	if !interactive || !terminal {
		return errors.New("restore as root requires an interactive confirmation")
	}
	answer, err := readInput("This will overwrite all server data. Type RESTORE to confirm: ", 80)
	if err != nil {
		return fmt.Errorf("restore confirmation: %w", err)
	}
	if answer != "RESTORE" {
		return errors.New("restore cancelled")
	}
	return nil
}

// restoreBackup restores from a backup archive via the src/backup package
// (AI.md PART 21). An empty fileLocation resolves to the most recent backup
// in the default backup directory. interactive controls whether a missing
// decryption password is prompted for.
func restoreBackup(fileLocation string, interactive bool) error {
	return restoreBackupWithAuthorizer(fileLocation, interactive, func(configDir string) error {
		return authorizeRestoreWithConfirmation(configDir, interactive, term.IsTerminal(int(os.Stdin.Fd())), readRequiredPGPInput)
	})
}

func restoreBackupWithAuthorizer(fileLocation string, interactive bool, authorize func(string) error) error {
	configDir, dataDir, _ := paths.GetDefaultDirs(ProjectName)

	if fileLocation == "" {
		backupDir := resolveBackupDir()
		var err error
		fileLocation, err = newestBackupBySnapshot(backupDir)
		if err != nil {
			return err
		}
	}

	if authorize == nil {
		return errors.New("restore: authorization is required")
	}
	if err := authorize(configDir); err != nil {
		return err
	}

	fmt.Printf("Restoring from: %s\n", fileLocation)

	password := ""
	if strings.HasSuffix(fileLocation, ".enc") && interactive {
		var err error
		password, err = promptBackupPassword("Backup decryption password: ")
		if err != nil {
			return err
		}
		if password == "" {
			return fmt.Errorf("an encrypted backup requires a password; run restore from a terminal to enter it")
		}
	}

	err := backup.RestoreBackupArchive(fileLocation, backup.BackupRestoreOptions{
		ConfigDir:        configDir,
		DataDir:          dataDir,
		TLSClientKeyFile: config.GetApplicationConfig().Server.Logging.Syslog.TLSClientKeyFile,
		Password:         password,
		AppVersion:       Version,
		Limits:           configuredRestoreLimits(config.GetApplicationConfig()),
		RestoreAppSecrets: func(ctx context.Context, data []byte) error {
			return restoreAppSecrets(ctx, config.GetApplicationConfig().Server.Database, dataDir, data)
		},
		PrepareRestore: func(ctx context.Context, manifest *backup.Manifest, readArchiveFile func(string) ([]byte, error)) (backup.RestorePlan, error) {
			return prepareRemoteRestore(ctx, config.GetApplicationConfig().Server.Database, dataDir, manifest, readArchiveFile)
		},
		SeedSQLiteToRemote: func(ctx context.Context, snapshot []byte) error {
			return seedRemoteDatabaseFromSQLite(ctx, config.GetApplicationConfig().Server.Database, dataDir, snapshot)
		},
	})
	var mismatch *backup.VersionMismatchWarning
	if err != nil {
		if errors.As(err, &mismatch) {
			log.Printf("Warning: %v", mismatch)
			fmt.Println("Restore completed successfully")
			return nil
		}
		return err
	}

	fmt.Println("Restore completed successfully")
	return nil
}

func testBackup(fileLocation string, interactive bool) error {
	if fileLocation == "" {
		backupDir := resolveBackupDir()
		var err error
		fileLocation, err = newestBackupBySnapshot(backupDir)
		if err != nil {
			return err
		}
	}
	password := ""
	if strings.HasSuffix(strings.ToLower(fileLocation), ".enc") {
		if !interactive || !term.IsTerminal(int(os.Stdin.Fd())) {
			return fmt.Errorf("encrypted backup test requires an interactive terminal to enter the password")
		}
		var err error
		password, err = promptBackupPassword("Backup decryption password: ")
		if err != nil {
			return err
		}
	}
	if err := backup.VerifyWithLimits(fileLocation, password, configuredRestoreLimits(config.GetApplicationConfig())); err != nil {
		return fmt.Errorf("backup test failed: %w", err)
	}
	fmt.Printf("Backup verified successfully: %s\n", fileLocation)
	return nil
}

// isRunningInContainer reports whether the process runs in an application container.
func isRunningInContainer() bool {
	return paths.IsRunningInContainer()
}

// releaseInfo is the subset of the GitHub Releases API response used by the
// update flow (PART 22).
type releaseInfo struct {
	TagName     string    `json:"tag_name"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

type releaseVersionKind uint8

const (
	releaseVersionInvalid releaseVersionKind = iota
	releaseVersionStable
	releaseVersionTimestampBeta
	releaseVersionSemVerBeta
	releaseVersionDevel
	releaseVersionCommit
)

var shortCommitPattern = regexp.MustCompile(`^[0-9a-f]{7}$`)

func normalizedReleaseVersion(value string) string {
	return strings.TrimPrefix(strings.TrimPrefix(value, "v"), "V")
}

func strictSemVerCore(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 3 || !semver.IsValid("v"+value) {
		return false
	}
	for _, part := range parts {
		if part == "" || len(part) > 1 && part[0] == '0' {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

func classifyReleaseVersion(value string) (releaseVersionKind, string, time.Time, bool) {
	if value == "devel" {
		return releaseVersionDevel, value, time.Time{}, true
	}
	if shortCommitPattern.MatchString(value) {
		return releaseVersionCommit, value, time.Time{}, true
	}
	withoutPrefix := normalizedReleaseVersion(value)
	if strings.HasSuffix(withoutPrefix, "-beta") {
		betaVersion := strings.TrimSuffix(withoutPrefix, "-beta")
		if len(betaVersion) == 14 {
			if timestamp, err := time.Parse("20060102150405", betaVersion); err == nil {
				return releaseVersionTimestampBeta, betaVersion + "-beta", timestamp.UTC(), true
			}
		}
		if strictSemVerCore(betaVersion) {
			return releaseVersionSemVerBeta, betaVersion + "-beta", time.Time{}, true
		}
		return releaseVersionInvalid, "", time.Time{}, false
	}
	if strictSemVerCore(withoutPrefix) {
		return releaseVersionStable, withoutPrefix, time.Time{}, true
	}
	return releaseVersionInvalid, "", time.Time{}, false
}

func matchesBranch(r releaseInfo, branch string) bool {
	normalized, ok := config.NormalizeUpdateBranch(branch)
	if !ok {
		return false
	}
	kind, _, _, valid := classifyReleaseVersion(r.TagName)
	if !valid || r.Prerelease != (kind == releaseVersionTimestampBeta || kind == releaseVersionSemVerBeta || kind == releaseVersionDevel) {
		return false
	}
	switch normalized {
	case "stable":
		return kind == releaseVersionStable
	case "beta":
		return kind == releaseVersionStable || kind == releaseVersionTimestampBeta || kind == releaseVersionSemVerBeta
	case "devel":
		return kind == releaseVersionStable || kind == releaseVersionTimestampBeta || kind == releaseVersionSemVerBeta || kind == releaseVersionDevel
	default:
		return false
	}
}

// SourceURLs lists stable GitHub release endpoints used by the remote-source smoke test.
func SourceURLs() []datasource.SourceURL {
	base := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases", ProjectOrg, ProjectName)
	return []datasource.SourceURL{
		{ID: "github_releases", URL: base + "?per_page=1"},
	}
}

// fetchLatestRelease queries the GitHub Releases API for the latest stable
// release of this project (`/releases/latest`).
func fetchLatestRelease(httpClient *http.Client) (*releaseInfo, error) {
	return fetchLatestReleaseContext(context.Background(), httpClient)
}

func fetchLatestReleaseContext(ctx context.Context, httpClient *http.Client) (*releaseInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", ProjectOrg, ProjectName), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to build update check request: %w", err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to check for updates: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		// PART 22: HTTP 404 from the GitHub API means no updates are available.
		return nil, nil
	}

	var release releaseInfo
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, fmt.Errorf("failed to parse release info: %w", err)
	}
	return &release, nil
}

// fetchReleaseForBranch resolves an update candidate without a defer window.
func fetchReleaseForBranch(httpClient *http.Client, branch, currentVersion string) (*releaseInfo, error) {
	return fetchReleaseForBranchContext(context.Background(), httpClient, branch, currentVersion)
}

func fetchReleaseForBranchContext(ctx context.Context, httpClient *http.Client, branch, currentVersion string) (*releaseInfo, error) {
	return fetchReleaseForBranchContextWithDefer(ctx, httpClient, branch, currentVersion, 0)
}

func fetchReleaseForBranchContextWithDefer(ctx context.Context, httpClient *http.Client, branch, currentVersion string, deferDays int) (*releaseInfo, error) {
	if branch == "" {
		branch = "stable"
	}
	normalized, valid := config.NormalizeUpdateBranch(branch)
	if !valid {
		return nil, fmt.Errorf("invalid update branch %q", branch)
	}
	releases, err := fetchReleaseList(ctx, httpClient)
	if err != nil || len(releases) == 0 {
		return nil, err
	}
	return selectUpdateRelease(releases, normalized, currentVersion, deferDays, time.Now().UTC()), nil
}

func fetchReleaseList(ctx context.Context, httpClient *http.Client) ([]releaseInfo, error) {
	const pageSize = 100
	var releases []releaseInfo
	for page := 1; page <= 100; page++ {
		endpoint := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases?per_page=%d&page=%d", ProjectOrg, ProjectName, pageSize, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to build update check request: %w", err)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("failed to check for updates: %w", err)
		}
		if resp.StatusCode == http.StatusNotFound && page == 1 {
			_ = resp.Body.Close()
			return nil, nil
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("failed to check for updates: HTTP %d", resp.StatusCode)
		}
		var batch []releaseInfo
		decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&batch)
		closeErr := resp.Body.Close()
		if decodeErr != nil {
			return nil, fmt.Errorf("failed to parse release list: %w", decodeErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close release list response: %w", closeErr)
		}
		releases = append(releases, batch...)
		if len(batch) < pageSize {
			return releases, nil
		}
	}
	return nil, errors.New("release list exceeded the maximum of 10000 entries")
}

func releasePublishedAt(r releaseInfo, deferDays int, now time.Time) bool {
	return deferDays <= 0 || !r.PublishedAt.IsZero() && now.Sub(r.PublishedAt) >= time.Duration(deferDays)*24*time.Hour
}

func currentReleaseMetadata(releases []releaseInfo, currentVersion string) (releaseInfo, bool) {
	for _, release := range releases {
		if release.TagName == currentVersion {
			return release, true
		}
	}
	return releaseInfo{}, false
}

func parseTimestampBeta(normalized string) time.Time {
	stamp := strings.TrimSuffix(normalized, "-beta")
	parsed, _ := time.Parse("20060102150405", stamp)
	return parsed.UTC()
}

func releaseIsNewer(candidate releaseInfo, currentVersion string, currentMetadata releaseInfo, hasCurrentMetadata bool) bool {
	candidateKind, candidateNormalized, candidateTime, valid := classifyReleaseVersion(candidate.TagName)
	if !valid {
		return false
	}
	currentKind, currentNormalized, _, currentValid := classifyReleaseVersion(currentVersion)
	if currentValid && candidateKind == currentKind && candidateNormalized == currentNormalized {
		return false
	}
	if currentValid && candidateKind == currentKind {
		switch candidateKind {
		case releaseVersionStable, releaseVersionSemVerBeta:
			return semver.Compare("v"+candidateNormalized, "v"+currentNormalized) > 0
		case releaseVersionTimestampBeta:
			return candidateTime.After(parseTimestampBeta(currentNormalized))
		}
	}
	baseline := time.Unix(buildEpoch(), 0).UTC()
	if hasCurrentMetadata && !currentMetadata.PublishedAt.IsZero() {
		baseline = currentMetadata.PublishedAt.UTC()
	}
	if candidate.PublishedAt.IsZero() {
		return false
	}
	if candidateKind == releaseVersionDevel {
		baseline = baseline.Add(time.Hour)
	}
	return candidate.PublishedAt.After(baseline)
}

func selectUpdateRelease(releases []releaseInfo, branch, currentVersion string, deferDays int, now time.Time) *releaseInfo {
	eligible := make([]releaseInfo, 0, len(releases))
	for _, release := range releases {
		if matchesBranch(release, branch) && releasePublishedAt(release, deferDays, now) {
			eligible = append(eligible, release)
		}
	}
	currentMetadata, hasCurrentMetadata := currentReleaseMetadata(releases, currentVersion)
	newer := func(release releaseInfo) bool {
		return releaseIsNewer(release, currentVersion, currentMetadata, hasCurrentMetadata)
	}
	var selected *releaseInfo
	switch branch {
	case "stable":
		for i := range eligible {
			kind, version, _, _ := classifyReleaseVersion(eligible[i].TagName)
			if kind != releaseVersionStable {
				continue
			}
			if selected == nil {
				selected = &eligible[i]
				continue
			}
			_, selectedVersion, _, _ := classifyReleaseVersion(selected.TagName)
			if semver.Compare("v"+version, "v"+selectedVersion) > 0 {
				selected = &eligible[i]
			}
		}
	case "beta":
		var highestStable, newestTimestampBeta, highestSemVerBeta *releaseInfo
		for i := range eligible {
			kind, version, _, _ := classifyReleaseVersion(eligible[i].TagName)
			switch kind {
			case releaseVersionStable:
				if highestStable == nil {
					highestStable = &eligible[i]
				} else {
					_, selectedVersion, _, _ := classifyReleaseVersion(highestStable.TagName)
					if semver.Compare("v"+version, "v"+selectedVersion) > 0 {
						highestStable = &eligible[i]
					}
				}
			case releaseVersionTimestampBeta:
				if newestTimestampBeta == nil {
					newestTimestampBeta = &eligible[i]
				} else {
					_, selectedVersion, _, _ := classifyReleaseVersion(newestTimestampBeta.TagName)
					if parseTimestampBeta(version).After(parseTimestampBeta(selectedVersion)) {
						newestTimestampBeta = &eligible[i]
					}
				}
			case releaseVersionSemVerBeta:
				if highestSemVerBeta == nil {
					highestSemVerBeta = &eligible[i]
				} else {
					_, selectedVersion, _, _ := classifyReleaseVersion(highestSemVerBeta.TagName)
					if semver.Compare("v"+version, "v"+selectedVersion) > 0 {
						highestSemVerBeta = &eligible[i]
					}
				}
			}
		}
		newestBeta := newestTimestampBeta
		if highestSemVerBeta != nil && (newestBeta == nil || highestSemVerBeta.PublishedAt.After(newestBeta.PublishedAt)) {
			newestBeta = highestSemVerBeta
		}
		selected = newestBeta
		if highestStable != nil && (selected == nil || !highestStable.PublishedAt.Before(selected.PublishedAt)) {
			selected = highestStable
		}
	case "devel":
		for i := range eligible {
			if selected == nil || eligible[i].PublishedAt.After(selected.PublishedAt) {
				selected = &eligible[i]
			}
		}
	}
	if selected == nil || !newer(*selected) {
		return nil
	}
	return selected
}

// loadUpdateBranch loads server.yml and returns the configured update
// channel, defaulting to "stable" if the config cannot be loaded or the
// field is unset (manual `--update check`/`--update yes` must still work
// even before first-run config exists).
func loadUpdateBranch() string {
	defaultConfigDir, _, _ := paths.GetDefaultDirs(ProjectName)
	configDir := firstNonEmpty(os.Getenv("CONFIG_DIR"), defaultConfigDir)
	configPath := filepath.Join(configDir, "server.yml")
	cfg, err := config.LoadApplicationConfig(configPath)
	if err != nil || cfg.Server.Update.Branch == "" {
		return "stable"
	}
	branch, ok := config.NormalizeUpdateBranch(cfg.Server.Update.Branch)
	if !ok {
		return "stable"
	}
	return branch
}

// checkForUpdate implements `--update check`: reports whether a newer release
// is available without downloading or installing anything. No privileges
// required. Exit code 0 whether or not an update is available; 1 on error.
// Always resolves the true latest release for the configured channel — the
// defer_days window applies only to the scheduled update_check task, never
// to an explicit manual operator action (PART 22 "Defer Semantics").
func checkForUpdate() error {
	fmt.Println("Checking for updates...")

	branch := loadUpdateBranch()
	httpClient := &http.Client{Timeout: 30 * time.Second}

	release, err := fetchReleaseForBranch(httpClient, branch, Version)
	if err != nil {
		return err
	}
	if release == nil {
		fmt.Printf("Already running latest version: %s\n", Version)
		return nil
	}

	latestVersion := normalizedReleaseVersion(release.TagName)
	fmt.Printf("New version available: %s (current: %s)\n", latestVersion, Version)
	fmt.Println("Run `--update yes` to install.")
	return nil
}

// runScheduledUpdateCheckWithClient is the client-injectable core of
// runScheduledUpdateCheck, split out so tests can point release fetching at
// a local httptest.Server instead of the real GitHub API.
func runScheduledUpdateCheckWithClient(cfg *config.ApplicationConfig, configDir string, httpClient *http.Client) error {
	_, dataDir, logsDir := paths.GetDefaultDirs(ProjectName)
	return runScheduledUpdateCheckWithPaths(cfg, configDir, dataDir, logsDir, false, httpClient)
}

func runScheduledUpdateCheckWithPaths(cfg *config.ApplicationConfig, configDir, dataDir, logsDir string, startedElevated bool, httpClient *http.Client) error {
	return runScheduledUpdateCheckWithContext(context.Background(), cfg, configDir, dataDir, logsDir, startedElevated, httpClient)
}

func runScheduledUpdateCheckWithContext(ctx context.Context, cfg *config.ApplicationConfig, configDir, dataDir, logsDir string, startedElevated bool, httpClient *http.Client) error {
	branch, ok := config.NormalizeUpdateBranch(cfg.Server.Update.Branch)
	if !ok {
		branch = "stable"
	}

	deferDays := cfg.Server.Update.DeferDays
	if branch == "devel" {
		deferDays = 0
	}
	release, err := fetchReleaseForBranchContextWithDefer(ctx, httpClient, branch, Version, deferDays)
	if err != nil {
		return err
	}
	if release == nil {
		return nil
	}

	latestVersion := normalizedReleaseVersion(release.TagName)

	// "Fires once per version" — only log/notify the first time this
	// version becomes eligible, not on every scheduler run.
	if latestVersion != cfg.Server.Update.LastNotifiedVersion {
		log.Printf("WARN: update available: %s (current: %s, channel: %s)", latestVersion, Version, branch)
		manualCommand := ProjectName + " --update yes"
		if runtime.GOOS == "windows" {
			manualCommand += " (run from an elevated prompt)"
		} else if !startedElevated {
			manualCommand = "sudo " + manualCommand
		}
		if sendErr := notify.Send(cfg, configDir, "update_available", notifyRecipient(cfg), map[string]string{
			"current_version": Version,
			"new_version":     latestVersion,
			"channel":         branch,
			"manual_command":  manualCommand,
		}); sendErr != nil {
			log.Printf("Warning: failed to send update_available notification email: %v", sendErr)
		}
		if err := config.SetLastNotifiedVersion(latestVersion); err != nil {
			log.Printf("Warning: failed to persist last notified update version: %v", err)
		} else {
			cfg.Server.Update.LastNotifiedVersion = latestVersion
		}
	}

	if !cfg.Server.Update.AutoInstall {
		return nil
	}
	if !startedElevated || runtime.GOOS == "windows" || isRunningInContainer() {
		reason := "not_elevated"
		if runtime.GOOS == "windows" {
			reason = "windows_service"
		} else if isRunningInContainer() {
			reason = "container"
		}
		if err := writeDataAudit(logsDir, toLoggingConfig(cfg.Server.Logging), "update.install_skipped", "operator", "reason="+strconv.Quote(reason)+" version="+strconv.Quote(latestVersion)); err != nil {
			log.Printf("Warning: could not audit skipped update installation: %v", err)
		}
		return nil
	}
	if err := stageReleaseBinary(httpClient, release, dataDir); err != nil {
		failStagedUpdate(cfg, configDir, logsDir, latestVersion, err)
		return err
	}
	if err := writeDataAudit(logsDir, toLoggingConfig(cfg.Server.Logging), "update.staged", "operator", "version="+strconv.Quote(latestVersion)); err != nil {
		log.Printf("Warning: could not audit staged update: %v", err)
	}
	manager := svcmgr.DetectServiceManager()
	manualCommand := stagedUpdateRestartCommand(manager)
	if sendErr := notify.Send(cfg, configDir, "update_staged", notifyRecipient(cfg), map[string]string{
		"new_version":    latestVersion,
		"manual_command": manualCommand,
	}); sendErr != nil {
		log.Printf("Warning: failed to send update_staged notification email: %v", sendErr)
	}
	if manager == svcmgr.ServiceSystemd || manager == svcmgr.ServiceLaunchd || manager == svcmgr.ServiceRunit || manager == svcmgr.ServiceS6 {
		select {
		case updateRestartRequest <- struct{}{}:
		default:
		}
	}
	return nil
}

func stagedUpdateRestartCommand(manager svcmgr.ServiceType) string {
	switch manager {
	case svcmgr.ServiceOpenRC:
		return "rc-service " + ProjectName + " restart"
	case svcmgr.ServiceSysVinit, svcmgr.ServiceBSDRC:
		return "service " + ProjectName + " restart"
	default:
		return ProjectName + " --service restart"
	}
}

// setUpdateBranch implements `--update branch {stable|beta|devel}`: writes
// the update channel to server.yml, following the load/mutate/save pattern
// required for this persisted update setting.
func setUpdateBranch(branch string) error {
	normalized, valid := config.NormalizeUpdateBranch(branch)
	if !valid {
		return fmt.Errorf("invalid update branch: %q (expected stable, beta, or devel)", branch)
	}
	branch = normalized

	defaultConfigDir, _, _ := paths.GetDefaultDirs(ProjectName)
	configDir := firstNonEmpty(os.Getenv("CONFIG_DIR"), defaultConfigDir)
	configPath := filepath.Join(configDir, "server.yml")

	if _, err := config.LoadApplicationConfig(configPath); err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	if err := config.SetUpdateBranch(branch); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	fmt.Printf("Update branch set to: %s\n", branch)
	return nil
}

func checkAndUpdate() error {
	fmt.Println("Checking for updates...")

	// Refuse to self-update inside a Docker container — the image itself must be
	// replaced via `docker pull` / a new image build (PART 22).
	if isRunningInContainer() {
		return fmt.Errorf("self-update is not supported inside a Docker container\n"+
			"Pull the latest image instead:\n\n"+
			"  docker pull ghcr.io/%s/%s:latest\n\n"+
			"Then restart your container", ProjectOrg, ProjectName)
	}

	branch := loadUpdateBranch()
	httpClient := &http.Client{Timeout: 30 * time.Second}

	release, err := fetchReleaseForBranch(httpClient, branch, Version)
	if err != nil {
		return err
	}
	if release == nil {
		fmt.Printf("Already running latest version: %s\n", Version)
		return nil
	}

	latestVersion := normalizedReleaseVersion(release.TagName)

	fmt.Printf("New version available: %s (current: %s)\n", latestVersion, Version)

	currentPath, err := os.Executable()
	if err == nil {
		currentPath, err = filepath.EvalSymlinks(currentPath)
	}
	if err != nil {
		return fmt.Errorf("resolve installed binary: %w", err)
	}
	startedElevated := svcmgr.IsElevated()
	if !startedElevated && !installOwnedByCurrentUser(currentPath) {
		return errors.New("manual update requires the executable to be owned by this user in a user-writable install directory; it never escalates privileges")
	}
	_, defaultDataDir, _ := paths.GetDefaultDirs(ProjectName)
	dataDir := firstNonEmpty(backupDataDir, os.Getenv("DATA_DIR"), defaultDataDir)
	if err := stageReleaseBinary(httpClient, release, dataDir); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		if err := applyWindowsManualUpdate(dataDir, latestVersion); err != nil {
			return err
		}
		fmt.Printf("Updated to version %s\n", latestVersion)
		return nil
	}
	if failure := applyStagedUpdateMode(dataDir, startedElevated, true); failure != nil {
		return fmt.Errorf("update %s failed: %w", failure.version, failure.cause)
	}
	fmt.Printf("Updated to version %s\n", latestVersion)
	return nil
}

// Helper functions

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func findRandomPort() (string, error) {
	// Go 1.20+ auto-seeds the global rand; no explicit Seed needed.
	for i := 0; i < 100; i++ {
		port := 64000 + rand.Intn(1000)
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err == nil {
			_ = ln.Close()
			return fmt.Sprintf("%d", port), nil
		}
	}

	return "", fmt.Errorf("could not find available port in range 64000-64999")
}

type portBinding struct {
	Port string
	TLS  bool
}

func joinListenAddress(address, port string) string {
	if strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]") {
		address = strings.TrimSuffix(strings.TrimPrefix(address, "["), "]")
	}
	return net.JoinHostPort(address, port)
}

// parsePortSpec parses the documented single- and dual-port forms. A single
// port is HTTP unless it is 443 or SSL is enabled; a pair is HTTP,HTTPS.
func parsePortSpec(value string, sslEnabled bool) ([]portBinding, error) {
	parts := strings.Split(strings.TrimSpace(value), ",")
	if len(parts) < 1 || len(parts) > 2 {
		return nil, fmt.Errorf("expected PORT or HTTP_PORT,HTTPS_PORT")
	}
	ports := make([]string, len(parts))
	for i, part := range parts {
		part = strings.TrimSpace(part)
		port, err := strconv.Atoi(part)
		if err != nil || port < 0 || port > 65535 {
			return nil, fmt.Errorf("port %q must be an integer from 0 to 65535", part)
		}
		ports[i] = strconv.Itoa(port)
	}
	if len(ports) == 2 {
		if ports[0] == "0" || ports[1] == "0" {
			return nil, fmt.Errorf("dual-port mode requires explicit nonzero ports")
		}
		if ports[0] == ports[1] {
			return nil, fmt.Errorf("HTTP and HTTPS ports must be different")
		}
		if !sslEnabled {
			return nil, fmt.Errorf("dual-port mode requires server.ssl.enabled")
		}
		return []portBinding{{Port: ports[0]}, {Port: ports[1], TLS: true}}, nil
	}
	return []portBinding{{Port: ports[0], TLS: ports[0] == "443" || sslEnabled}}, nil
}

type retainedListener struct{ net.Listener }

func (retainedListener) Close() error { return nil }

type startupRouteSwitcher struct {
	mu      sync.RWMutex
	handler http.Handler
}

func serveHTTPServer(ctx context.Context, srv *http.Server, listener net.Listener, useTLS bool, ready chan<- struct{}) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ready != nil {
		close(ready)
	}
	serveResult := make(chan error, 1)
	go func() {
		if useTLS {
			serveResult <- srv.ServeTLS(listener, "", "")
			return
		}
		serveResult <- srv.Serve(listener)
	}()
	select {
	case err := <-serveResult:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutdownErr := srv.Shutdown(shutdownCtx)
		serveErr := <-serveResult
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return shutdownErr
	}
}

func (s *startupRouteSwitcher) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	handler := s.handler
	s.mu.RUnlock()
	if handler == nil {
		http.Error(w, "service starting", http.StatusServiceUnavailable)
		return
	}
	handler.ServeHTTP(w, r)
}

func (s *startupRouteSwitcher) Set(handler http.Handler) {
	s.mu.Lock()
	s.handler = handler
	s.mu.Unlock()
}

func initializeStartupDatabase(database db.Handle, cfg *config.ApplicationConfig, configDir string) error {
	if err := db.EnsureAppSecrets(database); err != nil {
		return fmt.Errorf("database write: initialize application secrets: %w", err)
	}
	if err := applyPGPRotationJournal(database, configDir); err != nil {
		return fmt.Errorf("database write: resume PGP key rotation: %w", err)
	}
	if err := resumeSecretRotations(database, cfg, configDir); err != nil {
		return fmt.Errorf("database write: resume secret rotation: %w", err)
	}
	if err := scheduler.EnsureSchema(database); err != nil {
		return fmt.Errorf("database write: initialize scheduler schema: %w", err)
	}
	return nil
}

// waitForStartupDatabaseRecovery keeps only the canonical health page/assets
// reachable while database open and initialization steps are retried.
func waitForStartupDatabaseRecovery(ctx context.Context, cfg *config.ApplicationConfig, configDir, dataDir, address string, bindings []portBinding, listeners []net.Listener, airportSvc *airports.AirportDataService, geoipSvc *geoip.GeoIPService, logManager *logging.LogManager, cacheDatabase db.Handle, legacyAppSecrets map[string]string, initialErr error) (db.Handle, []*http.Server, []*startupRouteSwitcher, error) {
	interval, err := time.ParseDuration(cfg.Server.Maintenance.SelfHealing.RetryInterval)
	if err != nil || interval <= 0 {
		interval = 30 * time.Second
	}
	maxAttempts := cfg.Server.Maintenance.SelfHealing.MaxAttempts
	if maxAttempts < 0 {
		maxAttempts = 0
	}
	since := time.Now().UTC()
	reason := "database_connection"
	if initialErr != nil && strings.Contains(strings.ToLower(initialErr.Error()), "database write") {
		reason = "database_write"
	}
	databaseError := "unknown database startup error"
	if initialErr != nil {
		databaseError = initialErr.Error()
	}
	if cfg.Server.Database.Token != "" {
		databaseError = strings.ReplaceAll(databaseError, cfg.Server.Database.Token, "xxxxx")
	}
	if cfg.Server.Database.URL != "" {
		databaseError = strings.ReplaceAll(databaseError, cfg.Server.Database.URL, "database URL")
	}
	log.Printf("Database startup failed (%s): %s; entering read-only maintenance mode and retrying every %s", reason, databaseError, interval)
	if notify.CanSend(cfg) {
		vars := notify.GlobalVars(cfg)
		vars["error"] = databaseError
		vars["since"] = since.Format(time.RFC1123)
		if sendErr := notify.Send(cfg, configDir, "database_error", notifyRecipient(cfg), vars); sendErr != nil {
			log.Printf("Warning: failed to send database error notification: %v", sendErr)
		}
	}

	server.SetHealthMaintenance(&server.MaintenanceHealthInfo{Reason: reason, Since: since, SelfHealing: server.SelfHealingHealthStatus{Enabled: true}})
	maintenanceServer := server.NewServer(airportSvc, geoipSvc, cfg, nil, cacheDatabase, dataDir, configDir, nil)
	defer func() {
		if closeErr := maintenanceServer.CloseCache(); closeErr != nil {
			log.Printf("Warning: failed to close maintenance cache: %v", closeErr)
		}
	}()
	serverConfig := make([]*http.Server, len(bindings))
	switchers := make([]*startupRouteSwitcher, len(bindings))
	for i, binding := range bindings {
		if listeners[i] == nil {
			listeners[i], err = net.Listen("tcp", joinListenAddress(address, binding.Port))
			if err != nil {
				return nil, nil, nil, fmt.Errorf("maintenance listener bind failed: %w", err)
			}
		}
		switchers[i] = &startupRouteSwitcher{handler: server.StartupMaintenanceHandler(maintenanceServer)}
		serverConfig[i] = &http.Server{Handler: switchers[i], ReadTimeout: cfg.Server.Limits.ReadTimeoutDuration(), WriteTimeout: cfg.Server.Limits.WriteTimeoutDuration(), IdleTimeout: cfg.Server.Limits.IdleTimeoutDuration()}
		if binding.TLS {
			manager := ssl.NewSSLManager(toSSLConfig(cfg.Server.SSL, cfg.Server.Security.EncryptionKey, paths.GetSSLDir(ProjectName)))
			serverConfig[i].TLSConfig, err = manager.GetTLSConfig([]string{cfg.Server.FQDN})
			if err != nil {
				log.Printf("Warning: maintenance HTTPS configuration unavailable: %v", err)
			}
		}
		listener := retainedListener{Listener: listeners[i]}
		go func(srv *http.Server, ln net.Listener, useTLS bool) {
			var serveErr error
			if useTLS {
				serveErr = srv.ServeTLS(ln, "", "")
			} else {
				serveErr = srv.Serve(ln)
			}
			if serveErr != nil && serveErr != http.ErrServerClosed {
				log.Printf("Maintenance listener stopped unexpectedly: %v", serveErr)
			}
		}(serverConfig[i], listener, binding.TLS)
	}

	quit := make(chan os.Signal, 1)
	ossignal.Notify(quit, appsignal.ShutdownSignals()...)
	defer ossignal.Stop(quit)
	attempts := 0
	exhaustionNotified := false
	for {
		if maxAttempts == 0 || attempts < maxAttempts {
			attempts++
			now := time.Now().UTC()
			next := now.Add(interval)
			server.SetHealthMaintenance(&server.MaintenanceHealthInfo{Reason: reason, Since: since, SelfHealing: server.SelfHealingHealthStatus{Enabled: true, Attempts: attempts, LastAttempt: &now, NextAttempt: &next}})
			candidate, openErr := db.OpenStoreWithDataDir(cfg.Server.Database, ProjectName, dataDir, legacyAppSecrets)
			if openErr == nil {
				openErr = initializeStartupDatabase(candidate, cfg, configDir)
			}
			if openErr == nil {
				log.Printf("Database startup recovery succeeded after %d attempt(s); resuming normal initialization", attempts)
				if notify.CanSend(cfg) {
					if sendErr := notify.Send(cfg, configDir, "maintenance_recovered", notifyRecipient(cfg), map[string]string{"reason": reason, "duration": time.Since(since).String()}); sendErr != nil {
						log.Printf("Warning: failed to send maintenance recovery notification: %v", sendErr)
					}
				}
				return candidate, serverConfig, switchers, nil
			}
			if candidate != nil {
				_ = candidate.Close()
			}
			log.Printf("Database startup recovery attempt %d failed; retrying in %s", attempts, interval)
			if maxAttempts > 0 && attempts >= maxAttempts {
				lastAttempt := now
				server.SetHealthMaintenance(&server.MaintenanceHealthInfo{Reason: reason, Since: since, SelfHealing: server.SelfHealingHealthStatus{Enabled: false, Exhausted: true, Attempts: attempts, LastAttempt: &lastAttempt, NextAttempt: nil}})
				log.Printf("Database startup recovery reached configured max_attempts=%d; maintenance mode remains active", maxAttempts)
				if logManager != nil {
					if auditErr := logManager.WriteAudit(logging.AuditCategoryServer, fmt.Sprintf("event=server.self_healing_exhausted reason=%q attempts=%d", reason, attempts)); auditErr != nil {
						log.Printf("Warning: failed to audit exhausted startup self-healing: %v", auditErr)
					}
				}
				if !exhaustionNotified && notify.CanSend(cfg) {
					exhaustionNotified = true
					if sendErr := notify.Send(cfg, configDir, "maintenance_exhausted", notifyRecipient(cfg), map[string]string{"reason": reason, "attempts": strconv.Itoa(attempts)}); sendErr != nil {
						log.Printf("Warning: failed to send maintenance exhaustion notification: %v", sendErr)
					}
				}
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-quit:
			timer.Stop()
			for _, srv := range serverConfig {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = srv.Shutdown(ctx)
				cancel()
			}
			return nil, nil, nil, initialErr
		case <-ctx.Done():
			timer.Stop()
			for _, srv := range serverConfig {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = srv.Shutdown(shutdownCtx)
				cancel()
			}
			return nil, nil, nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func httpsPortFromBindings(bindings []portBinding) string {
	for _, binding := range bindings {
		if binding.TLS {
			return binding.Port
		}
	}
	return ""
}

// redirectHTTPToHTTPS redirects clearnet requests to the configured HTTPS
// listener. The SSL manager wraps this handler so ACME HTTP-01 challenges
// are served before the redirect.
func redirectHTTPToHTTPS(next http.Handler, fqdn, httpsPort string, isTrustedProxy func(*http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trustedHTTPS := isTrustedProxy != nil && isTrustedProxy(r) && urlvars.ResolveProto(r, true) == "https"
		if r.TLS != nil || trustedHTTPS || isOverlayOrHealthRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		host := fqdn
		if host == "" {
			host = r.Host
		}
		if parsedHost, _, err := net.SplitHostPort(host); err == nil {
			host = parsedHost
		}
		host = strings.Trim(host, "[]")
		authority := host
		if httpsPort != "443" {
			authority = net.JoinHostPort(host, httpsPort)
		} else if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
			authority = "[" + ip.String() + "]"
		}
		target := "https://" + authority + r.URL.RequestURI()
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
}

func isOverlayOrHealthRequest(r *http.Request) bool {
	requestPath := strings.TrimSuffix(strings.ToLower(r.URL.Path), ".txt")
	if requestPath == "/healthz" || requestPath == "/api/healthz" || strings.HasSuffix(requestPath, "/server/healthz") {
		return true
	}
	host := strings.ToLower(r.Host)
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	return strings.HasSuffix(host, ".onion") || strings.HasSuffix(host, ".b32.i2p")
}

func getServerAccessibleURL(port, configuredHost string, secure bool) string {
	host := configuredHost
	if host == "" {
		host = resolveFQDN()
	}
	if host == "" {
		return ""
	}
	proto := "http"
	if secure || port == "443" {
		proto = "https"
	}
	if port == "80" || port == "443" {
		port = ""
	}
	urlHost := host
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil && ip.To4() == nil {
		urlHost = "[" + ip.String() + "]"
	}
	if port == "" {
		return fmt.Sprintf("%s://%s", proto, urlHost)
	}
	return fmt.Sprintf("%s://%s:%s", proto, urlHost, port)
}

// applyTZEnv sets process-wide time.Local from the TZ env var per AI.md
// PART 0 "Timezone: System timezone or TZ env var" and PART 8 "Runtime
// Variables". An invalid TZ value is logged and ignored (config-rules.md:
// invalid config -> warn, never crash) rather than falling back to the
// system default, since Go's time.LoadLocation already resolves an unset
// or empty TZ to the system zone on its own. The binary embeds
// "time/tzdata" (see the blank import at the top of this file) so this
// works even in the minimal Alpine runtime image, which ships no
// /usr/share/zoneinfo database.
func applyTZEnv() {
	tz := os.Getenv("TZ")
	if tz == "" {
		tz = "America/New_York"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		log.Printf("Warning: invalid TZ value %q: %v — using system default timezone", tz, err)
		return
	}
	time.Local = loc
}

// resolveFQDN follows AI.md PART 8's static fallback order. Request-aware
// proxy headers are resolved separately by server.publicBaseURL.
func resolveFQDN() string {
	return resolveFQDNWithMode(isDevelopmentMode(""))
}

func isDevelopmentMode(modeValue string) bool {
	if modeValue == "" {
		modeValue = os.Getenv("MODE")
	}
	parsed, err := mode.ParseAppMode(modeValue)
	return err == nil && (parsed == mode.AppModeDevelopment || parsed == mode.AppModeDebug)
}

func resolveFQDNWithMode(devMode bool) string {
	hostname, _ := os.Hostname()
	return resolveFQDNFromSources(
		os.Getenv("DOMAIN"),
		hostname,
		os.Getenv("HOSTNAME"),
		urlvars.DiscoveredPublicIP(true),
		urlvars.DiscoveredPublicIP(false),
		devMode,
	)
}

// resolveFQDNFromSources keeps the precedence rules independently testable.
func resolveFQDNFromSources(domainEnv, systemHostname, hostEnv, publicIPv6, publicIPv4 string, devMode bool) string {
	for _, candidate := range strings.Split(domainEnv, ",") {
		candidate = strings.TrimSpace(candidate)
		if !strings.HasSuffix(strings.ToLower(candidate), ".onion") && !strings.HasSuffix(strings.ToLower(candidate), ".i2p") && !strings.HasSuffix(strings.ToLower(candidate), ".exit") && urlvars.IsValidHost(candidate, devMode, ProjectName) {
			return candidate
		}
	}
	for _, candidate := range []string{systemHostname, hostEnv, publicIPv6, publicIPv4} {
		candidate = strings.TrimSpace(candidate)
		ip := net.ParseIP(strings.Trim(candidate, "[]"))
		isConfiguredPublicIP := (candidate == strings.TrimSpace(publicIPv6) || candidate == strings.TrimSpace(publicIPv4)) && urlvars.IsPublicIP(ip)
		if candidate != "" && !isLoopbackHostname(candidate) && (urlvars.IsValidHost(candidate, devMode, ProjectName) || isConfiguredPublicIP) {
			return candidate
		}
	}
	return ""
}

func isLoopbackHostname(host string) bool {
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// resolveSchedulerLocation parses server.scheduler.timezone (AI.md PART 18)
// and falls back to the specified default when it is empty or invalid.
func resolveSchedulerLocation(timezone string) *time.Location {
	const defaultTimezone = "America/New_York"
	if timezone != "" {
		if loc, err := time.LoadLocation(timezone); err == nil {
			return loc
		} else {
			log.Printf("Warning: invalid server.scheduler.timezone %q: %v — using default %q", timezone, err, defaultTimezone)
		}
	} else {
		return loadDefaultSchedulerLocation(defaultTimezone)
	}
	return loadDefaultSchedulerLocation(defaultTimezone)
}

func loadDefaultSchedulerLocation(defaultTimezone string) *time.Location {
	loc, err := time.LoadLocation(defaultTimezone)
	if err == nil {
		return loc
	}
	log.Printf("Warning: could not load scheduler default timezone %q: %v — using UTC", defaultTimezone, err)
	return time.UTC
}

// colorSetting holds the validated color mode or canonical truthy/falsey value
// for the startup banner's color priority.
var (
	colorSetting       = "auto"
	outputEmojiSetting *bool
)

// resolveColorSetting accepts auto or any configured truthy/falsey value,
// canonicalizes it for the display helpers, and stores it for the startup banner.
func resolveColorSetting(color string) (string, error) {
	color = strings.TrimSpace(color)
	if color == "" || color == "auto" {
		color = "auto"
	} else if enabled, err := config.ParseBool(color, false); err == nil {
		if enabled {
			color = "yes"
		} else {
			color = "no"
		}
	} else {
		return "", fmt.Errorf("invalid --color value: %s (must be auto or a truthy/falsey value)", color)
	}
	colorSetting = color
	return colorSetting, nil
}

func resolveOutputColor(value string, flagSet bool, environment string) (string, error) {
	if flagSet || strings.TrimSpace(environment) == "" {
		return value, nil
	}
	environment = strings.TrimSpace(environment)
	if environment == "auto" {
		return environment, nil
	}
	enabled, err := config.ParseBool(environment, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "WARN: ignoring invalid AIRPORTS_OUTPUT_COLOR value %q; using configuration or automatic output policy\n", environment)
		return "auto", nil
	}
	if enabled {
		return "yes", nil
	}
	return "no", nil
}

func resolveOutputEmoji(configured *bool, environment string) (*bool, error) {
	if strings.TrimSpace(environment) == "" {
		return configured, nil
	}
	enabled, err := config.ParseBool(strings.TrimSpace(environment), false)
	if err != nil {
		return nil, fmt.Errorf("invalid AIRPORTS_OUTPUT_EMOJI value %q", environment)
	}
	return &enabled, nil
}

// emojiEnabled delegates to the shared AI.md PART 7 priority helper.
func emojiEnabled() bool {
	return display.EmojiEnabled(outputEmojiSetting)
}

// getEmoji returns the named emoji, or an empty string when decorative
// output is disabled per emojiEnabled().
func getEmoji(name string) string {
	if !emojiEnabled() {
		return ""
	}
	emojis := map[string]string{
		"plane":   "✈️",
		"link":    "🔗",
		"check":   "✓",
		"cross":   "✗",
		"warning": "⚠️",
		"info":    "ℹ️",
		"success": "✅",
		"error":   "❌",
		"folder":  "📁",
		"file":    "📄",
		"gear":    "⚙️",
		"rocket":  "🚀",
	}
	if e, ok := emojis[name]; ok {
		return e
	}
	return ""
}
