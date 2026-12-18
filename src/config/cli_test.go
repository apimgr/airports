package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadParsesFlagsAndBuildsAggregateConfig(t *testing.T) {
	configDir := filepath.Join(newTestDir(t), "config")
	cfg, err := Load([]string{"--port=8090", "--config", configDir, "--i2p", "--version"})
	if err != nil {
		t.Fatalf("Load(): %v", err)
	}
	if cfg.Launch.Port != "8090" || cfg.Launch.ConfigDir != configDir || !cfg.Launch.EnableI2P || !cfg.Launch.I2PFlagSet || !cfg.Launch.ShowVersion {
		t.Fatalf("Load() launch config = %+v", cfg.Launch)
	}
	if cfg.Server.Port != "" || cfg.Web.Reports.RateLimitPerMinute != 0 {
		t.Fatalf("Load() should leave file-backed configuration for app.Run: %+v", cfg)
	}
}

func TestLoadExtractsCommandsAndReportsArgumentErrors(t *testing.T) {
	t.Run("scheduler", func(t *testing.T) {
		cfg, err := Load([]string{"scheduler", "show", "daily"})
		if err != nil {
			t.Fatalf("Load(): %v", err)
		}
		if !cfg.Launch.SchedulerFound || cfg.Launch.SchedulerAction != "show" || cfg.Launch.SchedulerTaskID != "daily" {
			t.Fatalf("Load() launch config = %+v", cfg.Launch)
		}
	})

	t.Run("email parse error", func(t *testing.T) {
		cfg, err := Load([]string{"email", "send", "--to"})
		if err != nil {
			t.Fatalf("Load() should defer command argument errors: %v", err)
		}
		if cfg.Launch.EmailParseError == nil || cfg.Launch.EmailParseError.Error() != "--to requires an address" {
			t.Fatalf("EmailParseError = %v", cfg.Launch.EmailParseError)
		}
	})
}

func TestLoadRejectsUnsafePaths(t *testing.T) {
	if _, err := Load([]string{"--data=../outside"}); err == nil {
		t.Fatal("Load() accepted a path containing traversal")
	} else {
		var usageError UsageError
		if !errors.As(err, &usageError) {
			t.Fatalf("unsafe flag path error = %T, want UsageError", err)
		}
	}
}

func TestLoadClassifiesFlagAndEnvironmentErrors(t *testing.T) {
	if _, err := Load([]string{"--unknown"}); err == nil {
		t.Fatal("Load() accepted an unknown flag")
	} else {
		var usageError UsageError
		if !errors.As(err, &usageError) {
			t.Fatalf("unknown flag error = %T, want UsageError", err)
		}
	}
	if _, err := Load([]string{"unknown"}); err == nil {
		t.Fatal("Load() accepted an unknown positional argument")
	} else {
		var usageError UsageError
		if !errors.As(err, &usageError) {
			t.Fatalf("unknown positional argument error = %T, want UsageError", err)
		}
	}

	t.Setenv("CONFIG_DIR", "../outside")
	if _, err := Load(nil); err == nil {
		t.Fatal("Load() accepted an unsafe path environment variable")
	} else {
		var usageError UsageError
		if errors.As(err, &usageError) {
			t.Fatalf("unsafe environment path error = %T, want configuration error", err)
		}
	}
}

func TestExtractUpdateFlag(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantFound  bool
		wantAction string
		wantBranch string
		wantRemain []string
	}{
		{"no update flag", []string{"--port", "8080"}, false, "yes", "", []string{"--port", "8080"}},
		{"bare --update defaults yes", []string{"--update"}, true, "yes", "", []string{}},
		{"--update check", []string{"--update", "check"}, true, "check", "", []string{}},
		{"--update yes explicit", []string{"--update", "yes"}, true, "yes", "", []string{}},
		{"--update=check inline", []string{"--update=check"}, true, "check", "", []string{}},
		{"--update branch stable", []string{"--update", "branch", "stable"}, true, "branch", "stable", []string{}},
		{"--update=branch inline then value", []string{"--update=branch", "beta"}, true, "branch", "", []string{"beta"}},
		{"non-update flags preserved", []string{"--debug", "--update", "check", "--color", "no"}, true, "check", "", []string{"--debug", "--color", "no"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			found, action, branch, remaining := extractUpdateFlag(test.args)
			if found != test.wantFound || action != test.wantAction || branch != test.wantBranch || !reflect.DeepEqual(remaining, test.wantRemain) {
				t.Fatalf("extractUpdateFlag(%v) = %t, %q, %q, %v", test.args, found, action, branch, remaining)
			}
		})
	}
}

