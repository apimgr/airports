package config

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/apimgr/airports/src/paths"
	"github.com/apimgr/airports/src/shellcompl"
)

// LaunchConfig contains command-line options parsed before application startup.
type LaunchConfig struct {
	Port, Address, ConfigDir, DataDir, CacheDir, LogDir, PIDFile, BackupDir, BaseURL, Mode string
	Color, Lang                                                                            string
	ColorSet                                                                               bool
	BinaryName                                                                             string
	Debug, DebugFlagSet, Daemon, EnableI2P, I2PFlagSet, Maintenance                        bool
	ShowVersion, ShowStatus, ShowHelp                                                      bool
	UpdateFound                                                                            bool
	UpdateAction, UpdateBranch                                                             string
	ShellFound                                                                             bool
	ShellAction, ShellName                                                                 string
	SchedulerFound                                                                         bool
	SchedulerAction, SchedulerTaskID                                                       string
	EmailFound, EmailDryRun                                                                bool
	EmailAction, EmailAddress                                                              string
	EmailParseError                                                                        error
	TorFound                                                                               bool
	TorAction, TorSubAction, TorArgument                                                   string
	ServiceFound                                                                           bool
	ServiceAction                                                                          string
	MaintenanceCommandFound                                                                bool
	MaintenanceAction, MaintenanceTarget                                                   string
	BackupIncludeSSL, BackupIncludeData                                                    bool
}

// UsageError marks an invalid command-line argument that should exit with
// status 2 and include the binary's --help hint.
type UsageError struct{ Err error }

func (err UsageError) Error() string { return err.Err.Error() }

func (err UsageError) Unwrap() error { return err.Err }

// Load parses process flags and environment-backed paths without loading
// file-backed server configuration; app.Run loads those files during startup.
func Load(args []string) (*ServerConfig, error) {
	launch := LaunchConfig{Color: "auto"}
	commandArgs := normalizeMaintenanceSubcommands(args)
	launch.UpdateFound, launch.UpdateAction, launch.UpdateBranch, commandArgs = extractUpdateFlag(commandArgs)
	launch.ShellFound, launch.ShellAction, launch.ShellName, commandArgs = shellcompl.Extract(commandArgs)
	launch.SchedulerFound, launch.SchedulerAction, launch.SchedulerTaskID, commandArgs = extractSchedulerCommand(commandArgs)
	launch.EmailFound, launch.EmailAction, launch.EmailAddress, launch.EmailDryRun, commandArgs, launch.EmailParseError = extractEmailFlag(commandArgs)
	launch.TorFound, launch.TorAction, launch.TorSubAction, launch.TorArgument, commandArgs = extractTorCommand(commandArgs)
	launch.ServiceFound, launch.ServiceAction, commandArgs = extractServiceFlag(commandArgs)
	launch.MaintenanceCommandFound, launch.MaintenanceAction, launch.MaintenanceTarget, launch.BackupIncludeSSL, launch.BackupIncludeData, commandArgs = extractMaintenanceFlag(commandArgs)

	flags := flag.NewFlagSet("airports", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&launch.Port, "port", "", "HTTP port")
	flags.StringVar(&launch.Address, "address", "", "Listen address")
	flags.StringVar(&launch.ConfigDir, "config", "", "Configuration directory")
	flags.StringVar(&launch.DataDir, "data", "", "Data directory")
	flags.StringVar(&launch.Mode, "mode", "", "Application mode: production, development, debug")
	flags.BoolVar(&launch.ShowVersion, "version", false, "Show version and exit")
	flags.BoolVar(&launch.ShowVersion, "v", false, "Show version and exit")
	flags.BoolVar(&launch.ShowStatus, "status", false, "Show server status and exit")
	flags.BoolVar(&launch.ShowHelp, "help", false, "Show help message")
	flags.BoolVar(&launch.ShowHelp, "h", false, "Show help message")
	flags.BoolVar(&launch.Debug, "debug", false, "Enable debug mode")
	flags.StringVar(&launch.Color, "color", "auto", "Color output: auto, on, off (or another truthy/falsey value)")
	flags.StringVar(&launch.Lang, "lang", "", "Language code")
	flags.StringVar(&launch.BackupDir, "backup", "", "Backup directory")
	flags.StringVar(&launch.CacheDir, "cache", "", "Cache directory")
	flags.StringVar(&launch.LogDir, "log", "", "Log directory")
	flags.StringVar(&launch.PIDFile, "pid", "", "PID file path")
	flags.StringVar(&launch.BaseURL, "baseurl", "", "URL path prefix")
	flags.BoolVar(&launch.Daemon, "daemon", false, "Daemonize")
	flags.BoolVar(&launch.EnableI2P, "i2p", false, "Enable the optional I2P eepsite")
	flags.BoolVar(&launch.Maintenance, "maintenance", false, "Start in maintenance mode")
	if err := flags.Parse(commandArgs); err != nil {
		return nil, UsageError{Err: err}
	}
	if remaining := flags.Args(); len(remaining) > 0 {
		return nil, UsageError{Err: fmt.Errorf("unexpected argument %q", remaining[0])}
	}
	flags.Visit(func(current *flag.Flag) {
		if current.Name == "i2p" {
			launch.I2PFlagSet = true
		}
		if current.Name == "debug" {
			launch.DebugFlagSet = true
		}
		if current.Name == "color" {
			launch.ColorSet = true
		}
	})

	for _, override := range []struct {
		name  string
		value *string
	}{
		{name: "--config", value: &launch.ConfigDir},
		{name: "--data", value: &launch.DataDir},
		{name: "--cache", value: &launch.CacheDir},
		{name: "--log", value: &launch.LogDir},
		{name: "--backup", value: &launch.BackupDir},
		{name: "--pid", value: &launch.PIDFile},
	} {
		if *override.value == "" {
			continue
		}
		safe, err := paths.SafeDirPath(*override.value)
		if err != nil {
			return nil, UsageError{Err: fmt.Errorf("invalid %s path: %w", override.name, err)}
		}
		*override.value = safe
	}
	for _, variable := range []string{"CONFIG_DIR", "DATA_DIR", "CACHE_DIR", "LOG_DIR", "BACKUP_DIR", "PID_FILE"} {
		value := os.Getenv(variable)
		if value == "" {
			continue
		}
		safe, err := paths.SafeDirPath(value)
		if err != nil {
			return nil, fmt.Errorf("invalid %s path: %w", variable, err)
		}
		if err := os.Setenv(variable, safe); err != nil {
			return nil, fmt.Errorf("invalid %s path: %w", variable, err)
		}
	}
	return &ServerConfig{Launch: launch}, nil
}