func TestExtractMaintenanceFlagAndNormalizeSubcommands(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		found       bool
		action      string
		target      string
		includeSSL  bool
		includeData bool
		remaining   []string
	}{
		{"backup target", []string{"--maintenance", "backup", "/tmp/backup.tar.gz", "--config", "/cfg"}, true, "backup", "/tmp/backup.tar.gz", false, false, []string{"--config", "/cfg"}},
		{"backup modifiers after target", []string{"--maintenance", "backup", "/tmp/backup.tar.gz", "--include-ssl", "--include-data"}, true, "backup", "/tmp/backup.tar.gz", true, true, nil},
		{"backup modifiers before target", []string{"--maintenance", "backup", "--include-data", "/tmp/backup.tar.gz"}, true, "backup", "/tmp/backup.tar.gz", false, true, nil},
		{"backup test target", []string{"--maintenance", "backup", "test", "/tmp/backup.tar.gz"}, true, "backup", "test /tmp/backup.tar.gz", false, false, nil},
		{"inline help", []string{"--maintenance=--help", "--version"}, true, "help", "", false, false, []string{"--version"}},
		{"compliance report", []string{"--maintenance", "compliance", "report"}, true, "compliance", "report", false, false, nil},
		{"bare maintenance flag", []string{"--maintenance", "--debug"}, false, "", "", false, false, []string{"--maintenance", "--debug"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			found, action, target, includeSSL, includeData, remaining := extractMaintenanceFlag(test.args)
			if found != test.found || action != test.action || target != test.target || includeSSL != test.includeSSL || includeData != test.includeData || strings.Join(remaining, "\x00") != strings.Join(test.remaining, "\x00") {
				t.Fatalf("extractMaintenanceFlag(%v) = %t, %q, %q, %t, %t, %v", test.args, found, action, target, includeSSL, includeData, remaining)
			}
		})
	}
	for _, action := range []string{"backup", "restore", "update", "mode", "setup", "pgp", "secret", "token", "data", "compliance", "help", "--help"} {
		if !isMaintenanceAction(action) {
			t.Errorf("isMaintenanceAction(%q) = false", action)
		}
	}
	if isMaintenanceAction("unknown") {
		t.Error("isMaintenanceAction(unknown) = true")
	}

	for _, test := range []struct {
		args []string
		want []string
	}{
		{[]string{"--maintenance", "email", "test", "--dry-run"}, []string{"email", "test", "--dry-run"}},
		{[]string{"--maintenance=tor", "status"}, []string{"tor", "status"}},
		{[]string{"--maintenance", "backup"}, []string{"--maintenance", "backup"}},
		{[]string{"--debug", "email", "test"}, []string{"--debug", "email", "test"}},
	} {
		if got := normalizeMaintenanceSubcommands(test.args); !reflect.DeepEqual(got, test.want) {
			t.Errorf("normalizeMaintenanceSubcommands(%v) = %v, want %v", test.args, got, test.want)
		}
	}

	args := []string{"--maintenance", "security", "update", "sec_0123456789abcdef", "--comment", "Needs coordinated disclosure", "--config", "/cfg"}
	found, action, target, _, _, remaining := extractMaintenanceFlag(args)
	if !found || action != "security" || target != strings.Join([]string{"update", "sec_0123456789abcdef", "--comment", "Needs coordinated disclosure"}, "\x00") || !reflect.DeepEqual(remaining, []string{"--config", "/cfg"}) {
		t.Fatalf("extractMaintenanceFlag(security) = %t, %q, %q, %v", found, action, target, remaining)
	}
}

func TestExtractOtherCommands(t *testing.T) {
	for _, test := range []struct {
		args      []string
		wantFound bool
		wantAct   string
		wantRest  []string
	}{
		{[]string{"--service", "--install", "--debug"}, true, "--install", []string{"--debug"}},
		{[]string{"--service=restart", "--version"}, true, "restart", []string{"--version"}},
		{[]string{"--service", "--debug"}, true, "help", []string{"--debug"}},
		{[]string{"--version"}, false, "", []string{"--version"}},
	} {
		found, action, remaining := extractServiceFlag(test.args)
		if found != test.wantFound || action != test.wantAct || !reflect.DeepEqual(remaining, test.wantRest) {
			t.Errorf("extractServiceFlag(%v) = %t, %q, %v", test.args, found, action, remaining)
		}
	}
	for _, test := range []struct {
		args   []string
		found  bool
		action string
		taskID string
	}{
		{[]string{"scheduler", "show", "health_check"}, true, "show", "health_check"},
		{[]string{"scheduler"}, true, "", ""},
		{[]string{"--help"}, false, "", ""},
	} {
		found, action, taskID, _ := extractSchedulerCommand(test.args)
		if found != test.found || action != test.action || taskID != test.taskID {
			t.Errorf("extractSchedulerCommand(%v) = %t, %q, %q", test.args, found, action, taskID)
		}
	}
	for _, test := range []struct {
		args     []string
		found    bool
		action   string
		sub      string
		argument string
	}{
		{[]string{"tor", "vanity", "start", "AB"}, true, "vanity", "start", "AB"},
		{[]string{"tor", "vanity", "apply"}, true, "vanity", "apply", ""},
		{[]string{"tor", "import-keys", "keys.zip"}, true, "import-keys", "", "keys.zip"},
		{[]string{"tor", "status"}, true, "status", "", ""},
		{[]string{"--version"}, false, "", "", ""},
	} {
		found, action, sub, argument, _ := extractTorCommand(test.args)
		if found != test.found || action != test.action || sub != test.sub || argument != test.argument {
			t.Errorf("extractTorCommand(%v) = %t, %q, %q, %q", test.args, found, action, sub, argument)
		}
	}
}

func TestExtractEmailFlag(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantFound   bool
		wantAction  string
		wantAddress string
		wantDryRun  bool
		wantError   bool
		wantRemain  []string
	}{
		{"no email keyword", []string{"--port", "8080"}, false, "", "", false, false, []string{"--port", "8080"}},
		{"bare email", []string{"email"}, true, "", "", false, false, []string{}},
		{"email test", []string{"email", "test"}, true, "test", "", false, false, []string{}},
		{"email test address", []string{"email", "test", "person@example.com"}, true, "test", "person@example.com", false, false, []string{}},
		{"email test --to", []string{"email", "test", "--to", "person@example.com"}, true, "test", "person@example.com", false, false, []string{}},
		{"email test --to equals", []string{"email", "test", "--to=person@example.com"}, true, "test", "person@example.com", false, false, []string{}},
		{"email dry run", []string{"email", "test", "--dry-run"}, true, "test", "", true, false, []string{}},
		{"missing recipient", []string{"email", "test", "--to"}, true, "test", "", false, true, []string{}},
		{"email not first arg", []string{"--debug", "email", "test"}, false, "", "", false, false, []string{"--debug", "email", "test"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			found, action, address, dryRun, remaining, parseErr := extractEmailFlag(test.args)
			if found != test.wantFound || action != test.wantAction || address != test.wantAddress || dryRun != test.wantDryRun || (parseErr != nil) != test.wantError || !reflect.DeepEqual(remaining, test.wantRemain) {
				t.Fatalf("extractEmailFlag(%v) = %t, %q, %q, %t, %v, %v", test.args, found, action, address, dryRun, remaining, parseErr)
			}
		})
	}
}