func extractUpdateFlag(args []string) (found bool, action, branch string, remaining []string) {
	action = "yes"
	remaining = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, inlineValue, hasInlineValue := arg, "", false
		if strings.HasPrefix(arg, "-") {
			trimmed := strings.TrimLeft(arg, "-")
			if idx := strings.IndexByte(trimmed, '='); idx >= 0 {
				name, inlineValue, hasInlineValue = trimmed[:idx], trimmed[idx+1:], true
			} else {
				name = trimmed
			}
		}
		if name != "update" {
			remaining = append(remaining, arg)
			continue
		}
		found = true
		value, consumedNext := inlineValue, false
		if !hasInlineValue && i+1 < len(args) {
			switch args[i+1] {
			case "check", "yes", "branch", "--help", "-h":
				value, consumedNext = args[i+1], true
			}
		}
		switch value {
		case "", "yes":
			action = "yes"
		case "check":
			action = "check"
		case "branch":
			action = "branch"
			if consumedNext && i+2 < len(args) {
				branch = args[i+2]
				i++
			}
		case "--help", "-h":
			action = "help"
		default:
			action = value
		}
		if consumedNext {
			i++
		}
	}
	return found, action, branch, remaining
}

func extractServiceFlag(args []string) (found bool, action string, remaining []string) {
	remaining = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg, value := args[i], ""
		name := arg
		if strings.HasPrefix(arg, "-") {
			trimmed := strings.TrimLeft(arg, "-")
			if idx := strings.IndexByte(trimmed, '='); idx >= 0 {
				name, value = trimmed[:idx], trimmed[idx+1:]
			} else {
				name = trimmed
			}
		}
		if name != "service" {
			remaining = append(remaining, arg)
			continue
		}
		found = true
		if value == "" && i+1 < len(args) {
			switch args[i+1] {
			case "start", "stop", "restart", "reload", "--install", "--uninstall", "--disable", "--help", "help":
				value = args[i+1]
				i++
			}
		}
		if value == "" {
			value = "help"
		}
		if value == "--help" {
			value = "help"
		}
		action = value
	}
	return found, action, remaining
}

func extractSchedulerCommand(args []string) (found bool, action, taskID string, remaining []string) {
	if len(args) == 0 || args[0] != "scheduler" {
		return false, "", "", args
	}
	if len(args) > 1 {
		action = args[1]
	}
	if len(args) > 2 {
		taskID = args[2]
	}
	return true, action, taskID, args[len(args):]
}

func extractEmailFlag(args []string) (found bool, action, address string, dryRun bool, remaining []string, parseErr error) {
	if len(args) == 0 || args[0] != "email" {
		return false, "", "", false, args, nil
	}
	found = true
	if len(args) > 1 {
		action = args[1]
	}
	for index := 2; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--dry-run":
			dryRun = true
		case argument == "--to":
			if index+1 >= len(args) || strings.HasPrefix(args[index+1], "-") {
				parseErr = fmt.Errorf("--to requires an address")
				return found, action, address, dryRun, args[len(args):], parseErr
			}
			index++
			address = args[index]
		case strings.HasPrefix(argument, "--to="):
			address = strings.TrimPrefix(argument, "--to=")
			if address == "" {
				parseErr = fmt.Errorf("--to requires an address")
				return found, action, address, dryRun, args[len(args):], parseErr
			}
		case strings.HasPrefix(argument, "-"):
			parseErr = fmt.Errorf("unknown email option %q", argument)
			return found, action, address, dryRun, args[len(args):], parseErr
		case address == "":
			address = argument
		default:
			parseErr = fmt.Errorf("unexpected email argument %q", argument)
			return found, action, address, dryRun, args[len(args):], parseErr
		}
	}
	return found, action, address, dryRun, args[len(args):], nil
}

func extractTorCommand(args []string) (found bool, action, subAction, argument string, remaining []string) {
	if len(args) == 0 || args[0] != "tor" {
		return false, "", "", "", args
	}
	action = ""
	if len(args) > 1 {
		action = args[1]
	}
	switch action {
	case "vanity":
		if len(args) > 2 {
			subAction = args[2]
		}
		if subAction == "start" && len(args) > 3 {
			argument = args[3]
		}
	case "import-keys":
		if len(args) > 2 {
			argument = args[2]
		}
	}
	return true, action, subAction, argument, args[len(args):]
}

func extractMaintenanceFlag(args []string) (found bool, action, target string, includeSSL, includeData bool, remaining []string) {
	remaining = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, inlineValue := arg, ""
		if strings.HasPrefix(arg, "-") {
			trimmed := strings.TrimLeft(arg, "-")
			if idx := strings.IndexByte(trimmed, '='); idx >= 0 {
				name, inlineValue = trimmed[:idx], trimmed[idx+1:]
			} else {
				name = trimmed
			}
		}
		if name != "maintenance" {
			remaining = append(remaining, arg)
			continue
		}
		next := inlineValue
		if next == "" && i+1 < len(args) {
			next = args[i+1]
		}
		if !isMaintenanceAction(next) {
			remaining = append(remaining, arg)
			continue
		}
		found = true
		if next == "--help" {
			next = "help"
		}
		action = next
		if inlineValue == "" {
			i++
		}
		if action == "backup" || action == "restore" || action == "mode" || action == "security" || action == "pgp" || action == "secret" || action == "token" || action == "data" || action == "compliance" || action == "scheduler" {
			var values []string
			for i+1 < len(args) {
				nextArg := args[i+1]
				if action == "backup" && nextArg == "--include-ssl" {
					includeSSL = true
					i++
					continue
				}
				if action == "backup" && nextArg == "--include-data" {
					includeData = true
					i++
					continue
				}
				if strings.HasPrefix(nextArg, "-") && (action != "security" || !isSecurityMaintenanceOption(nextArg)) && (action != "data" || nextArg != "--owner" && nextArg != "--output" && nextArg != "--yes" && nextArg != "-") {
					break
				}
				i++
				values = append(values, args[i])
				if action == "backup" && values[0] == "test" && len(values) == 1 {
					continue
				}
				if action == "backup" && len(values) >= 2 || action == "restore" || action == "mode" || action == "compliance" {
					break
				}
				if action == "token" && (len(values) == 1 && values[0] == "list" || len(values) == 2) {
					break
				}
				if action == "secret" && (len(values) == 2 || len(values) == 1 && values[0] != "rotate") {
					break
				}
				if action == "scheduler" && len(values) >= 2 {
					break
				}
				if action == "pgp" && (values[0] == "generate" || values[0] == "rotate" || values[0] == "publish" || values[0] == "delete" || len(values) >= 3) {
					break
				}
				if action == "security" && len(values) == 1 && (values[0] == "list" || values[0] == "show") {
					continue
				}
			}
			separator := " "
			if action == "security" {
				separator = "\x00"
			}
			target = strings.Join(values, separator)
		}
	}
	return found, action, target, includeSSL, includeData, remaining
}

func isMaintenanceAction(action string) bool {
	switch action {
	case "backup", "restore", "update", "mode", "security", "setup", "pgp", "secret", "token", "data", "compliance", "scheduler", "help", "--help":
		return true
	default:
		return false
	}
}

func normalizeMaintenanceSubcommands(args []string) []string {
	result := append([]string(nil), args...)
	for index := 0; index < len(result); index++ {
		arg := result[index]
		if (arg == "--maintenance" || arg == "-maintenance") && index+1 < len(result) && (result[index+1] == "email" || result[index+1] == "tor") {
			return append(result[:index], result[index+1:]...)
		}
		for _, prefix := range []string{"--maintenance=", "-maintenance="} {
			if strings.HasPrefix(arg, prefix) {
				value := strings.TrimPrefix(arg, prefix)
				if value == "email" || value == "tor" {
					result[index] = value
					return result
				}
			}
		}
	}
	return result
}

func isSecurityMaintenanceOption(arg string) bool {
	name := strings.TrimLeft(arg, "-")
	if index := strings.IndexByte(name, '='); index >= 0 {
		name = name[:index]
	}
	switch name {
	case "status", "comment", "disclosure-date", "severity":
		return true
	default:
		return false
	}
}
