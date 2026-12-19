package config

import (
	"bytes"
	"encoding/base64"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/common/secret"
	"github.com/apimgr/airports/src/paths"
	"gopkg.in/yaml.v3"
)

// newTestDir creates a private directory in the project-scoped OS temp tree.
func newTestDir(t *testing.T) string {
	t.Helper()
	dir, err := paths.CreateTempDir()
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove test temp directory: %v", err)
		}
	})
	return dir
}

// resetGlobalState clears the package-level current/configPath globals so
// tests do not leak state into each other (this package has mutable global
// state shared with bool_test.go's tests, none of which touch it, but
// config_test.go tests must not interfere with each other).
func resetGlobalState(t *testing.T) {
	t.Helper()
	mu.Lock()
	current = nil
	configPath = ""
	configSources = make(map[string]configValueSource)
	persistedConfig = nil
	configConflict = false
	configConflictWarningLogged = false
	configMigrationBackupNeeded = false
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		current = nil
		configPath = ""
		configSources = make(map[string]configValueSource)
		persistedConfig = nil
		configConflict = false
		configConflictWarningLogged = false
		configMigrationBackupNeeded = false
		mu.Unlock()
	})
}

func TestValidateConfigPreservesRequiredLanguages(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.I18n.Supported = []string{"ja"}
	cfg.Server.I18n.DefaultLanguage = "ja"
	validateConfig(cfg)
	want := []string{"ja", "en", "es", "fr", "ar", "de", "it"}
	if strings.Join(cfg.Server.I18n.Supported, ",") != strings.Join(want, ",") {
		t.Errorf("I18n.Supported = %v, want required languages added to requested locale", cfg.Server.I18n.Supported)
	}
	if cfg.Server.I18n.DefaultLanguage != "ja" {
		t.Errorf("I18n.DefaultLanguage = %q, want ja", cfg.Server.I18n.DefaultLanguage)
	}
}

func TestDefaultApplicationConfig(t *testing.T) {
	cfg := DefaultApplicationConfig()
	if cfg.Web.Reports.RateLimitPerMinute != 60 || cfg.Web.Reports.RateLimitPerIPBurst != 10 {
		t.Errorf("Web.Reports = %+v, want AI.md report intake defaults", cfg.Web.Reports)
	}
	if cfg.Server.Privacy.Consent.Policy.Version != "1" {
		t.Errorf("Consent.Policy.Version = %q, want default version 1", cfg.Server.Privacy.Consent.Policy.Version)
	}
	antispam := cfg.Server.Pages.Contact.Antispam
	if !antispam.Honeypot || antispam.MinFillSeconds != 3 || antispam.MaxAgeSeconds != 43200 || antispam.PerIP != 5 || antispam.PerEmail != 3 || antispam.Global != 60 || antispam.Window != "1h" || antispam.MaxLinks != 10 || !antispam.RejectMarkup || antispam.Strikes != 3 || antispam.BanHours != 24 || antispam.ReviewMinSeconds != 2 || antispam.ReviewMaxSeconds != 900 || antispam.DuplicateWindowHours != 24 {
		t.Errorf("Contact.Antispam = %+v, want AI.md PART 16 defaults", antispam)
	}
	if cfg.Server.Limits != (LimitsConfig{MaxBodySize: "10MB", ReadTimeout: "30s", WriteTimeout: "30s", IdleTimeout: "120s"}) {
		t.Errorf("Server.Limits = %+v, want PART 12 defaults", cfg.Server.Limits)
	}
	if !cfg.Server.Compression.Enabled || cfg.Server.Compression.Level != 5 || strings.Join(cfg.Server.Compression.Types, ",") != strings.Join(defaultCompressionTypes, ",") {
		t.Errorf("Server.Compression = %+v, want enabled level 5 and default MIME types", cfg.Server.Compression)
	}
	if cfg.Server.Lang != "auto" {
		t.Errorf("Lang = %q, want auto", cfg.Server.Lang)
	}
	if cfg.Server.BaseURL != "/" {
		t.Errorf("BaseURL = %q, want /", cfg.Server.BaseURL)
	}
	if cfg.Server.URLDetection != (URLDetectionConfig{Learning: true, MinSamples: 3, SampleWindow: "5m", LogChanges: true, LiveReload: true}) {
		t.Errorf("URLDetection = %+v, want the AI.md defaults", cfg.Server.URLDetection)
	}
	if cfg.Server.Address != "[::]" {
		t.Errorf("Address = %q, want [::]", cfg.Server.Address)
	}
	if cfg.Server.Mode != "production" {
		t.Errorf("Mode = %q, want production", cfg.Server.Mode)
	}
	if cfg.Server.I18n.DefaultLanguage != "en" {
		t.Errorf("I18n.DefaultLanguage = %q, want en", cfg.Server.I18n.DefaultLanguage)
	}
	wantLanguages := i18n.RegisteredLanguageCodes()
	if strings.Join(cfg.Server.I18n.Supported, ",") != strings.Join(wantLanguages, ",") {
		t.Errorf("I18n.Supported = %v, want %v", cfg.Server.I18n.Supported, wantLanguages)
	}
	if !cfg.Server.Privacy.Data.StoredOnServer {
		t.Error("Privacy.Data.StoredOnServer = false, want true")
	}
	if cfg.Server.Update.Branch != "stable" {
		t.Errorf("Update.Branch = %q, want stable", cfg.Server.Update.Branch)
	}
	if cfg.Server.Tokens != (OwnerTokensConfig{MaxLinked: 25, CookieMaxAge: "1y", IdlePurgeDays: 0}) {
		t.Errorf("Server.Tokens = %+v, want PART 8 defaults", cfg.Server.Tokens)
	}
	if cfg.Server.Update.AutoInstall {
		t.Error("Update.AutoInstall = true, want false")
	}
	if cfg.Server.Update.DeferDays != 0 {
		t.Errorf("Update.DeferDays = %d, want 0", cfg.Server.Update.DeferDays)
	}
	if !cfg.Server.Scheduler.Enabled {
		t.Error("Scheduler.Enabled = false, want true")
	}
	if cfg.Server.SSL.Enabled {
		t.Error("SSL.Enabled = true, want false")
	}
	if cfg.Server.GeoIP.UnknownBehavior != "allow" || cfg.Server.GeoIP.TorBehavior != "allow" {
		t.Errorf("GeoIP unknown/Tor behavior = %q/%q, want allow/allow", cfg.Server.GeoIP.UnknownBehavior, cfg.Server.GeoIP.TorBehavior)
	}
	if cfg.Web.UI.Theme != "dark" {
		t.Errorf("Theme = %q, want dark", cfg.Web.UI.Theme)
	}
	if len(cfg.Server.CORS.AllowedOrigins) != 1 || cfg.Server.CORS.AllowedOrigins[0] != "*" {
		t.Errorf("CORS.AllowedOrigins = %v, want [*]", cfg.Server.CORS.AllowedOrigins)
	}
	// Slices must be non-nil so they marshal as [] not null.
	if cfg.Server.GeoIP.AllowCountries == nil {
		t.Error("AllowCountries is nil, want empty slice")
	}
	if len(cfg.Web.Robots.Allow) == 0 {
		t.Error("Web.Robots.Allow should have default entries")
	}
	ad := cfg.Server.Security.AbuseDetection
	if ad.RequestFlood.Multiplier != 10 {
		t.Errorf("AbuseDetection.RequestFlood.Multiplier = %d, want 10", ad.RequestFlood.Multiplier)
	}
	if ad.RequestFlood.BlockDuration != "1h" {
		t.Errorf("AbuseDetection.RequestFlood.BlockDuration = %q, want 1h", ad.RequestFlood.BlockDuration)
	}
	if !ad.AutoBlockIP {
		t.Error("AbuseDetection.AutoBlockIP = false, want true")
	}
	if !ad.AutoAlert {
		t.Error("AbuseDetection.AutoAlert = false, want true")
	}
	pool := cfg.Server.Database.Pool
	if pool.MaxOpen != 25 || pool.MaxIdle != 5 {
		t.Errorf("Database.Pool = %+v, want MaxOpen=25 MaxIdle=5", pool)
	}
	if pool.MaxLifetime != "5m" || pool.MaxIdleTime != "1m" {
		t.Errorf("Database.Pool durations = %+v, want MaxLifetime=5m MaxIdleTime=1m", pool)
	}
	if cfg.Server.Logging.App.Filename != "app.log" || cfg.Server.Logging.App.Format != "logfmt" {
		t.Errorf("Logging.App = %+v, want app.log/logfmt", cfg.Server.Logging.App)
	}
	if cfg.Server.Logging.Auth.Filename != "auth.log" || cfg.Server.Logging.Auth.Format != "syslog" {
		t.Errorf("Logging.Auth = %+v, want auth.log/syslog", cfg.Server.Logging.Auth)
	}
	events := cfg.Server.Logging.Audit.Events
	if !events.Configuration || !events.Security || !events.Backup || !events.Server {
		t.Errorf("Logging.Audit.Events = %+v, want all true", events)
	}
}

func TestActiveRequestLimitDefaultsAndInvalidOverrides(t *testing.T) {
	defaults := DefaultApplicationConfig().Server.Limits
	if defaults.ActiveRequestLimit() < 32 || defaults.ActiveRequestLimit() > 4096 {
		t.Fatalf("CPU-scaled active request default = %d, outside documented bounds", defaults.ActiveRequestLimit())
	}
	for _, input := range []string{
		"max_active_requests: 0\n",
		"max_active_requests: -1\n",
		"max_active_requests: 65537\n",
		"max_active_requests: many\n",
	} {
		var limits LimitsConfig
		if err := yaml.Unmarshal([]byte(input), &limits); err != nil {
			t.Fatalf("unmarshal %q: %v", input, err)
		}
		validateServerLimits(&limits, defaults)
		if limits.MaxActiveRequests != nil || limits.ActiveRequestLimit() != defaults.ActiveRequestLimit() {
			t.Errorf("invalid override %q produced %+v, effective limit %d", input, limits.MaxActiveRequests, limits.ActiveRequestLimit())
		}
	}
	valid := &OptionalInt{Value: 128, Raw: "128", Valid: true}
	limits := LimitsConfig{MaxActiveRequests: valid}
	if got := limits.ActiveRequestLimit(); got != 128 {
		t.Fatalf("explicit active request limit = %d, want 128", got)
	}
}

func TestValidateGeoIPContentRestrictions(t *testing.T) {
	validID := "airport:01a21a4d-4000-76ad-8874-ae2b0b8d0b9d"
	got := validateGeoIPContentRestrictions(map[string][]string{
		"us":          {validID, "airport:not-a-uuid", "unknown-type:01a21a4d-4000-76ad-8874-ae2b0b8d0b9d"},
		"TOR":         {validID},
		"not-country": {validID},
	})
	if len(got) != 2 || len(got["US"]) != 1 || got["US"][0] != validID || len(got["TOR"]) != 1 {
		t.Fatalf("validated content restrictions = %#v", got)
	}
}

func TestLoadApplicationConfigDoesNotCreateAreaFiles(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	if _, err := LoadApplicationConfig(filepath.Join(dir, "server.yml")); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "server.d")); !os.IsNotExist(err) {
		t.Fatalf("default configuration created server.d unexpectedly: stat error = %v", err)
	}
}

func TestLoadCreatesDefaultWhenMissing(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg == nil {
		t.Fatal("Load returned nil config")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("expected config file to be created at %s: %v", path, err)
	}
	if GetApplicationConfig().Server.Mode != "production" {
		t.Errorf("GetApplicationConfig().Server.Mode = %q, want production", GetApplicationConfig().Server.Mode)
	}
	if !strings.HasPrefix(cfg.Server.Token, "adm_") || len(cfg.Server.Token) != len("adm_")+32 {
		t.Errorf("generated operator token has format %q, want adm_ plus 32 characters", cfg.Server.Token)
	}
	serverYAML, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated server.yml: %v", err)
	}
	serverInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat generated server.yml: %v", err)
	}
	if serverInfo.Mode().Perm() != 0o600 {
		t.Errorf("server.yml permissions = %04o, want 0600", serverInfo.Mode().Perm())
	}
	configDirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat config directory: %v", err)
	}
	if configDirInfo.Mode().Perm() != 0o700 {
		t.Errorf("config directory permissions = %04o, want 0700", configDirInfo.Mode().Perm())
	}
	if strings.Contains(string(serverYAML), cfg.Server.Token) {
		t.Error("server.yml contains the operator token")
	}
	if !strings.HasPrefix(string(serverYAML), "# Base configuration. Files in server.d/ override it, credentials are in secrets.yml; see docs/configuration.md.") || !strings.Contains(string(serverYAML), "scheduler:") || !strings.Contains(string(serverYAML), "metrics:") || !strings.Contains(string(serverYAML), "web:") {
		t.Errorf("generated server.yml omitted settings or lacks its required header: %s", serverYAML)
	}
	secretPath := filepath.Join(dir, "secrets.yml")
	secretInfo, err := os.Stat(secretPath)
	if err != nil {
		t.Fatalf("stat generated secrets.yml: %v", err)
	}
	if secretInfo.Mode().Perm() != 0o600 {
		t.Errorf("secrets.yml permissions = %04o, want 0600", secretInfo.Mode().Perm())
	}
	resetGlobalState(t)
	reloaded, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("reload config with secrets.yml: %v", err)
	}
	if reloaded.Server.Token != cfg.Server.Token {
		t.Error("operator token did not survive a reload from secrets.yml")
	}
}

func TestLoadGeneratesAndPersistsWebhookSigningSecret(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	const endpoint = "https://hooks.example.test/contact"
	if err := os.WriteFile(path, []byte("server:\n  contact:\n    abuse:\n      webhooks:\n        generic: "+endpoint+"\n"), 0o600); err != nil {
		t.Fatalf("write server config: %v", err)
	}

	first, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	secret := first.Server.Contact.Abuse.Webhooks["generic_secret"]
	decoded, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("generated webhook signing secret has invalid encoding/size: len=%d err=%v", len(decoded), err)
	}
	if !strings.Contains(strings.Join(first.GeneratedSecretPaths(), "\n"), "server.contact.abuse.webhooks.generic_secret") {
		t.Fatalf("generated secret path missing from audit metadata: %v", first.GeneratedSecretPaths())
	}
	secrets, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatalf("read secrets.yml: %v", err)
	}
	if !strings.Contains(string(secrets), "generic_secret") || !strings.Contains(string(secrets), secret) || !strings.Contains(string(secrets), endpoint) {
		t.Fatalf("secrets.yml does not contain the webhook URL and signing key")
	}
	var secretDocument yaml.Node
	if err := yaml.Unmarshal(secrets, &secretDocument); err != nil || len(secretDocument.Content) == 0 {
		t.Fatalf("parse generated secrets.yml: %v", err)
	}
	secretRoot := secretDocument.Content[0]
	for _, secretPath := range [][]string{{"metrics", "prometheus", "token"}, {"metrics", "grafana", "token"}, {"metrics", "loki", "token", "pull"}} {
		if value := yamlNodeAtPath(secretRoot, secretPath); value == nil || value.Value == "" {
			t.Errorf("generated metrics secret %s is absent or empty", strings.Join(secretPath, "."))
		}
	}
	serverYAML, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read server.yml: %v", err)
	}
	if strings.Contains(string(serverYAML), secret) || strings.Contains(string(serverYAML), endpoint) {
		t.Fatal("server.yml contains webhook secrets or destination URLs")
	}

	resetGlobalState(t)
	second, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if second.Server.Contact.Abuse.Webhooks["generic_secret"] != secret {
		t.Fatal("webhook signing secret changed during reload")
	}
	if second.Server.Metrics.Prometheus.Token != first.Server.Metrics.Prometheus.Token ||
		second.Server.Metrics.Grafana.Token != first.Server.Metrics.Grafana.Token ||
		second.Server.Metrics.Loki.Token.Pull != first.Server.Metrics.Loki.Token.Pull {
		t.Fatal("metrics secrets changed during reload")
	}
	if second.Server.Contact.ResolveWebhook("abuse", "generic") != endpoint || second.Server.Contact.ResolveWebhookSigningSecret("abuse", "generic") != secret {
		t.Fatal("webhook URL and signing secret did not resolve as a pair")
	}
}

func TestInitOnlyApplicationEnvironment(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	t.Setenv("APPLICATION_NAME", "Configured Airports")
	t.Setenv("APPLICATION_TAGLINE", "Airport data at a glance")

	first, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if first.Server.Branding.Title != "Configured Airports" || first.Server.Branding.Tagline != "Airport data at a glance" {
		t.Fatalf("first-run branding = %+v", first.Server.Branding)
	}

	resetGlobalState(t)
	t.Setenv("APPLICATION_NAME", "Ignored Name")
	t.Setenv("APPLICATION_TAGLINE", "Ignored Tagline")
	second, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if second.Server.Branding.Title != "Configured Airports" || second.Server.Branding.Tagline != "Airport data at a glance" {
		t.Fatalf("existing config was overridden by init-only environment: %+v", second.Server.Branding)
	}
}

func TestI2PEnabledEnvironmentSeedsOnlyFirstRun(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	t.Setenv("I2P_ENABLED", "true")

	first, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if !first.Server.I2P.Enabled {
		t.Fatal("I2P_ENABLED did not seed the first-run configuration")
	}
	serverConfig, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read first-run server config: %v", err)
	}
	if !strings.Contains(string(serverConfig), "i2p:") || !strings.Contains(string(serverConfig), "enabled: true") {
		t.Fatalf("first-run server config did not persist I2P_ENABLED: %s", serverConfig)
	}
	if _, err := os.Stat(filepath.Join(dir, "server.d")); !os.IsNotExist(err) {
		t.Fatalf("first run created a drop-in directory: %v", err)
	}

	resetGlobalState(t)
	t.Setenv("I2P_ENABLED", "false")
	second, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if !second.Server.I2P.Enabled {
		t.Fatal("I2P_ENABLED overrode the persisted value on a later start")
	}
}

func TestDatabaseAndCacheEnvironmentSeedOnlyFirstRun(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	t.Setenv("DATABASE_DRIVER", "sqlite")
	t.Setenv("DATABASE_URL", "libsql://initial.example.test/db?authToken=secret")
	t.Setenv("CACHE_URL", "redis://initial.example.test:6379/1")

	first, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if first.Server.Database.Driver != "libsql" || first.Server.Database.URL != "libsql://initial.example.test/db?authToken=secret" {
		t.Fatalf("first-run database = %+v, want scheme-selected libsql connection", first.Server.Database)
	}
	if first.Server.Cache.Type != "redis" || first.Server.Cache.URL != "redis://initial.example.test:6379/1" {
		t.Fatalf("first-run cache = %+v, want URL-selected redis connection", first.Server.Cache)
	}
	secretBytes, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatalf("read first-run secrets: %v", err)
	}
	if !strings.Contains(string(secretBytes), "authToken:secret") && !strings.Contains(string(secretBytes), "authToken=secret") {
		t.Errorf("credentialed database URL is missing from secrets.yml: %s", secretBytes)
	}

	resetGlobalState(t)
	t.Setenv("DATABASE_URL", "file:ignored.db")
	t.Setenv("DATABASE_DRIVER", "sqlite")
	t.Setenv("CACHE_URL", "valkey://ignored:6379")
	second, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if second.Server.Database.Driver != "libsql" || second.Server.Database.URL != first.Server.Database.URL {
		t.Errorf("later database environment changed the saved connection: %+v", second.Server.Database)
	}
	if second.Server.Cache.Type != "redis" || second.Server.Cache.URL != first.Server.Cache.URL {
		t.Errorf("later cache environment changed the saved connection: %+v", second.Server.Cache)
	}
}

func TestDatabaseTokenEnvironmentSeedsOnlyLibSQLOnFirstRun(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	for _, name := range []string{"DATABASE_URL", "DATABASE_DRIVER", "DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD"} {
		t.Setenv(name, "")
	}
	t.Setenv("DB_TYPE", "libsql")
	t.Setenv("DB_HOST", "airports.example.test")
	t.Setenv("DB_TOKEN", "libsql-init-token")

	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("LoadApplicationConfig: %v", err)
	}
	if cfg.Server.Database.Driver != "libsql" || cfg.Server.Database.URL != "libsql://airports.example.test" {
		t.Fatalf("first-run database = %+v, want libsql URL built from DB_HOST", cfg.Server.Database)
	}
	if cfg.Server.Database.Token != "libsql-init-token" {
		t.Fatal("DB_TOKEN was not applied to the first-run libsql configuration")
	}
	secretBytes, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatalf("read secrets.yml: %v", err)
	}
	if !strings.Contains(string(secretBytes), "token: libsql-init-token") {
		t.Fatal("DB_TOKEN was not saved to secrets.yml")
	}

	resetGlobalState(t)
	t.Setenv("DB_TYPE", "sqlite")
	t.Setenv("DB_HOST", filepath.Join(dir, "sqlite.db"))
	t.Setenv("DB_TOKEN", "ignored-token")
	sqlite, err := LoadApplicationConfig(filepath.Join(dir, "sqlite", "server.yml"))
	if err != nil {
		t.Fatalf("LoadApplicationConfig for sqlite: %v", err)
	}
	if sqlite.Server.Database.Driver != "sqlite" || sqlite.Server.Database.Token != "" {
		t.Fatalf("sqlite first-run database = %+v, want sqlite with no token", sqlite.Server.Database)
	}
}

func TestDatabaseURLEnvironmentWinsOverSeparateDBSettings(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	t.Setenv("DATABASE_URL", "libsql://url.example.test/db?authToken=url-token")
	t.Setenv("DATABASE_DRIVER", "sqlite")
	t.Setenv("DB_TYPE", "sqlite")
	t.Setenv("DB_HOST", filepath.Join(dir, "ignored.db"))
	t.Setenv("DB_TOKEN", "ignored-token")
	for _, name := range []string{"DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD"} {
		t.Setenv(name, "")
	}

	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("LoadApplicationConfig: %v", err)
	}
	if cfg.Server.Database.Driver != "libsql" || cfg.Server.Database.URL != "libsql://url.example.test/db?authToken=url-token" {
		t.Fatalf("database = %+v, want URL-selected libsql connection", cfg.Server.Database)
	}
	if cfg.Server.Database.Token != "" {
		t.Fatal("DB_TOKEN overrode DATABASE_URL credentials")
	}
}

func TestLoadReadsExistingFile(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	yamlContent := "server:\n  port: \"12345\"\n  fqdn: \"example.com\"\n  address: \"127.0.0.1\"\n  mode: \"development\"\n"
	if err := os.WriteFile(path, []byte(yamlContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Port != "12345" {
		t.Errorf("Port = %q, want 12345", cfg.Server.Port)
	}
	if cfg.Server.FQDN != "example.com" {
		t.Errorf("FQDN = %q, want example.com", cfg.Server.FQDN)
	}
	if cfg.Server.Mode != "development" {
		t.Errorf("Mode = %q, want development", cfg.Server.Mode)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	if err := os.WriteFile(path, []byte("server: [this is not: valid: yaml"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load should ignore invalid YAML and use defaults: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "server: [this is not: valid: yaml" {
		t.Errorf("invalid config was modified: data=%q err=%v", data, err)
	}
}

func TestLoadInvalidYAMLPreservesLastGoodConfig(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  port: \"12345\"\n  fqdn: \"example.com\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("server:\n  port: [invalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("Load invalid replacement: %v", err)
	}
	if cfg.Server.Port != "12345" || cfg.Server.FQDN != "example.com" {
		t.Fatalf("invalid reload lost last good config: port=%q fqdn=%q", cfg.Server.Port, cfg.Server.FQDN)
	}
}

func TestValidateYAMLDocumentRejectsNullAndDuplicateKeys(t *testing.T) {
	for _, input := range []string{"server:\n  port: null\n", "server:\n  port: 1\n  port: 2\n"} {
		if err := validateYAMLDocument([]byte(input)); err == nil {
			t.Errorf("validateYAMLDocument(%q) succeeded, want invalid document", input)
		}
	}
}

func TestApplyConfigYAMLDefaultsOnlyInvalidKeys(t *testing.T) {
	for _, content := range []string{
		"server:\n  port: null\n  fqdn: example.com\n",
		"server:\n  port: first\n  port: second\n  fqdn: example.com\n",
		"server:\n  port: [invalid]\n  fqdn: example.com\n",
	} {
		cfg := DefaultApplicationConfig()
		if err := applyConfigYAML(cfg, []byte(content), "test.yml"); err != nil {
			t.Fatalf("applyConfigYAML(%q): %v", content, err)
		}
		validateConfig(cfg)
		if cfg.Server.Port != DefaultApplicationConfig().Server.Port || cfg.Server.FQDN != "example.com" {
			t.Errorf("invalid value did not reset independently for %q: port=%q fqdn=%q", content, cfg.Server.Port, cfg.Server.FQDN)
		}
	}
}

func TestApplyConfigYAMLUsesFlexibleBooleansAndKeepsLowerLayerOnInvalid(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.Daemonize = true
	if err := applyConfigYAML(cfg, []byte("server:\n  daemonize: oui\n"), "test.yml"); err != nil {
		t.Fatalf("apply valid flexible boolean: %v", err)
	}
	if !cfg.Server.Daemonize {
		t.Fatal("truthy boolean value oui was not accepted")
	}
	if err := applyConfigYAML(cfg, []byte("server:\n  daemonize: perhaps\n"), "test.yml"); err != nil {
		t.Fatalf("apply invalid boolean: %v", err)
	}
	if !cfg.Server.Daemonize {
		t.Fatal("invalid higher-layer boolean did not preserve the lower-layer value")
	}
}

func TestApplyConfigYAMLIgnoresUnknownRootAndNestedKeys(t *testing.T) {
	for _, content := range []string{
		"server_typo:\n  port: 8081\nserver:\n  port: 8080\n",
		"server:\n  porrt: 8081\n  port: 8080\n",
		"server:\n  database:\n    pool:\n      max_opne: 8\n  port: 8080\n",
	} {
		cfg := DefaultApplicationConfig()
		err := applyConfigYAML(cfg, []byte(content), "server.yml")
		if err != nil {
			t.Errorf("applyConfigYAML(%q) error = %v, want unknown keys ignored", content, err)
			continue
		}
		if cfg.Server.Port != "8080" {
			t.Errorf("valid server.port = %q, want 8080", cfg.Server.Port)
		}
	}
}

func TestApplyConfigYAMLIgnoresUnknownKeyWithSourceWarning(t *testing.T) {
	cfg := DefaultApplicationConfig()
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	if err := applyConfigYAML(cfg, []byte("server:\n  port: 8080\n  porrt: 8081\n"), "server.d/custom.yml"); err != nil {
		t.Fatalf("applyConfigYAML() error = %v", err)
	}
	for _, expected := range []string{"server.d/custom.yml", "server.porrt", "at line 3"} {
		if !strings.Contains(output.String(), expected) {
			t.Errorf("unknown-key warning %q does not contain %q", output.String(), expected)
		}
	}
	if strings.Contains(output.String(), "8081") {
		t.Errorf("unknown-key warning exposed a value: %q", output.String())
	}
}

func TestApplyConfigYAMLAllowsDynamicMapKeys(t *testing.T) {
	cfg := DefaultApplicationConfig()
	content := "server:\n  notifications:\n    email:\n      events:\n        project_specific_event: false\n"
	if err := applyConfigYAML(cfg, []byte(content), "server.yml"); err != nil {
		t.Fatalf("applyConfigYAML(dynamic map key): %v", err)
	}
	if enabled, exists := cfg.Server.Notifications.Email.Events["project_specific_event"]; !exists || enabled {
		t.Fatalf("dynamic event key = %v, exists=%t, want false and present", enabled, exists)
	}
}

func TestLoadSecretsIgnoresUnknownKeysWithoutLoggingValues(t *testing.T) {
	dir := newTestDir(t)
	path := filepath.Join(dir, "secrets.yml")
	content := "server:\n  token: replacement-test-value\n  unknown_secret: must-not-appear-in-log\n  extra: {}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultApplicationConfig()
	cfg.Server.Token = "existing-test-value"
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	loaded, err := loadSecrets(path, cfg)
	if err != nil || !loaded {
		t.Fatalf("loadSecrets() = %t, %v; want recognized secret loaded with unknown key ignored", loaded, err)
	}
	if cfg.Server.Token != "replacement-test-value" {
		t.Errorf("recognized secret token = %q, want replacement-test-value", cfg.Server.Token)
	}
	if !strings.Contains(output.String(), "server.unknown_secret") {
		t.Errorf("ignored unknown key was not named in the warning: %q", output.String())
	}
	if !strings.Contains(output.String(), "server.extra") {
		t.Errorf("ignored empty mapping was not named in the warning: %q", output.String())
	}
	if !strings.Contains(output.String(), path) || !strings.Contains(output.String(), "at line 3") || !strings.Contains(output.String(), "at line 4") {
		t.Errorf("ignored unknown key warning omitted file or line: %q", output.String())
	}
	if strings.Contains(output.String(), "replacement-test-value") || strings.Contains(output.String(), "must-not-appear-in-log") {
		t.Errorf("warning exposed a value: %q", output.String())
	}
}

func TestLoadSecretsIgnoresRecognizedNonSecretKeys(t *testing.T) {
	dir := newTestDir(t)
	path := filepath.Join(dir, "secrets.yml")
	content := "server:\n  token: replacement-test-value\n  port: 64580\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultApplicationConfig()
	cfg.Server.Token = "existing-test-value"
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	loaded, err := loadSecrets(path, cfg)
	if err != nil || !loaded {
		t.Fatalf("loadSecrets() = %t, %v; want secret loaded and non-secret ignored", loaded, err)
	}
	if cfg.Server.Token != "replacement-test-value" {
		t.Errorf("recognized secret token = %q, want replacement-test-value", cfg.Server.Token)
	}
	if cfg.Server.Port == "64580" {
		t.Error("non-secret value from secrets.yml overrode server.port")
	}
	if !strings.Contains(output.String(), "server.port") {
		t.Errorf("ignored non-secret key was not named in the warning: %q", output.String())
	}
	if !strings.Contains(output.String(), path) || !strings.Contains(output.String(), "at line 3") {
		t.Errorf("ignored non-secret key warning omitted file or line: %q", output.String())
	}
	if strings.Contains(output.String(), "replacement-test-value") || strings.Contains(output.String(), "64580") {
		t.Errorf("warning exposed a value: %q", output.String())
	}
}

func TestLoadSecretsSkipsMalformedSecretValues(t *testing.T) {
	dir := newTestDir(t)
	path := filepath.Join(dir, "secrets.yml")
	content := "server:\n  token:\n    - malformed-token\n  security:\n    encryption_key_version: invalid-version\ndata:\n  cve:\n    api_key: usable-key\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultApplicationConfig()
	cfg.Server.Token = "existing-token"
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	loaded, err := loadSecrets(path, cfg)
	if err != nil || !loaded {
		t.Fatalf("loadSecrets() = %t, %v; want valid secrets loaded", loaded, err)
	}
	if cfg.Server.Token != "existing-token" {
		t.Errorf("malformed token changed the existing value to %q", cfg.Server.Token)
	}
	if cfg.Data.CVE.APIKey != "usable-key" {
		t.Errorf("valid API key = %q, want usable-key", cfg.Data.CVE.APIKey)
	}
	for _, expected := range []string{"server.token", "server.security.encryption_key_version", path, "at line 2", "at line 5"} {
		if !strings.Contains(output.String(), expected) {
			t.Errorf("invalid-secret warning %q does not contain %q", output.String(), expected)
		}
	}
	if strings.Contains(output.String(), "malformed-token") || strings.Contains(output.String(), "invalid-version") || strings.Contains(output.String(), "usable-key") {
		t.Errorf("secret warning exposed a value: %q", output.String())
	}
}

func TestSaveSecretsPreservesUnknownOperatorKeys(t *testing.T) {
	dir := newTestDir(t)
	path := filepath.Join(dir, "secrets.yml")
	if err := os.WriteFile(path, []byte("custom:\n  key: preserve-me\nserver:\n  token: old-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultApplicationConfig()
	cfg.Server.Token = "new-token"
	if err := saveSecrets(path, cfg); err != nil {
		t.Fatalf("saveSecrets() error = %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "key: preserve-me") || !strings.Contains(string(saved), "token: new-token") {
		t.Fatalf("saveSecrets() removed an unknown key or failed to update the secret:\n%s", saved)
	}
}

func TestLoadApplicationConfigContinuesWithMalformedSecretsFile(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	secretsPath := filepath.Join(dir, "secrets.yml")
	invalid := "server:\n  token: [unterminated\n"
	if err := os.WriteFile(secretsPath, []byte(invalid), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadApplicationConfig(filepath.Join(dir, "server.yml"))
	if err != nil {
		t.Fatalf("invalid secrets file prevented startup configuration: %v", err)
	}
	if cfg.Server.Token != "" || !cfg.Server.SecretsUnreadable {
		t.Fatalf("invalid secrets state = token %q, unreadable %t; want no token and unreadable", cfg.Server.Token, cfg.Server.SecretsUnreadable)
	}
	if _, err := os.Stat(filepath.Join(dir, "server.yml")); !os.IsNotExist(err) {
		t.Errorf("default config write while secrets are unreadable returned: %v", err)
	}
	contents, err := os.ReadFile(secretsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != invalid {
		t.Errorf("invalid secrets file was overwritten: %q", contents)
	}
}

func TestFirstRunUnreadableSecretsClearDNSCredentialsFromDropIns(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	dropInDir := filepath.Join(dir, "server.d")
	if err := os.MkdirAll(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dropInPath := filepath.Join(dropInDir, "ssl.yml")
	original := []byte("ssl:\n  letsencrypt:\n    dns_provider: cloudflare\n    dns_credentials:\n      CF_DNS_API_TOKEN: yaml-token\n")
	if err := os.WriteFile(dropInPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.yml"), []byte("ssl: [unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(filepath.Join(dir, "server.yml"))
	if err != nil {
		t.Fatalf("load first-run config with unreadable secrets: %v", err)
	}
	if !cfg.Server.SecretsUnreadable || len(cfg.Server.SSL.LetsEncrypt.DNSCredentials) != 0 {
		t.Fatalf("unreadable secret state = unreadable %t, DNS credentials %v", cfg.Server.SecretsUnreadable, cfg.Server.SSL.LetsEncrypt.DNSCredentials)
	}
	updated, err := os.ReadFile(dropInPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(updated, original) {
		t.Fatalf("drop-in changed while secrets were unreadable: %q", updated)
	}
}

func TestDatabaseCacheConfigurationAndValidation(t *testing.T) {
	cfg := DefaultApplicationConfig()
	if cfg.Server.Database.Cache.SyncInterval != "30s" || cfg.Server.Database.Cache.MaxAge != "1h" {
		t.Fatalf("database cache defaults = %#v", cfg.Server.Database.Cache)
	}
	cachePath := filepath.Join(newTestDir(t), "db-cache.db")
	content := "server:\n  database:\n    driver: libsql\n    cache:\n      path: " + cachePath + "\n      sync_interval: 45s\n      max_age: 2h\n"
	if err := applyConfigYAML(cfg, []byte(content), "server.yml"); err != nil {
		t.Fatalf("apply cache config: %v", err)
	}
	if cfg.Server.Database.Cache.Path != cachePath {
		t.Fatalf("database cache config = %#v", cfg.Server.Database.Cache)
	}
	cfg.Server.Database.Cache.SyncInterval = "invalid"
	cfg.Server.Database.Cache.MaxAge = "0s"
	validateConfig(cfg)
	if cfg.Server.Database.Cache.SyncInterval != "30s" || cfg.Server.Database.Cache.MaxAge != "1h" {
		t.Fatalf("invalid cache durations were not reset: %#v", cfg.Server.Database.Cache)
	}
	cfg = DefaultApplicationConfig()
	cfg.Server.Database.Driver = "sqlite3"
	validateConfig(cfg)
	if cfg.Server.Database.Driver != "sqlite" {
		t.Fatalf("SQLite alias validation = driver %q", cfg.Server.Database.Driver)
	}
	cfg.Server.Database.Driver = "unsupported"
	validateConfig(cfg)
	if cfg.Server.Database.Driver != DefaultApplicationConfig().Server.Database.Driver {
		t.Fatalf("invalid database driver = %q, want default %q", cfg.Server.Database.Driver, DefaultApplicationConfig().Server.Database.Driver)
	}
}

func TestMigrateYamlToYml(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)

	t.Run("yaml-migrates-to-yml", func(t *testing.T) {
		yamlPath := filepath.Join(dir, "a.yaml")
		if err := os.WriteFile(yamlPath, []byte("server:\n  port: \"1\"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		got := migrateYamlToYml(yamlPath)
		want := filepath.Join(dir, "a.yml")
		if got != want {
			t.Errorf("migrateYamlToYml = %q, want %q", got, want)
		}
		if _, err := os.Stat(want); err != nil {
			t.Errorf(".yml file should exist after migration: %v", err)
		}
		if _, err := os.Stat(yamlPath); !os.IsNotExist(err) {
			t.Error(".yaml file should no longer exist after migration")
		}
	})

	t.Run("yaml-not-migrated-when-yml-exists", func(t *testing.T) {
		ymlPath := filepath.Join(dir, "b.yml")
		yamlPath := filepath.Join(dir, "b.yaml")
		if err := os.WriteFile(ymlPath, []byte("server:\n  port: \"existing\"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if err := os.WriteFile(yamlPath, []byte("server:\n  port: \"stale\"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		got := migrateYamlToYml(yamlPath)
		if got != ymlPath {
			t.Errorf("migrateYamlToYml = %q, want %q", got, ymlPath)
		}
		// Both files should still exist since .yml already existed.
		if _, err := os.Stat(yamlPath); err != nil {
			t.Error(".yaml should remain untouched when .yml already exists")
		}
	})

	t.Run("yml-passthrough-no-yaml-sibling", func(t *testing.T) {
		ymlPath := filepath.Join(dir, "c.yml")
		got := migrateYamlToYml(ymlPath)
		if got != ymlPath {
			t.Errorf("migrateYamlToYml = %q, want %q", got, ymlPath)
		}
	})

	t.Run("yml-migrated-from-legacy-yaml", func(t *testing.T) {
		yamlPath := filepath.Join(dir, "d.yaml")
		ymlPath := filepath.Join(dir, "d.yml")
		if err := os.WriteFile(yamlPath, []byte("server:\n  port: \"legacy\"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		// Request the .yml path directly - since it doesn't exist but the
		// .yaml sibling does, it should be renamed into place.
		got := migrateYamlToYml(ymlPath)
		if got != ymlPath {
			t.Errorf("migrateYamlToYml = %q, want %q", got, ymlPath)
		}
		if _, err := os.Stat(ymlPath); err != nil {
			t.Errorf("expected %s to exist after migration: %v", ymlPath, err)
		}
	})
}

func TestGetReturnsDefaultWhenUnset(t *testing.T) {
	resetGlobalState(t)
	cfg := GetApplicationConfig()
	if cfg == nil {
		t.Fatal("GetApplicationConfig() returned nil")
	}
	if cfg.Server.Mode != "production" {
		t.Errorf("GetApplicationConfig() default Mode = %q, want production", cfg.Server.Mode)
	}
}

func TestSaveNilConfig(t *testing.T) {
	resetGlobalState(t)
	missing := filepath.Join(newTestDir(t), "should-not-be-created.yml")
	if err := SaveApplicationConfig(missing, nil); err == nil {
		t.Error("SaveApplicationConfig(nil) expected error, got nil")
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	cfg := DefaultApplicationConfig()
	cfg.Server.FQDN = "roundtrip.example.com"
	cfg.Server.Port = "64500"
	cfg.Server.BaseURL = "/myproject"
	cfg.Server.Database.URL = filepath.Join(dir, "roundtrip.db")
	cfg.Server.URLDetection = URLDetectionConfig{Learning: false, MinSamples: 5, SampleWindow: "10m", LogChanges: false, LiveReload: false}
	cfg.Server.GeoIP.AllowCountries = []string{"US", "CA"}

	if err := SaveApplicationConfig(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	resetGlobalState(t)
	loaded, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Server.FQDN != "roundtrip.example.com" {
		t.Errorf("FQDN = %q, want roundtrip.example.com", loaded.Server.FQDN)
	}
	if loaded.Server.Port != "64500" {
		t.Errorf("Port = %q, want 64500", loaded.Server.Port)
	}
	if loaded.Server.BaseURL != "/myproject" {
		t.Errorf("BaseURL = %q, want /myproject", loaded.Server.BaseURL)
	}
	if loaded.Server.Database.URL != cfg.Server.Database.URL {
		t.Errorf("Database.URL = %q, want %q", loaded.Server.Database.URL, cfg.Server.Database.URL)
	}
	if loaded.Server.URLDetection != cfg.Server.URLDetection {
		t.Errorf("URLDetection = %+v, want %+v", loaded.Server.URLDetection, cfg.Server.URLDetection)
	}
	if len(loaded.Server.GeoIP.AllowCountries) != 2 {
		t.Errorf("AllowCountries = %v, want 2 entries", loaded.Server.GeoIP.AllowCountries)
	}
}

func TestSaveCurrentNoConfigLoaded(t *testing.T) {
	resetGlobalState(t)
	if err := SaveCurrentApplicationConfig(); err == nil {
		t.Error("SaveCurrentApplicationConfig() with no config loaded expected error, got nil")
	}
}

func TestSaveCurrentPersists(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}

	mu.Lock()
	current.Server.FQDN = "savecurrent.example.com"
	mu.Unlock()

	if err := SaveCurrentApplicationConfig(); err != nil {
		t.Fatalf("SaveCurrent: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), "savecurrent.example.com") {
		t.Error("expected saved file to contain updated FQDN")
	}
}

func TestUpdate(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	// Update with no configPath set should not error and not write a file.
	cfg := DefaultApplicationConfig()
	cfg.Server.FQDN = "noupdatepath.example.com"
	if err := UpdateApplicationConfig(cfg); err != nil {
		t.Fatalf("Update with no path: %v", err)
	}
	if GetApplicationConfig().Server.FQDN != "noupdatepath.example.com" {
		t.Error("Update should set current config even without a path")
	}

	// Now load with a path, then Update should persist to disk.
	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg2 := DefaultApplicationConfig()
	cfg2.Server.FQDN = "updated.example.com"
	if err := UpdateApplicationConfig(cfg2); err != nil {
		t.Fatalf("Update: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), "updated.example.com") {
		t.Error("expected Update to persist FQDN to disk")
	}
}

func TestReloadNoConfigPath(t *testing.T) {
	resetGlobalState(t)
	if err := ReloadApplicationConfig(); err == nil {
		t.Error("ReloadApplicationConfig() with no config path expected error, got nil")
	}
}

func TestReload(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}

	// Mutate the file on disk directly, then reload should pick it up.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	mutated := strings.Replace(string(data), `fqdn: ""`, `fqdn: "reloaded.example.com"`, 1)
	if err := os.WriteFile(path, []byte(mutated), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := ReloadApplicationConfig(); err != nil {
		t.Fatalf("ReloadApplicationConfig: %v", err)
	}
	if GetApplicationConfig().Server.FQDN != "reloaded.example.com" {
		t.Errorf("GetApplicationConfig().Server.FQDN = %q, want reloaded.example.com", GetApplicationConfig().Server.FQDN)
	}
}

func TestGetConfiguredServerPortSetConfiguredServerPort(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	// SetConfiguredServerPort with no config loaded should create a default config.
	resetGlobalState(t)
	if err := SetConfiguredServerPort("64999"); err != nil {
		t.Fatalf("SetConfiguredServerPort: %v", err)
	}
	if GetConfiguredServerPort() != "64999" {
		t.Errorf("GetConfiguredServerPort() = %q, want 64999", GetConfiguredServerPort())
	}

	// With a config path set, SetConfiguredServerPort must persist to disk.
	resetGlobalState(t)
	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := SetConfiguredServerPort("64001"); err != nil {
		t.Fatalf("SetConfiguredServerPort: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), "64001") {
		t.Error("expected SetConfiguredServerPort to persist port to disk")
	}
}

func TestSetUpdateBranch(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := SetUpdateBranch("beta"); err != nil {
		t.Fatalf("SetUpdateBranch: %v", err)
	}
	if GetApplicationConfig().Server.Update.Branch != "beta" {
		t.Errorf("Update.Branch = %q, want beta", GetApplicationConfig().Server.Update.Branch)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), "beta") {
		t.Error("expected SetUpdateBranch to persist branch to disk")
	}
}

func TestUpdateBranchAliasesNormalizeToDevel(t *testing.T) {
	for _, alias := range []string{"devel", "daily", "rolling", "dev", "development"} {
		t.Run(alias, func(t *testing.T) {
			got, ok := NormalizeUpdateBranch(alias)
			if !ok || got != "devel" {
				t.Fatalf("NormalizeUpdateBranch(%q) = %q, %v; want devel, true", alias, got, ok)
			}
		})
	}
	if got, ok := NormalizeUpdateBranch("unknown"); ok || got != "" {
		t.Errorf("NormalizeUpdateBranch(unknown) = %q, %v; want empty, false", got, ok)
	}
}

func TestSetUpdateBranchPersistsCanonicalAlias(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := SetUpdateBranch("daily"); err != nil {
		t.Fatalf("SetUpdateBranch(daily): %v", err)
	}
	if got := GetApplicationConfig().Server.Update.Branch; got != "devel" {
		t.Fatalf("Update.Branch = %q, want devel", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(data), "branch: daily") {
		t.Errorf("server.yml persisted a noncanonical update branch")
	}
}

func TestLoadCanonicalizesStoredUpdateBranchAlias(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  update:\n    branch: rolling\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Update.Branch != "devel" {
		t.Fatalf("Update.Branch = %q, want devel", cfg.Server.Update.Branch)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(saved), "branch: rolling") {
		t.Errorf("server.yml persisted a noncanonical update branch")
	}
}

func TestLegacyConfigMigrationRewritesSourceAndCreatesExactBackup(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("# keep this file header\nserver:\n  # preserve the active tor source\n  tor:\n    binary: /usr/bin/tor   # retain inline spacing\n  notifications:\n    email:\n      smtp:\n        host: 'mail.example.test' # retain source quoting\nweb:\n  ui:\n    theme: 'dark'  # keep unrelated bytes\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read migration backup: %v", err)
	}
	if string(backup) != string(original) {
		t.Fatalf("migration backup differs from original bytes:\n%s", backup)
	}
	migrated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"tor:\n  binary: /usr/bin/tor", "smtp_host: 'mail.example.test'"} {
		if !strings.Contains(string(migrated), expected) {
			t.Errorf("migrated config does not contain %q:\n%s", expected, migrated)
		}
	}
	if strings.Contains(string(migrated), "notifications:") || strings.Contains(string(migrated), "smtp:\n") {
		t.Errorf("legacy config keys remain after migration:\n%s", migrated)
	}
	for _, preserved := range []string{"# keep this file header\n", "theme: 'dark'  # keep unrelated bytes\n"} {
		if !strings.Contains(string(migrated), preserved) {
			t.Errorf("migration changed unrelated source bytes %q:\n%s", preserved, migrated)
		}
	}
}

func TestLegacyMigrationRowsPreserveUnrelatedSourceBytes(t *testing.T) {
	tests := []struct {
		name       string
		legacy     string
		legacyPath []string
		wantPath   []string
		wantValue  string
	}{
		{
			name:       "metrics tokens",
			legacy:     "server:\n  metrics:\n    auth:\n      tokens:\n        prometheus: legacy-token # legacy row\n",
			legacyPath: []string{"server", "metrics", "auth", "tokens", "prometheus"},
			wantPath:   []string{"metrics", "prometheus", "token"},
			wantValue:  "legacy-token",
		},
		{
			name:       "security headers",
			legacy:     "server:\n  security_headers:\n    hsts: true # legacy row\n    hsts_max_age: 31536000\n",
			legacyPath: []string{"server", "security_headers", "hsts"},
			wantPath:   []string{"web", "hsts", "enabled"},
			wantValue:  "true",
		},
		{
			name:       "branding",
			legacy:     "server:\n  branding:\n    primary_color: '#123abc' # legacy row\n",
			legacyPath: []string{"server", "branding", "primary_color"},
			wantPath:   []string{"web", "ui", "accent"},
			wantValue:  "#123abc",
		},
		{
			name:       "pages",
			legacy:     "server:\n  pages:\n    about:\n      content: 'About text' # legacy row\n",
			legacyPath: []string{"server", "pages", "about", "content"},
			wantPath:   []string{"branding", "content", "about", "body"},
			wantValue:  "About text",
		},
		{
			name:       "SEO",
			legacy:     "server:\n  seo:\n    default_title: 'Legacy title' # legacy row\n",
			legacyPath: []string{"server", "seo", "default_title"},
			wantPath:   []string{"branding", "title"},
			wantValue:  "Legacy title",
		},
		{
			name:       "HTTPS port",
			legacy:     "server:\n  port: 8080 # legacy row\n  https_port: 8443\n",
			legacyPath: []string{"server", "https_port"},
			wantPath:   []string{"server", "port"},
			wantValue:  "8080,8443",
		},
		{
			name:       "scalar scheduler task",
			legacy:     "server:\n  schedule:\n    backup_daily: '@daily' # legacy row\n",
			legacyPath: []string{"server", "schedule", "backup_daily"},
			wantPath:   []string{"scheduler", "backup_daily", "schedule"},
			wantValue:  "@daily",
		},
		{
			name:       "removed scheduler key",
			legacy:     "scheduler:\n  enabled: false # legacy row\n",
			legacyPath: []string{"scheduler", "enabled"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetGlobalState(t)
			dir := newTestDir(t)
			path := filepath.Join(dir, "server.yml")
			original := []byte("# keep file header exactly\n" + test.legacy + "web:\n  ui:\n    theme: 'dark'  # keep unrelated setting exactly\nsource_marker: 'untouched'  # keep trailing bytes exactly\n")
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			migrated := migrateLegacyConfigYAML(path, original)
			backup, err := os.ReadFile(path + ".bak")
			if err != nil {
				t.Fatalf("read migration backup: %v", err)
			}
			if !bytes.Equal(backup, original) {
				t.Fatalf("migration backup differs from original bytes:\n%s", backup)
			}
			saved, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(saved, migrated) {
				t.Fatalf("saved migration differs from returned source:\n%s\nwant:\n%s", saved, migrated)
			}
			for _, preserved := range []string{
				"# keep file header exactly\n",
				"theme: 'dark'  # keep unrelated setting exactly\n",
				"source_marker: 'untouched'  # keep trailing bytes exactly\n",
			} {
				if !bytes.Contains(saved, []byte(preserved)) {
					t.Errorf("unrelated source bytes %q changed:\n%s", preserved, saved)
				}
			}
			root := rootBeforeMigration(saved)
			if legacy := yamlNodeAtPath(root, test.legacyPath); legacy != nil {
				t.Errorf("legacy path %s remains:\n%s", strings.Join(test.legacyPath, "."), saved)
			}
			if len(test.wantPath) > 0 {
				value := yamlNodeAtPath(root, test.wantPath)
				if value == nil || value.Value != test.wantValue {
					t.Errorf("canonical path %s = %v, want %q", strings.Join(test.wantPath, "."), value, test.wantValue)
				}
			}
		})
	}
}

func TestLegacyApplicationSecretsRemainUntilImportAndAreRemovedAfterward(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("server:\n  security:\n    installation_secret: legacy-installation\n    installation_secret_previous: legacy-previous\n    installation_secret_previous_expires: '2026-12-20T00:00:00Z'\n    encryption_key_previous: legacy-encryption-key\n    encryption_key_previous_expires: '2026-12-21T00:00:00Z'\n# preserve this comment exactly\nweb:\n  ui:\n    theme: 'dark'  # preserve this unrelated setting exactly\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	migrated := migrateLegacyConfigYAML(path, original)
	initialBackup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read legacy source backup: %v", err)
	}
	if !bytes.Equal(initialBackup, original) {
		t.Fatalf("legacy source backup differs from original bytes:\n%s", initialBackup)
	}
	want := map[string]string{
		"installation_secret":                "legacy-installation",
		"installation_secret_previous":       "legacy-previous",
		"installation_secret_previous_until": "2026-12-20T00:00:00Z",
		"encryption_key_previous":            "legacy-encryption-key",
		"encryption_key_previous_until":      "2026-12-21T00:00:00Z",
	}
	values, sources := LegacyAppSecretsForImport()
	if len(values) != len(want) {
		t.Fatalf("captured %d legacy secrets, want %d: %v", len(values), len(want), values)
	}
	for name, value := range want {
		if values[name] != value {
			t.Errorf("legacy app secret %q = %q, want %q", name, values[name], value)
		}
	}
	if len(sources[path]) == 0 {
		t.Fatal("legacy app secret source paths were not captured")
	}
	beforeImport, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeImport, migrated) {
		t.Fatalf("source changed before the database import completed:\n%s", beforeImport)
	}
	for _, value := range want {
		if !bytes.Contains(beforeImport, []byte(value)) {
			t.Errorf("source secret %q was removed before import", value)
		}
	}
	if err := RemoveLegacyAppSecrets(); err != nil {
		t.Fatalf("remove imported legacy secrets: %v", err)
	}
	removed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range want {
		if bytes.Contains(removed, []byte(value)) {
			t.Errorf("imported app secret %q remains in the source", value)
		}
	}
	for _, preserved := range []string{
		"# preserve this comment exactly\n",
		"theme: 'dark'  # preserve this unrelated setting exactly\n",
	} {
		if !bytes.Contains(removed, []byte(preserved)) {
			t.Errorf("unrelated source bytes %q changed:\n%s", preserved, removed)
		}
	}
	removalBackup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read app secret removal backup: %v", err)
	}
	if !bytes.Equal(removalBackup, beforeImport) {
		t.Fatalf("app secret removal backup differs from pre-removal source:\n%s", removalBackup)
	}
}

func TestMalformedLegacyHTTPSPortIsRemovedAfterExactBackup(t *testing.T) {
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("server:\n  port: 8080\n  https_port: invalid\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	migrated := migrateLegacyConfigYAML(path, original)
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read migration backup: %v", err)
	}
	if !bytes.Equal(backup, original) {
		t.Fatalf("migration backup differs from original bytes:\n%s", backup)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(migrated, &document); err != nil || len(document.Content) == 0 {
		t.Fatalf("parse migrated legacy HTTPS port: %v\n%s", err, migrated)
	}
	root := document.Content[0]
	if yamlNodeAtPath(root, []string{"server", "https_port"}) != nil {
		t.Fatalf("malformed legacy HTTPS port remains after its backup was written:\n%s", migrated)
	}
	if port := yamlNodeAtPath(root, []string{"server", "port"}); port == nil || port.Value != "8080" {
		t.Fatalf("server.port = %v, want the original HTTP port 8080", port)
	}
}

func TestLegacyDeepConfigPathTailJoinsWithUnderscores(t *testing.T) {
	original := []byte("server:\n  web:\n    cache:\n      static:\n        max:\n          age: 30\n")
	migrated := migrateLegacyConfigYAML("server.yml", original)
	var document yaml.Node
	if err := yaml.Unmarshal(migrated, &document); err != nil || len(document.Content) == 0 {
		t.Fatalf("parse migrated deep config path: %v\n%s", err, migrated)
	}
	value := yamlNodeAtPath(document.Content[0], []string{"web", "cache", "static", "max_age"})
	if value == nil || value.Value != "30" {
		t.Fatalf("migrated web.cache.static.max_age = %v, want 30\n%s", value, migrated)
	}
	if yamlNodeAtPath(document.Content[0], []string{"web", "cache", "static", "max", "age"}) != nil {
		t.Fatalf("deep legacy path remains after migration:\n%s", migrated)
	}
	canonical := []byte("web:\n  cache:\n    static:\n      max:\n        age: 30\n")
	unchanged := migrateLegacyConfigYAML("server.yml", canonical)
	if !bytes.Equal(unchanged, canonical) {
		t.Fatalf("canonical top-level deep path was rewritten:\n%s", unchanged)
	}
}

func TestLegacyMetricsAliasesMigrateToCanonicalServicePaths(t *testing.T) {
	original := []byte("server:\n  metrics:\n    prometheus:\n      token: canonical-prometheus\n    auth:\n      allow_unauthenticated: true\n      tokens:\n        prometheus: prom-legacy\n        grafana: graf-legacy\n        loki: loki-pull-legacy\n    loki:\n      token: loki-push-legacy\nlogs:\n  loki:\n    push_url: https://logs.example.test/api/v1/push\n    tenant_id: tenant-legacy\n    auth_bearer_token: duplicate-push\n")
	migrated := migrateLegacyConfigYAML("server.yml", original)
	var document yaml.Node
	if err := yaml.Unmarshal(migrated, &document); err != nil {
		t.Fatalf("parse migrated metrics config: %v\n%s", err, migrated)
	}
	root := document.Content[0]
	metrics := mappingValue(root, "metrics")
	for _, entry := range []struct {
		path []string
		want string
	}{
		{[]string{"prometheus", "token"}, "canonical-prometheus"},
		{[]string{"grafana", "token"}, "graf-legacy"},
		{[]string{"loki", "token", "pull"}, "loki-pull-legacy"},
		{[]string{"loki", "token", "push"}, "loki-push-legacy"},
		{[]string{"loki", "url"}, "https://logs.example.test/api/v1/push"},
		{[]string{"loki", "tenant"}, "tenant-legacy"},
	} {
		value := yamlNodeAtPath(metrics, entry.path)
		if value == nil || value.Value != entry.want {
			t.Errorf("migrated metrics.%s = %v, want %q\n%s", strings.Join(entry.path, "."), value, entry.want, migrated)
		}
	}
	if value := yamlNodeAtPath(metrics, []string{"allow_unauthenticated"}); value == nil || value.Value != "true" {
		t.Errorf("migrated metrics.allow_unauthenticated = %v, want true", value)
	}
	if strings.Contains(string(migrated), "auth_bearer_token") || strings.Contains(string(migrated), "prometheus: prom-legacy") {
		t.Fatalf("legacy metrics aliases remain after migration:\n%s", migrated)
	}
	normalizeConfigNodeToRuntime(root)
	var cfg ApplicationConfig
	if err := root.Decode(&cfg); err != nil {
		t.Fatalf("decode canonical metrics config: %v\n%s", err, migrated)
	}
	if cfg.Server.Metrics.Prometheus.Token != "canonical-prometheus" || cfg.Server.Metrics.Grafana.Token != "graf-legacy" ||
		cfg.Server.Metrics.Loki.Token.Pull != "loki-pull-legacy" || cfg.Server.Metrics.Loki.Token.Push != "loki-push-legacy" ||
		cfg.Server.Metrics.Loki.URL != "https://logs.example.test/api/v1/push" || cfg.Server.Metrics.Loki.Tenant != "tenant-legacy" {
		t.Fatalf("decoded migrated metrics config = %+v", cfg.Server.Metrics)
	}
}

func TestConflictingLegacyDNSProviderAliasesDegradeConfiguration(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("server:\n  ssl:\n    dns01:\n      provider: cloudflare\n    letsencrypt:\n      provider: route53\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("load conflicting legacy DNS provider aliases: %v", err)
	}
	if !cfg.Server.ConfigConflict {
		t.Fatal("conflicting DNS provider aliases did not mark configuration conflict")
	}
	if cfg.Server.SSL.LetsEncrypt.DNSProvider != "" {
		t.Errorf("ambiguous DNS provider = %q, want unset", cfg.Server.SSL.LetsEncrypt.DNSProvider)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"provider: cloudflare", "provider: route53"} {
		if !strings.Contains(string(data), alias) {
			t.Errorf("conflicting source alias %q was not preserved:\n%s", alias, data)
		}
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read preserved conflict backup: %v", err)
	}
	if !bytes.Equal(backup, original) {
		t.Fatalf("conflicting aliases were not preserved in an exact backup:\n%s", backup)
	}
}

func TestMalformedLegacyDNSProviderAliasesArePreserved(t *testing.T) {
	original := []byte("ssl:\n  dns01:\n    provider: { name: cloudflare }\n  letsencrypt:\n    provider: { name: cloudflare }\n")
	migrated := migrateLegacyConfigYAML("server.yml", original)
	if !bytes.Equal(migrated, original) {
		t.Fatalf("malformed provider aliases were rewritten instead of preserved:\n%s", migrated)
	}
	root := rootBeforeMigration(migrated)
	for _, path := range [][]string{{"ssl", "dns01", "provider"}, {"ssl", "letsencrypt", "provider"}} {
		value := yamlNodeAtPath(root, path)
		if value == nil || value.Kind != yaml.MappingNode {
			t.Errorf("malformed alias %s was not retained as a mapping: %v", strings.Join(path, "."), value)
		}
	}
}

func TestLegacyFlatDNSCredentialKeysMoveToEncryptedSecrets(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("ssl:\n  letsencrypt:\n    dns_provider: cloudflare\n    dns_credentials_CF_DNS_API_TOKEN: legacy-token\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("load flat DNS credential alias: %v", err)
	}
	value := cfg.Server.SSL.LetsEncrypt.DNSCredentials["CF_DNS_API_TOKEN"]
	if !strings.HasPrefix(value, "enc:v1:") {
		t.Fatalf("DNS credential in config = %q, want enc:v1 encrypted value", value)
	}
	secrets, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(secrets, []byte("enc:v1:")) || bytes.Contains(secrets, []byte("legacy-token")) {
		t.Fatalf("secrets.yml did not store an encrypted credential:\n%s", secrets)
	}
	serverConfig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(serverConfig, []byte("legacy-token")) || bytes.Contains(serverConfig, []byte("dns_credentials_CF_DNS_API_TOKEN")) {
		t.Fatalf("legacy plaintext DNS credential remains in server.yml:\n%s", serverConfig)
	}
}

func TestLegacyEncryptedDNSCredentialsMigrateToFlatSecrets(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	encryptionKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x31}, 32))
	legacyCredentials, err := secret.EncryptDNSCredential(encryptionKey, `{"CF_DNS_API_TOKEN":"legacy-token"}`)
	if err != nil {
		t.Fatal(err)
	}
	original := []byte("server:\n  security:\n    encryption_key: " + encryptionKey + "\n  ssl:\n    dns01:\n      provider: cloudflare\n      credentials_encrypted: '" + legacyCredentials + "'\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("load encrypted legacy DNS credentials: %v", err)
	}
	if cfg.Server.ConfigMigrationFailed {
		t.Fatal("valid legacy DNS credentials marked configuration migration failed")
	}
	if cfg.Server.SSL.LetsEncrypt.DNSProvider != "cloudflare" {
		t.Fatalf("DNS provider = %q, want cloudflare", cfg.Server.SSL.LetsEncrypt.DNSProvider)
	}
	credential := cfg.Server.SSL.LetsEncrypt.DNSCredentials["CF_DNS_API_TOKEN"]
	if !strings.HasPrefix(credential, "enc:v1:") {
		t.Fatal("migrated DNS credential is not stored as an enc:v1 value")
	}
	plaintext, err := secret.DecryptDNSCredential(encryptionKey, credential)
	if err != nil || plaintext != "legacy-token" {
		t.Fatalf("migrated DNS credential did not decrypt correctly: err=%v", err)
	}
	serverConfig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(serverConfig, []byte("credentials_encrypted")) || bytes.Contains(serverConfig, []byte("legacy-token")) {
		t.Fatalf("successfully migrated legacy credential remains in server.yml:\n%s", serverConfig)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read migration backup: %v", err)
	}
	if !bytes.Contains(backup, []byte("credentials_encrypted")) || !bytes.Contains(backup, []byte(legacyCredentials)) {
		t.Fatalf("migration backup did not retain legacy encrypted value:\n%s", backup)
	}
}

func TestLegacyEncryptedDNSCredentialsMigrateFromDropInWithoutBaseConfig(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	configPath := filepath.Join(dir, "server.yml")
	dropInDir := filepath.Join(dir, "server.d")
	if err := os.MkdirAll(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	encryptionKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x33}, 32))
	legacyCredentials, err := secret.EncryptDNSCredential(encryptionKey, `{"CF_DNS_API_TOKEN":"drop-in-token"}`)
	if err != nil {
		t.Fatal(err)
	}
	dropInPath := filepath.Join(dropInDir, "legacy.yml")
	if err := os.WriteFile(filepath.Join(dir, "secrets.yml"), []byte("server:\n  security:\n    encryption_key: "+encryptionKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	original := []byte("ssl:\n  letsencrypt:\n    dns_provider: cloudflare\n    credentials_encrypted: '" + legacyCredentials + "'\n")
	if err := os.WriteFile(dropInPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(configPath)
	if err != nil {
		t.Fatalf("load first-run config with legacy DNS drop-in: %v", err)
	}
	credential := cfg.Server.SSL.LetsEncrypt.DNSCredentials["CF_DNS_API_TOKEN"]
	if !strings.HasPrefix(credential, "enc:v1:") {
		t.Fatal("drop-in legacy credential was not migrated to an enc:v1 value")
	}
	secrets, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(secrets, []byte("enc:v1:")) || bytes.Contains(secrets, []byte("drop-in-token")) {
		t.Fatalf("first-run secrets file did not preserve encrypted credential storage:\n%s", secrets)
	}
	updated, err := os.ReadFile(dropInPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(updated, []byte("credentials_encrypted")) || bytes.Contains(updated, []byte("drop-in-token")) {
		t.Fatalf("drop-in legacy credential remained after migration:\n%s", updated)
	}
	backup, err := os.ReadFile(dropInPath + ".bak")
	if err != nil {
		t.Fatalf("read drop-in migration backup: %v", err)
	}
	if !bytes.Equal(backup, original) {
		t.Fatalf("drop-in backup = %q, want original bytes %q", backup, original)
	}
}

func TestUnreadableSecretsClearDNSCredentialsFromConfig(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	configPath := filepath.Join(dir, "server.yml")
	serverConfig := []byte("ssl:\n  letsencrypt:\n    dns_provider: cloudflare\n    dns_credentials:\n      CF_DNS_API_TOKEN: yaml-token\n")
	if err := os.WriteFile(configPath, serverConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.yml"), []byte("ssl: [unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(configPath)
	if err != nil {
		t.Fatalf("load with unreadable secrets file: %v", err)
	}
	if !cfg.Server.SecretsUnreadable {
		t.Fatal("invalid secrets file did not mark secrets unreadable")
	}
	if len(cfg.Server.SSL.LetsEncrypt.DNSCredentials) != 0 {
		t.Fatal("DNS credentials from config remained active while secrets.yml was unreadable")
	}
}

func TestFailedLegacyEncryptedDNSCredentialsStayInSourceAndDegradeHealth(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	encryptionKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x32}, 32))
	original := []byte("server:\n  security:\n    encryption_key: " + encryptionKey + "\n  ssl:\n    letsencrypt:\n      dns_provider: cloudflare\n      credentials_encrypted: 'enc:v1:invalid'\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("load malformed encrypted legacy DNS credentials: %v", err)
	}
	if !cfg.Server.ConfigMigrationFailed {
		t.Fatal("malformed legacy DNS credentials did not degrade configuration")
	}
	serverConfig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(serverConfig, []byte("credentials_encrypted")) || !bytes.Contains(serverConfig, []byte("enc:v1:invalid")) {
		t.Fatalf("failed migration removed the legacy value from server.yml:\n%s", serverConfig)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read failed migration backup: %v", err)
	}
	if !bytes.Contains(backup, []byte("credentials_encrypted")) || !bytes.Contains(backup, []byte("enc:v1:invalid")) {
		t.Fatalf("failed migration backup did not retain the legacy encrypted value:\n%s", backup)
	}
}

func TestLegacyMetricsTokensMoveToSecretsAtCanonicalPaths(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("server:\n  metrics:\n    auth:\n      tokens:\n        prometheus: prometheus-legacy-secret\nlogs:\n  loki:\n    auth_bearer_token: loki-legacy-secret\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatalf("write legacy metrics config: %v", err)
	}
	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("load legacy metrics config: %v", err)
	}
	if cfg.Server.Metrics.Prometheus.Token != "prometheus-legacy-secret" || cfg.Server.Metrics.Loki.Token.Push != "loki-legacy-secret" {
		t.Fatalf("loaded canonical metrics secrets = %+v", cfg.Server.Metrics)
	}
	migrated, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated server.yml: %v", err)
	}
	for _, secret := range []string{"prometheus-legacy-secret", "loki-legacy-secret"} {
		if strings.Contains(string(migrated), secret) {
			t.Errorf("server.yml retains migrated metrics credential %q", secret)
		}
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read exact migration backup: %v", err)
	}
	wantBackup := migrateLegacyConfigYAML(filepath.Join(dir, "migration-preview.yml"), original)
	if !bytes.Equal(backup, wantBackup) {
		t.Fatal("legacy metrics migration backup differs from the bytes before secret hand-off")
	}
	legacySecretsPath := filepath.Join(dir, "legacy-secrets.yml")
	if err := os.WriteFile(legacySecretsPath, []byte("metrics:\n  auth:\n    tokens:\n      prometheus: legacy-secret-from-secrets\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var legacySecrets ApplicationConfig
	loaded, err := loadSecrets(legacySecretsPath, &legacySecrets)
	if err != nil || !loaded || legacySecrets.Server.Metrics.Prometheus.Token != "legacy-secret-from-secrets" {
		t.Fatalf("legacy metrics secret was not migrated in memory: loaded=%t token=%q err=%v", loaded, legacySecrets.Server.Metrics.Prometheus.Token, err)
	}
	secretData, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatalf("read canonical secrets.yml: %v", err)
	}
	var secretDocument yaml.Node
	if err := yaml.Unmarshal(secretData, &secretDocument); err != nil || len(secretDocument.Content) == 0 {
		t.Fatalf("parse canonical secrets.yml: %v", err)
	}
	secretRoot := secretDocument.Content[0]
	for _, entry := range []struct {
		path []string
		want string
	}{
		{[]string{"metrics", "prometheus", "token"}, "prometheus-legacy-secret"},
		{[]string{"metrics", "loki", "token", "push"}, "loki-legacy-secret"},
	} {
		value := yamlNodeAtPath(secretRoot, entry.path)
		if value == nil || value.Value != entry.want {
			t.Errorf("secrets.yml %s = %v, want configured credential", strings.Join(entry.path, "."), value)
		}
	}
}

func TestLegacyScheduleMigrationWarnsForUnknownAndMalformedTasks(t *testing.T) {
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("schedule:\n  unknown_task: \"0 0 * * *\"\n  geoip_update: {}\n  public_ip_refresh: \"0 5 * * *\"\n  backup_daily: \"0 2 * * *\"\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&warnings)
	t.Cleanup(func() { log.SetOutput(previousOutput) })
	migrated := migrateLegacyConfigYAML(path, original)
	if strings.Contains(string(migrated), "\nschedule:\n") {
		t.Fatalf("legacy schedule keys remain after migration:\n%s", migrated)
	}
	if !strings.Contains(string(migrated), "public_ip_refresh:\n    schedule: \"0 5 * * *\"") {
		t.Fatalf("valid legacy schedule was not migrated to the canonical flat task shape:\n%s", migrated)
	}
	if !strings.Contains(string(migrated), "backup_daily:\n    schedule: \"0 2 * * *\"") {
		t.Fatalf("valid backup_daily schedule was not migrated:\n%s", migrated)
	}
	for _, warning := range []string{"legacy scheduler task \"unknown_task\" is unknown", "legacy scheduler task \"geoip_update\" has a malformed schedule"} {
		if !strings.Contains(warnings.String(), warning) {
			t.Errorf("migration warnings do not include %q:\n%s", warning, warnings.String())
		}
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("read migration backup: %v", err)
	}
	if !bytes.Equal(backup, original) {
		t.Fatalf("migration backup differs from original bytes:\n%s", backup)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(migrated, &document); err != nil {
		t.Fatalf("parse migrated scheduler config: %v", err)
	}
	normalizeConfigNodeToRuntime(document.Content[0])
	var cfg ApplicationConfig
	if err := document.Content[0].Decode(&cfg); err != nil {
		t.Fatalf("decode migrated scheduler config: %v", err)
	}
	if got := cfg.Server.Scheduler.Tasks.PublicIPRefresh.Schedule; got != "0 5 * * *" {
		t.Fatalf("decoded migrated schedule = %q, want %q", got, "0 5 * * *")
	}
	if got := cfg.Server.Scheduler.Tasks.Backup.Schedule; got != "0 2 * * *" {
		t.Fatalf("decoded backup_daily schedule = %q, want %q", got, "0 2 * * *")
	}
}

func TestCanonicalSchedulerTaskShapeMapsToRuntime(t *testing.T) {
	data := []byte("scheduler:\n  enabled: true\n  tasks:\n    geoip_update:\n      enabled: true\n      schedule: \"0 3 * * 0\"\n  geoip_update:\n    enabled: false\n    schedule: \"0 4 * * *\"\n")
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	normalizeConfigNodeToRuntime(document.Content[0])
	var cfg ApplicationConfig
	if err := document.Content[0].Decode(&cfg); err != nil {
		t.Fatalf("decode canonical scheduler config: %v", err)
	}
	if got := cfg.Server.Scheduler.Tasks.GeoIPUpdate.Schedule; got != "0 4 * * *" {
		t.Fatalf("decoded schedule = %q, want %q", got, "0 4 * * *")
	}
	if cfg.Server.Scheduler.Tasks.GeoIPUpdate.Enabled {
		t.Fatal("canonical task enabled=false was not applied")
	}
	canonicalizeRuntimeConfigNode(document.Content[0])
	if mappingValue(mappingValue(document.Content[0], "scheduler"), "tasks") != nil {
		encoded, _ := yaml.Marshal(document.Content[0])
		t.Fatalf("canonical YAML contains the noncanonical scheduler.tasks nesting:\n%s", encoded)
	}
}

func TestCanonicalizeSchedulerTasksPrunesUnknownKeysAndDefaultTasks(t *testing.T) {
	content := "scheduler:\n  geoip_update:\n    enabled: true\n    schedule: \"0 4 * * 0\"\n    retry_on_fail: true\n    retry_delay: 1h\n    timeout: 1h\n    obsolete: remove-me\n  token_cleanup:\n    enabled: true\n    schedule: \"@every 15m\"\n    retry_on_fail: false\n    retry_delay: \"\"\n    timeout: 1h\n"
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(content), &document); err != nil || len(document.Content) == 0 {
		t.Fatalf("parse scheduler config: %v", err)
	}
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	canonicalizeSchedulerNode(document.Content[0], "server.yml")
	schedulerNode := mappingValue(document.Content[0], "scheduler")
	geoIPTask := mappingValue(schedulerNode, "geoip_update")
	if geoIPTask == nil {
		t.Fatal("non-default geoip_update task was removed")
	}
	if mappingValue(geoIPTask, "obsolete") != nil {
		t.Fatal("unknown scheduler task key was retained")
	}
	if mappingValue(schedulerNode, "token_cleanup") != nil {
		t.Fatal("default token_cleanup task was written")
	}
	if !strings.Contains(output.String(), `geoip_update.obsolete`) || !strings.Contains(output.String(), "server.yml") || !strings.Contains(output.String(), "at line 8") {
		t.Errorf("unknown scheduler key warning omitted key, file, or line: %q", output.String())
	}
}

func TestSecretHandoffPreservesUnrelatedSourceBytes(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	sourcePath := filepath.Join(dir, "server.yml")
	original := []byte("# operator settings\nnotify:\n  email:\n    smtp_password: old-secret   # remove this credential\n    smtp_host: \"mail.example.test\"  # preserve exact style\nweb:\n  ui:\n    theme: 'dark'\n")
	if err := os.WriteFile(sourcePath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.yml"), []byte("notify:\n  email:\n    smtp_password: old-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configSources["notify.email.smtp_password"] = configValueSource{
		file:     sourcePath,
		yamlPath: []string{"notify", "email", "smtp_password"},
	}
	cfg := DefaultApplicationConfig()
	cfg.Server.Notifications.Email.SMTP.Password = "old-secret"
	if err := migrateConfigSecretsFromSources(cfg); err != nil {
		t.Fatalf("migrateConfigSecretsFromSources() error = %v", err)
	}
	saved, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "old-secret") {
		t.Fatalf("source credential was not removed:\n%s", saved)
	}
	for _, preserved := range []string{"# operator settings\n", "smtp_host: \"mail.example.test\"  # preserve exact style\n", "theme: 'dark'\n"} {
		if !strings.Contains(string(saved), preserved) {
			t.Errorf("source bytes %q were not preserved:\n%s", preserved, saved)
		}
	}
	backup, err := os.ReadFile(sourcePath + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != string(original) {
		t.Fatalf("source backup differs from original bytes:\n%s", backup)
	}
}

func TestSecretHandoffRemovesCredentialsFromFlowAndBlockMappings(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	sourcePath := filepath.Join(dir, "server.yml")
	original := []byte("notify:\n  email: {\n    smtp_password: first-secret,\n    smtp_host: mail.example.test\n  }\nserver:\n  token: second-secret\n")
	if err := os.WriteFile(sourcePath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	configSources["notify.email.smtp_password"] = configValueSource{file: sourcePath, yamlPath: []string{"notify", "email", "smtp_password"}}
	configSources["server.token"] = configValueSource{file: sourcePath, yamlPath: []string{"server", "token"}}
	cfg := DefaultApplicationConfig()
	cfg.Server.Notifications.Email.SMTP.Password = "first-secret"
	cfg.Server.Token = "second-secret"
	if err := migrateConfigSecretsFromSources(cfg); err != nil {
		t.Fatalf("migrateConfigSecretsFromSources() error = %v", err)
	}
	saved, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "first-secret") || strings.Contains(string(saved), "second-secret") {
		t.Fatalf("secret fallback left a credential in the source file:\n%s", saved)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(saved, &document); err != nil {
		t.Fatalf("secret handoff produced invalid YAML: %v\n%s", err, saved)
	}
}

func TestPrepareSecretSourceMigrationsRejectsUnlocatableSourceWithoutWriting(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	sourcePath := filepath.Join(dir, "server.yml")
	original := []byte("# operator settings\nserver:\n  token: value-secret\n  port: 8080\n")
	if err := os.WriteFile(sourcePath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	configSources["server.token"] = configValueSource{file: sourcePath, yamlPath: []string{"server", "missing"}}
	cfg := DefaultApplicationConfig()
	cfg.Server.Token = "value-secret"
	if migrations, err := prepareConfigSecretSourceMigrations(cfg); err == nil || len(migrations) != 0 {
		t.Fatalf("prepareConfigSecretSourceMigrations() = %v, %v; want no plan and an error", migrations, err)
	}
	saved, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, original) {
		t.Fatalf("failed preflight changed the source bytes:\n%s", saved)
	}
	if _, err := os.Stat(sourcePath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("failed preflight wrote a backup before secrets were persisted: %v", err)
	}
}

func TestSecretHandoffRollsBackSourcesAndSecretsWhenBackupFails(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	firstPath := filepath.Join(dir, "first.yml")
	secondPath := filepath.Join(dir, "second.yml")
	firstOriginal := []byte("server:\n  token: first-secret\n")
	secondOriginal := []byte("server:\n  token: second-secret\n")
	for path, data := range map[string][]byte{firstPath: firstOriginal, secondPath: secondOriginal} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(secondPath+".bak", 0o700); err != nil {
		t.Fatal(err)
	}
	secretsPath := filepath.Join(dir, "secrets.yml")
	previousSecrets := []byte("server:\n  token: prior-secret\n")
	if err := os.WriteFile(secretsPath, previousSecrets, 0o600); err != nil {
		t.Fatal(err)
	}
	configSources["server.token"] = configValueSource{file: firstPath, yamlPath: []string{"server", "token"}}
	cfg := DefaultApplicationConfig()
	cfg.Server.Token = "first-secret"
	migrations := []configSecretSourceMigration{
		{path: firstPath, original: firstOriginal, updated: []byte("server: {}\n"), keys: []string{"server.token"}},
		{path: secondPath, original: secondOriginal, updated: []byte("server: {}\n"), keys: []string{"server.token"}},
	}
	if err := saveSecrets(secretsPath, cfg); err != nil {
		t.Fatalf("saveSecrets() error = %v", err)
	}
	persistedSecrets, err := os.ReadFile(secretsPath)
	if err != nil {
		t.Fatalf("read persisted secrets: %v", err)
	}
	if err := applyConfigSecretSourceMigrations(migrations); err == nil {
		t.Fatal("applyConfigSecretSourceMigrations() succeeded despite an unusable backup destination")
	} else if rollbackErr := restoreConfigFileIfUnchanged(secretsPath, persistedSecrets, previousSecrets, true); rollbackErr != nil {
		t.Fatalf("restore persisted secrets: %v", rollbackErr)
	}
	for path, want := range map[string][]byte{firstPath: firstOriginal, secondPath: secondOriginal, secretsPath: previousSecrets} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read rolled-back file %s: %v", path, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s after rollback = %q, want %q", path, got, want)
		}
	}
}

func TestFirstRunSecretHandoffRollsBackSecretsWhenDropInBackupFails(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	dropInDir := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dropInPath := filepath.Join(dropInDir, "10-mail.yml")
	original := []byte("server:\n  token: first-run-secret\n")
	if err := os.WriteFile(dropInPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dropInPath+".bak", 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "server.yml")
	if _, err := LoadApplicationConfig(configPath); err == nil {
		t.Fatal("LoadApplicationConfig() succeeded despite an unusable drop-in backup destination")
	}
	gotSource, err := os.ReadFile(dropInPath)
	if err != nil {
		t.Fatalf("read drop-in after failed first run: %v", err)
	}
	if !bytes.Equal(gotSource, original) {
		t.Fatalf("drop-in changed after failed first-run handoff: %q", gotSource)
	}
	if _, err := os.Stat(filepath.Join(dir, "secrets.yml")); !os.IsNotExist(err) {
		t.Fatalf("failed first-run handoff left secrets.yml behind: %v", err)
	}
}

func TestSecretHandoffPreservesSourceChangedAfterPreflight(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	sourcePath := filepath.Join(dir, "server.yml")
	original := []byte("server:\n  token: source-secret\n")
	if err := os.WriteFile(sourcePath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	configSources["server.token"] = configValueSource{file: sourcePath, yamlPath: []string{"server", "token"}}
	cfg := DefaultApplicationConfig()
	cfg.Server.Token = "source-secret"
	migrations, err := prepareConfigSecretSourceMigrations(cfg)
	if err != nil {
		t.Fatalf("prepareConfigSecretSourceMigrations() error = %v", err)
	}
	newer := []byte("server:\n  token: newer-secret\n")
	if err := os.WriteFile(sourcePath, newer, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyConfigSecretSourceMigrations(migrations); err == nil {
		t.Fatal("applyConfigSecretSourceMigrations() succeeded after its source changed")
	}
	got, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newer) {
		t.Fatalf("source after failed handoff = %q, want concurrent update %q", got, newer)
	}
	if _, err := os.Stat(sourcePath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("changed source received a stale backup: %v", err)
	}
}

func TestSecretRollbackPreservesFileChangedAfterPersistence(t *testing.T) {
	dir := newTestDir(t)
	path := filepath.Join(dir, "secrets.yml")
	newer := []byte("server:\n  token: newer-secret\n")
	if err := os.WriteFile(path, newer, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := restoreConfigFileIfUnchanged(path, []byte("server:\n  token: saved-secret\n"), []byte("server:\n  token: prior-secret\n"), true); err == nil {
		t.Fatal("restoreConfigFileIfUnchanged() replaced a concurrent secret update")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newer) {
		t.Fatalf("secrets after failed rollback = %q, want concurrent update %q", got, newer)
	}
}

func TestConfigSourceMapUpdatePreservesUntouchedBytes(t *testing.T) {
	original := []byte("# keep this header\nbranding:\n  content:\n    footer:\n      format: html\n      body: old body\nweb:\n  ui:\n    theme: 'dark'  # keep exact style\n")
	var document yaml.Node
	if err := yaml.Unmarshal(original, &document); err != nil || len(document.Content) == 0 {
		t.Fatalf("parse source YAML: %v", err)
	}
	var replacementDocument yaml.Node
	if err := yaml.Unmarshal([]byte("format: md\nbody: new body\n"), &replacementDocument); err != nil || len(replacementDocument.Content) == 0 {
		t.Fatalf("parse replacement YAML: %v", err)
	}
	updated, ok, err := setYAMLSourcePath(original, document.Content[0], []string{"branding", "content", "footer"}, replacementDocument.Content[0])
	if err != nil || !ok {
		t.Fatalf("setYAMLSourcePath() = %v, %v; want successful source update", ok, err)
	}
	if !strings.Contains(string(updated), "theme: 'dark'  # keep exact style\n") || !strings.Contains(string(updated), "# keep this header\n") {
		t.Fatalf("map update changed unrelated source bytes:\n%s", updated)
	}
	var result yaml.Node
	if err := yaml.Unmarshal(updated, &result); err != nil {
		t.Fatalf("updated source is invalid YAML: %v\n%s", err, updated)
	}
}

func TestConfigSourceRemovalClearsSourceAttribution(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(path, []byte("branding:\n  title: old title\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configSources["branding.title"] = configValueSource{file: path, yamlPath: []string{"branding", "title"}}
	values := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if err := writeConfigSourceChanges(path, map[string][]string{"branding.title": {"branding", "title"}}, values); err != nil {
		t.Fatalf("writeConfigSourceChanges() error = %v", err)
	}
	if _, exists := configSources["branding.title"]; exists {
		t.Fatal("removed configuration value retained stale source attribution")
	}
}

func TestConfigSourceFallbackKeepsLaterUpdates(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("# keep this header\nvalues:\n  first: old\n  second: old\n  author: 'O''Reilly' # keep exact style\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	var valuesDocument yaml.Node
	if err := yaml.Unmarshal([]byte("values:\n  first:\n    nested: new\n  second: new\n  author: O'Reilly\n"), &valuesDocument); err != nil {
		t.Fatal(err)
	}
	changes := map[string][]string{
		"values.first":  {"values", "first"},
		"values.second": {"values", "second"},
	}
	if err := writeConfigSourceChanges(path, changes, valuesDocument.Content[0]); err != nil {
		t.Fatalf("writeConfigSourceChanges() error = %v", err)
	}
	var saved yaml.Node
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &saved); err != nil {
		t.Fatalf("saved configuration is invalid YAML: %v", err)
	}
	values := mappingValue(saved.Content[0], "values")
	firstKey := bytes.Index(data, []byte("  first:"))
	secondKey := bytes.Index(data, []byte("  second:"))
	authorKey := bytes.Index(data, []byte("  author:"))
	if firstKey < 0 || secondKey < 0 || authorKey < 0 || firstKey >= secondKey || secondKey >= authorKey {
		t.Errorf("structural update changed existing key order:\n%s", data)
	}
	if got := mappingValue(mappingValue(values, "first"), "nested"); got == nil || got.Value != "new" {
		t.Errorf("saved values.first.nested = %v, want %q", got, "new")
	}
	for key, want := range map[string]string{"second": "new"} {
		got := mappingValue(values, key)
		if got == nil || got.Value != want {
			t.Errorf("saved values.%s = %v, want %q", key, got, want)
		}
	}
	for _, preserved := range []string{"# keep this header\n", "author: 'O''Reilly' # keep exact style\n"} {
		if !bytes.Contains(data, []byte(preserved)) {
			t.Errorf("untouched YAML source %q was not preserved:\n%s", preserved, data)
		}
	}
}

func TestConfigSourceUnsupportedReplacementLeavesSourceUntouched(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("# keep this header\nvalues:\n  first:\n    nested: old\n  second: 'keep style' # preserve\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	var valuesDocument yaml.Node
	if err := yaml.Unmarshal([]byte("values:\n  first: replaced\n  second: keep style\n"), &valuesDocument); err != nil {
		t.Fatal(err)
	}
	err := writeConfigSourceChanges(path, map[string][]string{"values.first": {"values", "first"}}, valuesDocument.Content[0])
	if err == nil {
		t.Fatal("writeConfigSourceChanges() succeeded without a byte-preserving source rewrite")
	}
	saved, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(saved, original) {
		t.Fatalf("unsupported rewrite changed the source bytes:\n%s", saved)
	}
}

func TestConfigSourceScalarToSequencePreservesCommentsAndUntouchedBytes(t *testing.T) {
	original := []byte("# retain header\nvalues:\n  items: old # retain key comment\nafter: 'keep style'\n")
	var before, after yaml.Node
	if err := yaml.Unmarshal(original, &before); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte("values:\n  items:\n    - first\n    - second\nafter: keep style\n"), &after); err != nil {
		t.Fatal(err)
	}
	saved, ok, err := rewriteYAMLSourceDiff(original, before.Content[0], after.Content[0])
	if err != nil {
		t.Fatalf("rewriteYAMLSourceDiff() error = %v", err)
	}
	if !ok {
		t.Fatal("scalar-to-sequence source edit was not supported")
	}
	for _, preserved := range []string{"# retain header\n", "items:  # retain key comment\n", "after: 'keep style'\n"} {
		if !bytes.Contains(saved, []byte(preserved)) {
			t.Errorf("source bytes %q were not preserved:\n%s", preserved, saved)
		}
	}
	var result yaml.Node
	if err := yaml.Unmarshal(saved, &result); err != nil {
		t.Fatalf("source edit produced invalid YAML: %v\n%s", err, saved)
	}
	items := mappingValue(mappingValue(result.Content[0], "values"), "items")
	if items == nil || items.Kind != yaml.SequenceNode || len(items.Content) != 2 || items.Content[0].Value != "first" || items.Content[1].Value != "second" {
		t.Fatalf("saved values.items = %v, want the two replacement sequence entries", items)
	}
}

func TestConfigSourceBlockScalarUpdatePreservesUntouchedBytes(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("# preserve header\nvalues:\n  message: | # keep header comment\n    old line\n  author: 'O''Reilly' # keep exact style\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	var valuesDocument yaml.Node
	if err := yaml.Unmarshal([]byte("values:\n  message: |\n    new line\n    second line\n  author: O'Reilly\n"), &valuesDocument); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigSourceChanges(path, map[string][]string{"values.message": {"values", "message"}}, valuesDocument.Content[0]); err != nil {
		t.Fatalf("writeConfigSourceChanges() error = %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, preserved := range []string{"# preserve header\n", "message: | # keep header comment\n", "author: 'O''Reilly' # keep exact style\n"} {
		if !bytes.Contains(saved, []byte(preserved)) {
			t.Errorf("untouched YAML source %q was not preserved:\n%s", preserved, saved)
		}
	}
	var document yaml.Node
	if err := yaml.Unmarshal(saved, &document); err != nil {
		t.Fatalf("saved configuration is invalid YAML: %v\n%s", err, saved)
	}
	if got := mappingValue(mappingValue(document.Content[0], "values"), "message"); got == nil || got.Value != "new line\nsecond line\n" {
		t.Errorf("saved values.message = %v, want multiline replacement", got)
	}
}

func TestConfigSourceBlockScalarUpdatePreservesCRLFAndBlankLines(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("# preserve header\r\nvalues:\r\n  message: | # keep header comment\r\n    old line\r\n\r\n    old second line\r\n  author: 'O''Reilly' # keep exact style\r\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	var valuesDocument yaml.Node
	if err := yaml.Unmarshal([]byte("values:\n  message: |\n    new line\n\n    second line\n  author: O'Reilly\n"), &valuesDocument); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigSourceChanges(path, map[string][]string{"values.message": {"values", "message"}}, valuesDocument.Content[0]); err != nil {
		t.Fatalf("writeConfigSourceChanges() error = %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bytes.ReplaceAll(saved, []byte("\r\n"), nil), []byte("\n")) || bytes.Contains(saved, []byte("\r\r\n")) {
		t.Fatalf("block scalar update changed CRLF line endings:\n%q", saved)
	}
	for _, preserved := range []string{"# preserve header\r\n", "message: | # keep header comment\r\n", "author: 'O''Reilly' # keep exact style\r\n"} {
		if !bytes.Contains(saved, []byte(preserved)) {
			t.Errorf("untouched YAML source %q was not preserved:\n%q", preserved, saved)
		}
	}
	var document yaml.Node
	if err := yaml.Unmarshal(saved, &document); err != nil {
		t.Fatalf("saved configuration is invalid YAML: %v\n%s", err, saved)
	}
	if got := mappingValue(mappingValue(document.Content[0], "values"), "message"); got == nil || got.Value != "new line\n\nsecond line\n" {
		t.Errorf("saved values.message = %v, want multiline replacement with a blank line", got)
	}
}

func TestConfigSourceBlockScalarToSingleLinePreservesCRLF(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("values:\r\n  message: | # keep header comment\r\n    old line\r\n  author: 'O''Reilly' # keep exact style\r\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	var valuesDocument yaml.Node
	if err := yaml.Unmarshal([]byte("values:\n  message: replacement\n  author: O'Reilly\n"), &valuesDocument); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigSourceChanges(path, map[string][]string{"values.message": {"values", "message"}}, valuesDocument.Content[0]); err != nil {
		t.Fatalf("writeConfigSourceChanges() error = %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bytes.ReplaceAll(saved, []byte("\r\n"), nil), []byte("\n")) || bytes.Contains(saved, []byte("\r\r\n")) {
		t.Fatalf("single-line update changed CRLF line endings:\n%q", saved)
	}
	if !bytes.Contains(saved, []byte("message: replacement # keep header comment\r\n")) || !bytes.Contains(saved, []byte("author: 'O''Reilly' # keep exact style\r\n")) {
		t.Fatalf("single-line update changed the header comment or untouched YAML bytes:\n%q", saved)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(saved, &document); err != nil {
		t.Fatalf("saved configuration is invalid YAML: %v\n%s", err, saved)
	}
	if got := mappingValue(mappingValue(document.Content[0], "values"), "message"); got == nil || got.Value != "replacement" {
		t.Errorf("saved values.message = %v, want %q", got, "replacement")
	}
}

func TestMultilineFlowMappingSourceEditPreservesUntouchedBytes(t *testing.T) {
	original := []byte("# preserve header\nsettings: {\n  first: old,\n  second: keep,\n  author: O'Reilly,\n  typed: !!str \"value } kept\"\n}\nafter: 'exact'  # preserve suffix\n")
	var document yaml.Node
	if err := yaml.Unmarshal(original, &document); err != nil {
		t.Fatal(err)
	}
	root := document.Content[0]
	settings := mappingValue(root, "settings")
	updated := cloneYAMLNode(settings)
	removeMappingValue(updated, "first")
	saved, ok := replaceYAMLNodeText(original, settings, updated)
	if !ok {
		t.Fatal("multiline flow mapping edit did not use a source-preserving patch")
	}
	if !strings.HasPrefix(string(saved), "# preserve header\nsettings: ") || !strings.HasSuffix(string(saved), "\nafter: 'exact'  # preserve suffix\n") {
		t.Fatalf("flow mapping edit changed bytes outside the affected mapping:\n%s", saved)
	}
	if strings.Contains(string(saved), "first: old") || !strings.Contains(string(saved), "second: keep") || !strings.Contains(string(saved), "author: O'Reilly") || !strings.Contains(string(saved), "typed: !!str \"value } kept\"") {
		t.Fatalf("flow mapping replacement is incorrect:\n%s", saved)
	}
	var result yaml.Node
	if err := yaml.Unmarshal(saved, &result); err != nil {
		t.Fatalf("flow mapping edit produced invalid YAML: %v\n%s", err, saved)
	}
}

func TestConfigSourceScalarUpdatePreservesCRLF(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("branding:\r\n  title: old title\r\n  tagline: 'keep style'\r\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	var valuesDocument yaml.Node
	if err := yaml.Unmarshal([]byte("branding:\n  title: new title\n  tagline: 'keep style'\n"), &valuesDocument); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigSourceChanges(path, map[string][]string{"branding.title": {"branding", "title"}}, valuesDocument.Content[0]); err != nil {
		t.Fatalf("writeConfigSourceChanges() error = %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(saved, []byte("title: new title\r\n")) || !bytes.Contains(saved, []byte("tagline: 'keep style'\r\n")) {
		t.Fatalf("scalar update did not preserve CRLF source bytes:\n%q", saved)
	}
}

func TestSetLastNotifiedVersion(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := SetLastNotifiedVersion("1.2.3"); err != nil {
		t.Fatalf("SetLastNotifiedVersion: %v", err)
	}
	if GetApplicationConfig().Server.Update.LastNotifiedVersion != "1.2.3" {
		t.Errorf("Update.LastNotifiedVersion = %q, want 1.2.3", GetApplicationConfig().Server.Update.LastNotifiedVersion)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), "1.2.3") {
		t.Error("expected SetLastNotifiedVersion to persist version to disk")
	}

	// Reloading from disk must round-trip the persisted value.
	reloaded, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("reload Load: %v", err)
	}
	if reloaded.Server.Update.LastNotifiedVersion != "1.2.3" {
		t.Errorf("reloaded Update.LastNotifiedVersion = %q, want 1.2.3", reloaded.Server.Update.LastNotifiedVersion)
	}
}

func TestSetSSLLastExpiryWarningDays(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")

	if _, err := LoadApplicationConfig(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := SetSSLLastExpiryWarningDays(7); err != nil {
		t.Fatalf("SetSSLLastExpiryWarningDays: %v", err)
	}
	if GetApplicationConfig().Server.SSL.LastExpiryWarningDays != 7 {
		t.Errorf("SSL.LastExpiryWarningDays = %d, want 7", GetApplicationConfig().Server.SSL.LastExpiryWarningDays)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), "last_expiry_warning_days: 7") {
		t.Error("expected SetSSLLastExpiryWarningDays to persist value to disk")
	}

	// Reloading from disk must round-trip the persisted value.
	reloaded, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("reload Load: %v", err)
	}
	if reloaded.Server.SSL.LastExpiryWarningDays != 7 {
		t.Errorf("reloaded SSL.LastExpiryWarningDays = %d, want 7", reloaded.Server.SSL.LastExpiryWarningDays)
	}

	// Resetting to 0 (e.g. after a successful renewal) must also persist.
	if err := SetSSLLastExpiryWarningDays(0); err != nil {
		t.Fatalf("SetSSLLastExpiryWarningDays(0): %v", err)
	}
	if GetApplicationConfig().Server.SSL.LastExpiryWarningDays != 0 {
		t.Errorf("SSL.LastExpiryWarningDays = %d, want 0", GetApplicationConfig().Server.SSL.LastExpiryWarningDays)
	}
}

func TestGetTheme(t *testing.T) {
	resetGlobalState(t)
	if GetConfiguredWebTheme() != "dark" {
		t.Errorf("GetConfiguredWebTheme() = %q, want dark", GetConfiguredWebTheme())
	}
}

func TestGetCORS(t *testing.T) {
	resetGlobalState(t)
	if got := GetConfiguredCORSOrigins(); len(got) != 1 || got[0] != "*" {
		t.Errorf("GetConfiguredCORSOrigins() default = %v, want [*]", got)
	}

	cfg := DefaultApplicationConfig()
	cfg.Server.CORS.AllowedOrigins = []string{"https://example.com"}
	if err := UpdateApplicationConfig(cfg); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := GetConfiguredCORSOrigins(); len(got) != 1 || got[0] != "https://example.com" {
		t.Errorf("GetConfiguredCORSOrigins() = %v, want [https://example.com]", got)
	}

	// Empty CORS must fall back to "*".
	cfg2 := DefaultApplicationConfig()
	cfg2.Server.CORS.AllowedOrigins = nil
	if err := UpdateApplicationConfig(cfg2); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := GetConfiguredCORSOrigins(); len(got) != 1 || got[0] != "*" {
		t.Errorf("GetConfiguredCORSOrigins() with empty CORS = %v, want [*]", got)
	}
}

func TestFormatStringSlice(t *testing.T) {
	tests := []struct {
		name  string
		input []string
		want  string
	}{
		{"empty", []string{}, "[]"},
		{"nil", nil, "[]"},
		{"single", []string{"US"}, `["US"]`},
		{"multiple", []string{"US", "CA"}, `["US", "CA"]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatStringSlice(tt.input); got != tt.want {
				t.Errorf("formatStringSlice(%v) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestFormatAnnouncementMessages(t *testing.T) {
	if got := formatAnnouncementMessages(nil); got != "[]" {
		t.Errorf("formatAnnouncementMessages(nil) = %q, want []", got)
	}
	if got := formatAnnouncementMessages([]AnnouncementMessage{}); got != "[]" {
		t.Errorf("formatAnnouncementMessages(empty) = %q, want []", got)
	}

	msgs := []AnnouncementMessage{
		{
			ID:          "maintenance-1",
			Type:        "warning",
			Title:       "Scheduled maintenance",
			Message:     "Downtime expected",
			Start:       "2026-01-01T00:00:00Z",
			End:         "2026-01-02T00:00:00Z",
			Dismissible: true,
		},
	}
	got := formatAnnouncementMessages(msgs)
	for _, want := range []string{
		`id: "maintenance-1"`,
		`type: "warning"`,
		`title: "Scheduled maintenance"`,
		`message: "Downtime expected"`,
		`start: "2026-01-01T00:00:00Z"`,
		`end: "2026-01-02T00:00:00Z"`,
		`dismissible: true`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("formatAnnouncementMessages() = %q, want it to contain %q", got, want)
		}
	}
}

func TestValidateConfigFixesInvalidAnnouncementType(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Web.Announcements.Messages = []AnnouncementMessage{
		{ID: "a", Type: "bogus"},
		{ID: "b", Type: "success"},
	}

	validateConfig(cfg)

	if cfg.Web.Announcements.Messages[0].Type != "info" {
		t.Errorf("Messages[0].Type = %q, want default %q", cfg.Web.Announcements.Messages[0].Type, "info")
	}
	if cfg.Web.Announcements.Messages[1].Type != "success" {
		t.Errorf("Messages[1].Type = %q, want untouched %q", cfg.Web.Announcements.Messages[1].Type, "success")
	}
}

func TestDefaultApplicationConfigNotifications(t *testing.T) {
	cfg := DefaultApplicationConfig()

	if cfg.Server.Notifications.WebUI.Position != "top-right" {
		t.Errorf("WebUI.Position = %q, want top-right", cfg.Server.Notifications.WebUI.Position)
	}
	if cfg.Server.Notifications.WebUI.Duration != 3 || cfg.Server.Notifications.WebUI.WarningDuration != 5 {
		t.Errorf("WebUI durations = (%d, %d), want (3, 5)", cfg.Server.Notifications.WebUI.Duration, cfg.Server.Notifications.WebUI.WarningDuration)
	}
	if cfg.Server.Notifications.Email.Enabled {
		t.Error("Email.Enabled = true, want false by default")
	}
	if cfg.Server.Notifications.Email.SMTP.Port != 587 {
		t.Errorf("SMTP.Port = %d, want 587", cfg.Server.Notifications.Email.SMTP.Port)
	}
	if cfg.Server.Notifications.Email.SMTP.TLS != "auto" {
		t.Errorf("SMTP.TLS = %q, want auto", cfg.Server.Notifications.Email.SMTP.TLS)
	}
	if cfg.Server.Notifications.Email.SMTP.Host != "" {
		t.Errorf("SMTP.Host = %q, want empty by default", cfg.Server.Notifications.Email.SMTP.Host)
	}

	wantEvents := map[string]bool{
		"startup":                        false,
		"shutdown":                       false,
		"backup_complete":                false,
		"backup_failed":                  true,
		"ssl_expiring":                   true,
		"ssl_renewed":                    false,
		"ssl_renewal_failed":             true,
		"security_alert":                 true,
		"security_report_received":       true,
		"security_report_acknowledgment": true,
		"security_report_status":         true,
		"scheduler_error":                true,
		"update_available":               false,
		"update_installed":               true,
		"update_failed":                  true,
		"update_staged":                  true,
		"disk_low":                       true,
	}
	for event, want := range wantEvents {
		if got := cfg.Server.Notifications.Email.Events[event]; got != want {
			t.Errorf("Events[%q] = %v, want %v", event, got, want)
		}
	}
	if len(cfg.Server.Notifications.Email.Events) != len(wantEvents) {
		t.Errorf("Events has %d entries, want %d", len(cfg.Server.Notifications.Email.Events), len(wantEvents))
	}
}

func TestValidateConfigRestoresInvalidToastDurations(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.Notifications.WebUI.Duration = -1
	cfg.Server.Notifications.WebUI.WarningDuration = -1
	validateConfig(cfg)
	if cfg.Server.Notifications.WebUI.Duration != 3 || cfg.Server.Notifications.WebUI.WarningDuration != 5 {
		t.Fatalf("validated WebUI durations = (%d, %d), want defaults (3, 5)", cfg.Server.Notifications.WebUI.Duration, cfg.Server.Notifications.WebUI.WarningDuration)
	}
}

func TestApplySMTPEnvOverrides(t *testing.T) {
	envVars := map[string]string{
		"SMTP_HOST":       "smtp.example.com",
		"SMTP_PORT":       "465",
		"SMTP_USERNAME":   "operator",
		"SMTP_PASSWORD":   "s3cret",
		"SMTP_TLS":        "tls",
		"SMTP_FROM_NAME":  "Airports Ops",
		"SMTP_FROM_EMAIL": "ops@example.com",
	}
	for k, v := range envVars {
		t.Setenv(k, v)
	}

	cfg := DefaultApplicationConfig()
	applySMTPEnvOverrides(cfg)

	smtp := cfg.Server.Notifications.Email.SMTP
	if smtp.Host != "smtp.example.com" {
		t.Errorf("SMTP.Host = %q, want smtp.example.com", smtp.Host)
	}
	if smtp.Port != 465 {
		t.Errorf("SMTP.Port = %d, want 465", smtp.Port)
	}
	if smtp.Username != "operator" {
		t.Errorf("SMTP.Username = %q, want operator", smtp.Username)
	}
	if smtp.Password != "s3cret" {
		t.Errorf("SMTP.Password = %q, want s3cret", smtp.Password)
	}
	if smtp.TLS != "tls" {
		t.Errorf("SMTP.TLS = %q, want tls", smtp.TLS)
	}
	if cfg.Server.Notifications.Email.From.Name != "Airports Ops" {
		t.Errorf("From.Name = %q, want Airports Ops", cfg.Server.Notifications.Email.From.Name)
	}
	if cfg.Server.Notifications.Email.From.Email != "ops@example.com" {
		t.Errorf("From.Email = %q, want ops@example.com", cfg.Server.Notifications.Email.From.Email)
	}
}

func TestApplySMTPEnvOverridesInvalidPortIgnored(t *testing.T) {
	t.Setenv("SMTP_PORT", "not-a-number")

	cfg := DefaultApplicationConfig()
	applySMTPEnvOverrides(cfg)

	if cfg.Server.Notifications.Email.SMTP.Port != 587 {
		t.Errorf("SMTP.Port = %d, want unchanged default 587 on invalid env value", cfg.Server.Notifications.Email.SMTP.Port)
	}
}

func TestApplySMTPEnvOverridesNoneSet(t *testing.T) {
	cfg := DefaultApplicationConfig()
	applySMTPEnvOverrides(cfg)

	if cfg.Server.Notifications.Email.SMTP.Host != "" {
		t.Errorf("SMTP.Host = %q, want empty when no env vars set", cfg.Server.Notifications.Email.SMTP.Host)
	}
	if cfg.Server.Notifications.Email.SMTP.Port != 587 {
		t.Errorf("SMTP.Port = %d, want default 587 when no env vars set", cfg.Server.Notifications.Email.SMTP.Port)
	}
}

func TestApplyInitialConnectionEnvOverridesUseURLSchemes(t *testing.T) {
	t.Setenv("DATABASE_DRIVER", "sqlite")
	t.Setenv("DATABASE_URL", "libsql://airports.example.test/db")
	t.Setenv("CACHE_URL", "valkey://airports-cache:6379")
	t.Setenv("CACHE_TYPE", "redis")
	cfg := DefaultApplicationConfig()
	applyInitialConnectionEnvOverrides(cfg)

	if cfg.Server.Database.Driver != "libsql" {
		t.Errorf("Database.Driver = %q, want scheme-selected libsql", cfg.Server.Database.Driver)
	}
	if cfg.Server.Cache.Type != "valkey" || cfg.Server.Cache.URL != "valkey://airports-cache:6379" {
		t.Errorf("Cache = %+v, want URL-selected valkey connection", cfg.Server.Cache)
	}
}

func TestDatabaseHostWithoutTypeKeepsFirstRunInRejectedDatabaseState(t *testing.T) {
	for _, name := range []string{"DATABASE_URL", "DATABASE_DRIVER", "DB_TYPE", "DB_TOKEN"} {
		t.Setenv(name, "")
	}
	t.Setenv("DB_HOST", "remote.example.test")
	cfg := DefaultApplicationConfig()
	applyInitialConnectionEnvOverrides(cfg)
	if cfg.Server.Database.Driver != "libsql" || cfg.Server.Database.URL != "libsql://" {
		t.Fatalf("database = %+v, want rejected libSQL URL so startup enters database maintenance", cfg.Server.Database)
	}
}

func TestCacheFieldEnvironmentSeedsFirstRunAndSecrets(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	t.Setenv("CACHE_HOST", "cache.example.test")
	t.Setenv("CACHE_PORT", "6380")
	t.Setenv("CACHE_DB", "3")
	t.Setenv("CACHE_USER", "airport-app")
	t.Setenv("CACHE_PASSWORD", "secret-value")

	cfg, err := LoadApplicationConfig(path)
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if cfg.Server.Cache.Type != "valkey" || cfg.Server.Cache.Host != "cache.example.test" || cfg.Server.Cache.Port != 6380 || cfg.Server.Cache.DB != 3 || cfg.Server.Cache.Username != "airport-app" || cfg.Server.Cache.Password != "secret-value" {
		t.Fatalf("first-run cache = %+v, want separate CACHE_* values", cfg.Server.Cache)
	}
	secretBytes, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatalf("read first-run secrets: %v", err)
	}
	if !strings.Contains(string(secretBytes), "secret-value") {
		t.Errorf("CACHE_PASSWORD is missing from secrets.yml")
	}
}

func TestCacheURLOverridesSeparateCacheEnvironment(t *testing.T) {
	t.Setenv("CACHE_URL", "redis://cache.example.test:6379/2")
	t.Setenv("CACHE_TYPE", "valkey")
	t.Setenv("CACHE_HOST", "ignored.example.test")
	cfg := DefaultApplicationConfig()
	applyInitialConnectionEnvOverrides(cfg)
	if cfg.Server.Cache.Type != "redis" || cfg.Server.Cache.URL != "redis://cache.example.test:6379/2" || cfg.Server.Cache.Host != "localhost" {
		t.Fatalf("cache = %+v, want CACHE_URL to override CACHE_*", cfg.Server.Cache)
	}
}

func TestCacheUnixSocketEnvironmentSeedsURL(t *testing.T) {
	t.Setenv("CACHE_HOST", "unix:///run/valkey/valkey.sock")
	cfg := DefaultApplicationConfig()
	applyInitialConnectionEnvOverrides(cfg)
	if cfg.Server.Cache.Type != "valkey" || cfg.Server.Cache.URL != "unix:///run/valkey/valkey.sock" {
		t.Fatalf("cache = %+v, want Unix socket URL with Valkey", cfg.Server.Cache)
	}
}

func TestCacheUnixSocketURLSelectsValkey(t *testing.T) {
	t.Setenv("CACHE_URL", "unix:///run/valkey/valkey.sock?db=0")
	cfg := DefaultApplicationConfig()
	applyInitialConnectionEnvOverrides(cfg)
	if cfg.Server.Cache.Type != "valkey" || cfg.Server.Cache.URL != "unix:///run/valkey/valkey.sock?db=0" {
		t.Fatalf("cache from Unix socket URL = %+v, want valkey with the configured URL", cfg.Server.Cache)
	}
}

func TestApplyInitialConnectionEnvOverridesPreserveSavedValues(t *testing.T) {
	t.Setenv("DATABASE_URL", "file:ignored.db")
	t.Setenv("CACHE_URL", "redis://ignored:6379")
	cfg := DefaultApplicationConfig()
	cfg.Server.Database.URL = "file:saved.db"
	cfg.Server.Cache.URL = "valkey://saved:6379"
	cfg.Server.Cache.Type = "valkey"
	applyInitialConnectionEnvOverrides(cfg)
	if cfg.Server.Database.URL != "file:saved.db" || cfg.Server.Cache.URL != "valkey://saved:6379" {
		t.Errorf("first-run environment replaced saved values: database=%q cache=%q", cfg.Server.Database.URL, cfg.Server.Cache.URL)
	}
}

func TestApplyEnvironmentReferencesAcrossStringFields(t *testing.T) {
	t.Setenv("APIMGR_TEST_TAGLINE", "Configured tagline")
	t.Setenv("DATABASE_URL", "file:expanded.db")
	cfg := DefaultApplicationConfig()
	cfg.Server.Branding.Tagline = "${APIMGR_TEST_TAGLINE:-fallback tagline}"
	cfg.Server.Database.URL = "${DATABASE_URL}"
	cfg.Server.Notifications.Email.From.Name = "${APIMGR_MISSING_NAME:-Airport team}"
	applyEnvironmentReferences(cfg)
	if cfg.Server.Branding.Tagline != "Configured tagline" {
		t.Errorf("branding tagline = %q, want environment value", cfg.Server.Branding.Tagline)
	}
	if cfg.Server.Database.URL != "file:expanded.db" {
		t.Errorf("database URL = %q, want expanded environment reference", cfg.Server.Database.URL)
	}
	if cfg.Server.Notifications.Email.From.Name != "Airport team" {
		t.Errorf("email name = %q, want default substitution", cfg.Server.Notifications.Email.From.Name)
	}
}

func TestValidateConfigReplacesInvalidValuesWithDefaults(t *testing.T) {
	def := DefaultApplicationConfig()
	cfg := DefaultApplicationConfig()

	cfg.Server.RateLimit.Read = RateLimitBucket{Requests: -1, Window: 0}
	cfg.Server.RateLimit.Write = RateLimitBucket{Requests: 0, Window: -5}
	cfg.Server.RateLimit.Health = RateLimitBucket{Requests: 5, Window: 5}
	cfg.Server.RateLimit.Strict = RateLimitBucket{Requests: 0, Window: 0}
	cfg.Server.RateLimit.AuthFailures = RateLimitBucket{Requests: -1, Window: 0}
	cfg.Server.RateLimit.GlobalBurst = 0
	cfg.Server.Database.Pool.MaxOpen = -1
	cfg.Server.Database.Pool.MaxIdle = 999
	cfg.Server.Cache.PoolSize = 0
	cfg.Server.Cache.MinIdle = -1
	cfg.Server.Maintenance.Cleanup.DiskThreshold = 150
	cfg.Server.Maintenance.Cleanup.LogRetentionDays = 0
	cfg.Server.Maintenance.Cleanup.BackupKeepCount = -3

	validateConfig(cfg)

	if cfg.Server.RateLimit.Read != def.Server.RateLimit.Read {
		t.Errorf("RateLimit.Read = %+v, want default %+v", cfg.Server.RateLimit.Read, def.Server.RateLimit.Read)
	}
	if cfg.Server.RateLimit.Write != def.Server.RateLimit.Write {
		t.Errorf("RateLimit.Write = %+v, want default %+v", cfg.Server.RateLimit.Write, def.Server.RateLimit.Write)
	}
	// Health bucket was already valid (5/5) - must be left untouched.
	if cfg.Server.RateLimit.Health != (RateLimitBucket{Requests: 5, Window: 5}) {
		t.Errorf("RateLimit.Health = %+v, want untouched {5 5}", cfg.Server.RateLimit.Health)
	}
	if cfg.Server.RateLimit.Strict != def.Server.RateLimit.Strict {
		t.Errorf("RateLimit.Strict = %+v, want default %+v", cfg.Server.RateLimit.Strict, def.Server.RateLimit.Strict)
	}
	if cfg.Server.RateLimit.AuthFailures != def.Server.RateLimit.AuthFailures {
		t.Errorf("RateLimit.AuthFailures = %+v, want default %+v", cfg.Server.RateLimit.AuthFailures, def.Server.RateLimit.AuthFailures)
	}
	if cfg.Server.RateLimit.GlobalBurst != def.Server.RateLimit.GlobalBurst {
		t.Errorf("RateLimit.GlobalBurst = %d, want default %d", cfg.Server.RateLimit.GlobalBurst, def.Server.RateLimit.GlobalBurst)
	}
	if cfg.Server.Database.Pool.MaxOpen != def.Server.Database.Pool.MaxOpen {
		t.Errorf("Database.Pool.MaxOpen = %d, want default %d", cfg.Server.Database.Pool.MaxOpen, def.Server.Database.Pool.MaxOpen)
	}
	if cfg.Server.Database.Pool.MaxIdle != def.Server.Database.Pool.MaxIdle {
		t.Errorf("Database.Pool.MaxIdle = %d, want default %d (exceeded max_open)", cfg.Server.Database.Pool.MaxIdle, def.Server.Database.Pool.MaxIdle)
	}
	if cfg.Server.Cache.PoolSize != def.Server.Cache.PoolSize {
		t.Errorf("Cache.PoolSize = %d, want default %d", cfg.Server.Cache.PoolSize, def.Server.Cache.PoolSize)
	}
	if cfg.Server.Cache.MinIdle != def.Server.Cache.MinIdle {
		t.Errorf("Cache.MinIdle = %d, want default %d", cfg.Server.Cache.MinIdle, def.Server.Cache.MinIdle)
	}
	if cfg.Server.Maintenance.Cleanup.DiskThreshold != def.Server.Maintenance.Cleanup.DiskThreshold {
		t.Errorf("Cleanup.DiskThreshold = %d, want default %d", cfg.Server.Maintenance.Cleanup.DiskThreshold, def.Server.Maintenance.Cleanup.DiskThreshold)
	}
	if cfg.Server.Maintenance.Cleanup.LogRetentionDays != def.Server.Maintenance.Cleanup.LogRetentionDays {
		t.Errorf("Cleanup.LogRetentionDays = %d, want default %d", cfg.Server.Maintenance.Cleanup.LogRetentionDays, def.Server.Maintenance.Cleanup.LogRetentionDays)
	}
	if cfg.Server.Maintenance.Cleanup.BackupKeepCount != def.Server.Maintenance.Cleanup.BackupKeepCount {
		t.Errorf("Cleanup.BackupKeepCount = %d, want default %d", cfg.Server.Maintenance.Cleanup.BackupKeepCount, def.Server.Maintenance.Cleanup.BackupKeepCount)
	}
}

func TestValidateConfigReplacesInvalidServerValues(t *testing.T) {
	defaults := DefaultApplicationConfig()
	cfg := DefaultApplicationConfig()
	cfg.Server.Port = "80,443"
	cfg.Server.Mode = "invalid"
	cfg.Server.Address = "bad address"
	cfg.Server.APIVersion = "v1/../v2"
	cfg.Server.SSL.MinVersion = "TLS1.0"
	cfg.Web.UI.Theme = "blue"
	cfg.Server.Cache.Type = "memcached"
	cfg.Server.GeoIP.UnknownBehavior = "block"
	cfg.Server.GeoIP.TorBehavior = "sometimes"
	cfg.Server.Compression.Level = 10
	cfg.Server.Compression.Types = []string{"application/json; invalid"}
	cfg.Server.Limits = LimitsConfig{MaxBodySize: "0MB", ReadTimeout: "never", WriteTimeout: "0s", IdleTimeout: "-1s"}
	cfg.Server.Scheduler.Tasks.SSLRenewal.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.GeoIPUpdate.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.BlocklistUpdate.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.CVEUpdate.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.UpdateCheck.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.TokenCleanup.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.LogRotation.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.Backup.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.BackupHourly.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.HealthCheck.Schedule = "invalid"
	cfg.Server.Scheduler.Tasks.TorHealth.Schedule = "invalid"
	cfg.Server.Tokens = OwnerTokensConfig{MaxLinked: -1, CookieMaxAge: "invalid", IdlePurgeDays: -1}

	validateConfig(cfg)

	if cfg.Server.Port != defaults.Server.Port {
		t.Errorf("Server.Port = %q, want default %q", cfg.Server.Port, defaults.Server.Port)
	}
	if cfg.Server.Mode != defaults.Server.Mode {
		t.Errorf("Server.Mode = %q, want default %q", cfg.Server.Mode, defaults.Server.Mode)
	}
	if cfg.Server.Tokens != defaults.Server.Tokens {
		t.Errorf("Server.Tokens = %+v, want defaults %+v", cfg.Server.Tokens, defaults.Server.Tokens)
	}
	if cfg.Server.Address != defaults.Server.Address {
		t.Errorf("Server.Address = %q, want default %q", cfg.Server.Address, defaults.Server.Address)
	}
	if cfg.Server.APIVersion != defaults.Server.APIVersion {
		t.Errorf("Server.APIVersion = %q, want default %q", cfg.Server.APIVersion, defaults.Server.APIVersion)
	}
	if cfg.Server.SSL.MinVersion != defaults.Server.SSL.MinVersion {
		t.Errorf("SSL.MinVersion = %q, want default %q", cfg.Server.SSL.MinVersion, defaults.Server.SSL.MinVersion)
	}
	if cfg.Web.UI.Theme != defaults.Web.UI.Theme {
		t.Errorf("Web.UI.Theme = %q, want default %q", cfg.Web.UI.Theme, defaults.Web.UI.Theme)
	}
	if cfg.Server.Cache.Type != defaults.Server.Cache.Type {
		t.Errorf("Cache.Type = %q, want default %q", cfg.Server.Cache.Type, defaults.Server.Cache.Type)
	}
	if cfg.Server.GeoIP.UnknownBehavior != "allow" || cfg.Server.GeoIP.TorBehavior != "allow" {
		t.Errorf("GeoIP behavior = %q/%q, want allow/allow", cfg.Server.GeoIP.UnknownBehavior, cfg.Server.GeoIP.TorBehavior)
	}
	if cfg.Server.Compression.Level != defaults.Server.Compression.Level || strings.Join(cfg.Server.Compression.Types, ",") != strings.Join(defaults.Server.Compression.Types, ",") {
		t.Errorf("Compression = %+v, want defaults %+v", cfg.Server.Compression, defaults.Server.Compression)
	}
	if got, want := cfg.Server.Scheduler.Tasks, defaults.Server.Scheduler.Tasks; got != want {
		t.Errorf("Scheduler.Tasks schedules were not restored to defaults: got %+v, want %+v", got, want)
	}
	if cfg.Server.Limits != defaults.Server.Limits {
		t.Errorf("Server.Limits = %+v, want defaults %+v", cfg.Server.Limits, defaults.Server.Limits)
	}
}

func TestValidateConfigPreservesValidServerValues(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.Port = "8090,8443"
	cfg.Server.SSL.Enabled = true
	cfg.Server.Mode = "dev"
	cfg.Server.Address = "[::1]"
	cfg.Server.APIVersion = "v2"
	cfg.Server.SSL.MinVersion = "TLS1.3"
	cfg.Web.UI.Theme = "light"
	cfg.Server.Cache.Type = "valkey"
	cfg.Server.Compression = CompressionConfig{Enabled: true, Level: 3, Types: []string{"text/plain", "application/*"}}
	cfg.Server.Limits = LimitsConfig{MaxBodySize: "2MB", ReadTimeout: "4s", WriteTimeout: "5s", IdleTimeout: "90s"}
	cfg.Server.Scheduler.Tasks.TokenCleanup.Schedule = "@every 15m"

	validateConfig(cfg)

	if cfg.Server.Port != "8090,8443" || cfg.Server.Mode != "dev" || cfg.Server.Address != "[::1]" || cfg.Server.APIVersion != "v2" {
		t.Errorf("valid server values changed: port=%q mode=%q address=%q api_version=%q", cfg.Server.Port, cfg.Server.Mode, cfg.Server.Address, cfg.Server.APIVersion)
	}
	if cfg.Server.SSL.MinVersion != "TLS1.3" || cfg.Web.UI.Theme != "light" || cfg.Server.Cache.Type != "valkey" {
		t.Errorf("valid option changed: min_version=%q theme=%q cache.type=%q", cfg.Server.SSL.MinVersion, cfg.Web.UI.Theme, cfg.Server.Cache.Type)
	}
	if cfg.Server.Compression.Level != 3 || strings.Join(cfg.Server.Compression.Types, ",") != "text/plain,application/*" {
		t.Errorf("valid compression settings changed: %+v", cfg.Server.Compression)
	}
	if cfg.Server.Scheduler.Tasks.TokenCleanup.Schedule != "@every 15m" {
		t.Errorf("TokenCleanup.Schedule = %q, want valid descriptor unchanged", cfg.Server.Scheduler.Tasks.TokenCleanup.Schedule)
	}
	if cfg.Server.Limits.MaxBodyBytes() != 2*1024*1024 || cfg.Server.Limits.ReadTimeoutDuration() != 4*time.Second || cfg.Server.Limits.WriteTimeoutDuration() != 5*time.Second || cfg.Server.Limits.IdleTimeoutDuration() != 90*time.Second {
		t.Errorf("valid server limits parsed incorrectly: %+v", cfg.Server.Limits)
	}
}

func TestValidateConfigLeavesValidValuesUntouched(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.RateLimit.GlobalBurst = 500
	cfg.Server.Database.Pool.MaxOpen = 20
	cfg.Server.Database.Pool.MaxIdle = 20
	cfg.Server.Cache.PoolSize = 50
	cfg.Server.Cache.MinIdle = 0
	cfg.Server.Maintenance.Cleanup.DiskThreshold = 1
	cfg.Server.Maintenance.Cleanup.BackupKeepCount = 0

	validateConfig(cfg)

	if cfg.Server.RateLimit.GlobalBurst != 500 {
		t.Errorf("RateLimit.GlobalBurst = %d, want untouched 500", cfg.Server.RateLimit.GlobalBurst)
	}
	if cfg.Server.Database.Pool.MaxOpen != 20 || cfg.Server.Database.Pool.MaxIdle != 20 {
		t.Errorf("Database.Pool = %+v, want untouched {MaxOpen:20 MaxIdle:20 ...}", cfg.Server.Database.Pool)
	}
	if cfg.Server.Cache.PoolSize != 50 || cfg.Server.Cache.MinIdle != 0 {
		t.Errorf("Cache pool = {%d %d}, want untouched {50 0}", cfg.Server.Cache.PoolSize, cfg.Server.Cache.MinIdle)
	}
	if cfg.Server.Maintenance.Cleanup.DiskThreshold != 1 {
		t.Errorf("Cleanup.DiskThreshold = %d, want untouched 1", cfg.Server.Maintenance.Cleanup.DiskThreshold)
	}
	if cfg.Server.Maintenance.Cleanup.BackupKeepCount != 0 {
		t.Errorf("Cleanup.BackupKeepCount = %d, want untouched 0", cfg.Server.Maintenance.Cleanup.BackupKeepCount)
	}
}

func TestSanitizedRedactsSMTPPassword(t *testing.T) {
	resetGlobalState(t)
	cfg := DefaultApplicationConfig()
	cfg.Server.Notifications.Email.SMTP.Password = "s3cret"
	cfg.Server.Pages.Contact.CaptchaSecretKey = "captcha-secret"
	cfg.Server.Token = "operator-token"
	cfg.Server.Metrics.Prometheus.Token = "prom-token"
	cfg.Server.Metrics.Grafana.Token = "graf-token"
	cfg.Server.Metrics.Loki.Token.Pull = "loki-token"
	mu.Lock()
	current = cfg
	mu.Unlock()

	sanitized := GetSanitizedApplicationConfig()

	if sanitized.Server.Notifications.Email.SMTP.Password != redactedValue {
		t.Errorf("Sanitized SMTP.Password = %q, want %q", sanitized.Server.Notifications.Email.SMTP.Password, redactedValue)
	}
	if sanitized.Server.Pages.Contact.CaptchaSecretKey != redactedValue {
		t.Errorf("Sanitized contact CAPTCHA secret = %q, want redacted", sanitized.Server.Pages.Contact.CaptchaSecretKey)
	}
	if sanitized.Server.Token != redactedValue ||
		sanitized.Server.Metrics.Prometheus.Token != redactedValue ||
		sanitized.Server.Metrics.Grafana.Token != redactedValue ||
		sanitized.Server.Metrics.Loki.Token.Pull != redactedValue {
		t.Error("GetSanitizedApplicationConfig() leaked an operator or metrics token")
	}
	if cfg.Server.Notifications.Email.SMTP.Password != "s3cret" || cfg.Server.Pages.Contact.CaptchaSecretKey != "captcha-secret" {
		t.Error("GetSanitizedApplicationConfig() must not mutate the original config's password")
	}
	if cfg.Server.Token != "operator-token" || cfg.Server.Metrics.Prometheus.Token != "prom-token" {
		t.Error("GetSanitizedApplicationConfig() must not mutate the original config's tokens")
	}
}

func TestValidateConfigFallsBackWhenExternalCaptchaKeysAreMissing(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.Pages.Contact.Captcha = "recaptcha"
	validateConfig(cfg)
	if cfg.Server.Pages.Contact.Captcha != DefaultApplicationConfig().Server.Pages.Contact.Captcha {
		t.Fatalf("validateConfig() captcha = %q, want default", cfg.Server.Pages.Contact.Captcha)
	}
	cfg.Server.Pages.Contact.Captcha = "recaptcha"
	cfg.Server.Pages.Contact.CaptchaSiteKey = "site-key"
	cfg.Server.Pages.Contact.CaptchaSecretKey = "secret-key"
	validateConfig(cfg)
	if cfg.Server.Pages.Contact.Captcha != "recaptcha" {
		t.Fatalf("validateConfig() captcha = %q, want recaptcha", cfg.Server.Pages.Contact.Captcha)
	}
}

func TestValidateContactAntispamKeepsZeroDisableAndResetsInvalidValues(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.Pages.Contact.Antispam.PerIP = 0
	cfg.Server.Pages.Contact.Antispam.Strikes = 0
	cfg.Server.Pages.Contact.Antispam.MaxLinks = -1
	cfg.Server.Pages.Contact.Antispam.Window = "not-a-duration"
	validateConfig(cfg)
	if cfg.Server.Pages.Contact.Antispam.PerIP != 0 || cfg.Server.Pages.Contact.Antispam.Strikes != 0 {
		t.Fatalf("zero contact antispam settings should disable their rules: %+v", cfg.Server.Pages.Contact.Antispam)
	}
	if cfg.Server.Pages.Contact.Antispam.MaxLinks != DefaultApplicationConfig().Server.Pages.Contact.Antispam.MaxLinks || cfg.Server.Pages.Contact.Antispam.Window != "1h" {
		t.Fatalf("invalid contact antispam values were not reset: %+v", cfg.Server.Pages.Contact.Antispam)
	}
}

func TestValidateConfigClearsInvalidAccent(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Web.UI.Accent = "url(javascript:alert(1))"
	validateConfig(cfg)
	if cfg.Web.UI.Accent != "" {
		t.Fatalf("invalid accent = %q, want empty built-in default", cfg.Web.UI.Accent)
	}
}

func TestGenerateConfigYAMLContainsAllSettings(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.CLI.BinaryDownload.RequireAuth = true
	cfg.Server.Update.CLIMinVersion = "1.2.3"
	cfg.Server.Metrics.Root.Enabled = false
	cfg.Server.Metrics.AllowUnauthenticated = true
	cfg.Server.Metrics.Prometheus.Token = "prom-token"
	cfg.Server.Metrics.Grafana.Token = "graf-token"
	cfg.Server.Metrics.Loki.Token.Pull = "loki-token"
	cfg.Server.Metrics.IncludeRuntime = false
	cfg.Server.Metrics.Loki = MetricsLokiConfig{
		Enabled: true, URL: "https://logs.example.test/api/v1/push", Debug: true,
		Tenant: "example-tenant", Username: "loki-user", Password: "loki-password",
		Environment: "test", Token: MetricsLokiTokenConfig{Push: "push-token", Pull: "loki-token"},
	}
	cfg.Server.Scheduler.Tasks.GeoIPUpdate.Schedule = "0 2 * * 0"
	cfg.Server.SSL.LetsEncrypt.DNSCredentials = map[string]string{"CF_DNS_API_TOKEN": "enc:v1:must-not-be-written"}

	generatedYAML := generateConfigYAML(cfg)
	if strings.Contains(generatedYAML, "dns_credentials:") || strings.Contains(generatedYAML, "must-not-be-written") || strings.Contains(generatedYAML, "dns_credentials_validated_at") {
		t.Fatal("generated server.yml contains DNS credentials or validation metadata")
	}
	var generatedDocument yaml.Node
	if err := yaml.Unmarshal([]byte(generatedYAML), &generatedDocument); err != nil || len(generatedDocument.Content) == 0 {
		t.Fatalf("parse generated server.yml: %v", err)
	}
	schedulerNode := mappingValue(generatedDocument.Content[0], "scheduler")
	if mappingValue(schedulerNode, "tasks") != nil || mappingValue(schedulerNode, "enabled") != nil {
		t.Fatalf("generated scheduler config contains removed or nested keys:\n%s", generatedYAML)
	}
	geoIPTask := mappingValue(schedulerNode, "geoip_update")
	if geoIPTask == nil {
		t.Fatalf("generated scheduler config missing non-default geoip_update task:\n%s", generatedYAML)
	}
	for _, key := range []string{"enabled", "schedule", "retry_on_fail", "retry_delay", "timeout"} {
		if mappingValue(geoIPTask, key) == nil {
			t.Errorf("generated scheduler task geoip_update missing required key %q", key)
		}
	}
	for _, task := range []string{
		"ssl_renewal", "public_ip_refresh", "blocklist_update", "cve_update", "update_check",
		"disk_check", "database_check", "token_cleanup", "log_rotation", "backup_daily",
		"backup_hourly", "healthcheck_self", "tor_health", "cookie_key_rotation",
		"keyserver_retry", "security_cleanup", "ip_block_cleanup", "health_probe", "i2p_health",
	} {
		if mappingValue(schedulerNode, task) != nil {
			t.Errorf("default scheduler task %q was written to generated config", task)
		}
	}
	if strings.Contains(generatedYAML, "compliance:\n    enabled:") {
		t.Error("generated server.yml contains a separate compliance-mode switch")
	}
	for _, expected := range []string{"baseurl: /", "db:", "cache:", "path: \"\"", "sync_interval: 30s", "max_age: 1h", "ssl:", "proxy:"} {
		if !strings.Contains(generatedYAML, expected) {
			t.Errorf("generated server.yml missing node setting %q:\n%s", expected, generatedYAML)
		}
	}
	if strings.Contains(generatedYAML, "offline_mode:") || strings.Contains(generatedYAML, "cache:\n    enabled:") {
		t.Errorf("generated server.yml contains removed database-cache switches:\n%s", generatedYAML)
	}
	for _, key := range []string{"metrics:", "scheduler:", "i18n:", "session:", "cli:", "output:", "web:"} {
		if !strings.Contains(generatedYAML, key) {
			t.Errorf("generated server.yml omitted setting %q", key)
		}
	}
	if strings.Contains(generatedYAML, "prom-token") || strings.Contains(generatedYAML, "graf-token") || strings.Contains(generatedYAML, "loki-token") {
		t.Error("generated server.yml contains metrics secrets")
	}
	metricsNode := mappingValue(generatedDocument.Content[0], "metrics")
	if metricsNode == nil || mappingValue(metricsNode, "auth") != nil {
		t.Fatalf("generated metrics config does not use canonical service keys:\n%s", generatedYAML)
	}
	for _, path := range [][]string{{"prometheus", "token"}, {"grafana", "token"}, {"loki", "token", "push"}, {"loki", "token", "pull"}} {
		if value := yamlNodeAtPath(metricsNode, path); value == nil || value.Value != "" {
			t.Errorf("generated metrics.%s = %v, want an empty secret value", strings.Join(path, "."), value)
		}
	}
}

func TestComplianceModeRequiresAtLeastOneStandard(t *testing.T) {
	if (ComplianceConfig{}).IsEnabled() {
		t.Fatal("compliance mode is enabled with no standards")
	}
	standards := []ComplianceConfig{
		{GDPR: true},
		{CCPA: true},
		{HIPAA: true},
		{SOC2: true},
		{PCIDSS: true},
		{ISO27001: true},
		{FedRAMP: true},
		{LGPD: true},
		{PIPEDA: true},
		{APPI: true},
		{PDPA: true},
	}
	for i, standard := range standards {
		if !standard.IsEnabled() {
			t.Errorf("compliance standard %d did not enable compliance mode", i)
		}
	}
}

func TestSessionConfigDefaultsAndValidation(t *testing.T) {
	defaults := DefaultApplicationConfig().Server.Session
	if defaults.CookieName != "session" || defaults.MaxAge != "0s" || defaults.Secure != "auto" || !defaults.HTTPOnly || defaults.SameSite != "lax" {
		t.Fatalf("session defaults = %+v, want secure browser-session defaults", defaults)
	}
	cfg := DefaultApplicationConfig()
	cfg.Server.Session.MaxAge = "invalid"
	cfg.Server.Session.Secure = "sometimes"
	cfg.Server.Session.SameSite = "cross-site"
	validateConfig(cfg)
	if cfg.Server.Session.MaxAge != defaults.MaxAge || cfg.Server.Session.Secure != defaults.Secure || cfg.Server.Session.SameSite != defaults.SameSite {
		t.Fatalf("invalid session settings were not reset to defaults: %+v", cfg.Server.Session)
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	tests := []struct {
		input string
		want  string
		valid bool
	}{
		{input: "", want: "/", valid: true},
		{input: "/", want: "/", valid: true},
		{input: "/myproject/", want: "/myproject", valid: true},
		{input: "/my//project", want: "/my/project", valid: true},
		{input: "myproject", valid: false},
		{input: "//example.com/path", valid: false},
		{input: "/myproject?x=1", valid: false},
		{input: "/my/../project", valid: false},
		{input: "/my/%2e%2e/project", valid: false},
	}
	for _, test := range tests {
		got, valid := NormalizeBaseURL(test.input)
		if got != test.want || valid != test.valid {
			t.Errorf("NormalizeBaseURL(%q) = (%q, %t), want (%q, %t)", test.input, got, valid, test.want, test.valid)
		}
	}
}

func TestValidateConfigReplacesInvalidBaseURL(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.BaseURL = "https://example.com/path"
	validateConfig(cfg)
	if cfg.Server.BaseURL != "/" {
		t.Errorf("BaseURL = %q, want default /", cfg.Server.BaseURL)
	}
}

func TestGenerateConfigYAMLDoesNotExposeTorEnableToggle(t *testing.T) {
	generated := generateConfigYAML(DefaultApplicationConfig())
	var document map[string]any
	if err := yaml.Unmarshal([]byte(generated), &document); err != nil {
		t.Fatalf("generated YAML is invalid: %v", err)
	}
	if _, ok := document["tor"]; !ok {
		t.Error("generated server.yml omitted the Tor configuration")
	}
}

func TestOutputConfigLoadsAndPersists(t *testing.T) {
	var cfg ApplicationConfig
	if err := yaml.Unmarshal([]byte("output:\n  color: false\n  emoji: true\n"), &cfg); err != nil {
		t.Fatalf("unmarshal output settings: %v", err)
	}
	if cfg.Output.Color == nil || *cfg.Output.Color {
		t.Fatalf("output.color = %v, want explicit false", cfg.Output.Color)
	}
	if cfg.Output.Emoji == nil || !*cfg.Output.Emoji {
		t.Fatalf("output.emoji = %v, want explicit true", cfg.Output.Emoji)
	}
	generated := generateConfigYAML(&cfg)
	if !strings.Contains(generated, "output:") || !strings.Contains(generated, "color: false") || !strings.Contains(generated, "emoji: true") {
		t.Fatal("generated server.yml omitted output settings")
	}
}

func TestLegacyLogRotationCompressionMigratesToGlobalLogSetting(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		wantGlobal     string
		wantAudit      string
		wantAuditEmpty bool
		wantNoGlobal   bool
	}{
		{
			name:       "legacy value becomes global default",
			input:      "scheduler:\n  log_rotation:\n    compress: true\n",
			wantGlobal: "true",
		},
		{
			name:       "canonical global value wins",
			input:      "log:\n  compress: false\nscheduler:\n  log_rotation:\n    compress: true\n",
			wantGlobal: "false",
		},
		{
			name:       "null global value inherits legacy value",
			input:      "log:\n  compress: null\nscheduler:\n  log_rotation:\n    compress: true\n",
			wantGlobal: "true",
		},
		{
			name:       "empty global value inherits legacy value",
			input:      "log:\n  compress: \"\"\nscheduler:\n  log_rotation:\n    compress: true\n",
			wantGlobal: "true",
		},
		{
			name:         "canonical audit override wins",
			input:        "log:\n  audit:\n    compress: true\nscheduler:\n  log_rotation:\n    compress: false\n",
			wantAudit:    "true",
			wantNoGlobal: true,
		},
		{
			name:           "empty audit override inherits legacy global value",
			input:          "log:\n  audit:\n    compress: \"\"\nscheduler:\n  log_rotation:\n    compress: true\n",
			wantGlobal:     "true",
			wantAuditEmpty: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetGlobalState(t)
			dir := newTestDir(t)
			path := filepath.Join(dir, "server.yml")
			original := []byte("# preserve this comment exactly\n" + test.input)
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			migrated := migrateLegacyConfigYAML(path, original)
			backup, err := os.ReadFile(path + ".bak")
			if err != nil {
				t.Fatalf("read migration backup: %v", err)
			}
			if !bytes.Equal(backup, original) {
				t.Fatalf("migration backup differs from original bytes:\n%s", backup)
			}
			saved, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read migrated source: %v", err)
			}
			if !bytes.Equal(saved, migrated) || !bytes.Contains(saved, []byte("# preserve this comment exactly\n")) {
				t.Fatalf("migration did not preserve the source comment or returned bytes:\n%s", saved)
			}
			root := rootBeforeMigration(saved)
			legacy := yamlNodeAtPath(root, []string{"scheduler", "log_rotation", "compress"})
			if legacy != nil {
				t.Fatalf("legacy scheduler.log_rotation.compress remains: %s", saved)
			}
			global := yamlNodeAtPath(root, []string{"log", "compress"})
			if test.wantNoGlobal {
				if global != nil {
					t.Fatalf("log.compress = %q, want unset because audit override is canonical", global.Value)
				}
			} else if global == nil || global.Value != test.wantGlobal {
				t.Fatalf("log.compress = %v, want %q", global, test.wantGlobal)
			}
			if test.wantAudit != "" {
				audit := yamlNodeAtPath(root, []string{"log", "audit", "compress"})
				if audit == nil || audit.Value != test.wantAudit {
					t.Fatalf("log.audit.compress = %v, want %q", audit, test.wantAudit)
				}
			}
			if test.wantAuditEmpty {
				audit := yamlNodeAtPath(root, []string{"log", "audit", "compress"})
				if audit == nil || audit.Tag != "!!str" || audit.Value != "" {
					t.Fatalf("log.audit.compress = %v, want an empty string override", audit)
				}
			}
		})
	}
}

func TestLegacyLogRotationCompressionPreservesInvalidLogSection(t *testing.T) {
	resetGlobalState(t)
	dir := newTestDir(t)
	path := filepath.Join(dir, "server.yml")
	original := []byte("# preserve invalid config exactly\nlog: invalid # original invalid value\nscheduler:\n  log_rotation:\n    compress: true\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	migrated := migrateLegacyConfigYAML(path, original)
	if !bytes.Equal(migrated, original) {
		t.Fatalf("invalid log section changed during migration:\n%s", migrated)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, original) {
		t.Fatalf("invalid log section was not preserved on disk:\n%s", saved)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("unchanged invalid source unexpectedly created a backup: %v", err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(saved, &document); err != nil {
		t.Fatalf("preserved source is invalid YAML: %v", err)
	}
	root := document.Content[0]
	logKeys := 0
	for index := 0; index+1 < len(root.Content); index += 2 {
		if root.Content[index].Value == "log" {
			logKeys++
		}
	}
	if logKeys != 1 {
		t.Fatalf("migration created duplicate log keys:\n%s", saved)
	}
}

func TestInvalidLogSectionDoesNotBlockSchedulerCanonicalization(t *testing.T) {
	content := "log: invalid\nscheduler:\n  enabled: false\n  tasks:\n    geoip_update:\n      enabled: true\n      schedule: '15 4 * * 1'\n"
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	canonicalizeSchedulerNode(document.Content[0])
	scheduler := mappingValue(document.Content[0], "scheduler")
	if mappingValue(scheduler, "enabled") != nil {
		t.Fatal("legacy scheduler.enabled was retained")
	}
	if mappingValue(scheduler, "tasks") != nil {
		t.Fatal("nested scheduler.tasks was retained")
	}
	geoIP := mappingValue(scheduler, "geoip_update")
	if geoIP == nil || mappingValue(geoIP, "schedule") == nil || mappingValue(geoIP, "schedule").Value != "15 4 * * 1" {
		t.Fatalf("scheduler.geoip_update was not canonicalized: %#v", geoIP)
	}
	logNode := mappingValue(document.Content[0], "log")
	if logNode == nil || logNode.Kind != yaml.ScalarNode || logNode.Value != "invalid" {
		t.Fatalf("invalid log section changed: %#v", logNode)
	}
}

func TestLoggingCompressionConfigDefaultsAndGeneratedYAML(t *testing.T) {
	cfg := DefaultApplicationConfig()
	if cfg.Server.Logging.Compress || cfg.Server.Logging.Audit.Compress != nil {
		t.Fatalf("logging compression defaults = global %t, audit %v; want false and unset", cfg.Server.Logging.Compress, cfg.Server.Logging.Audit.Compress)
	}
	generated := generateConfigYAML(cfg)
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(generated), &root); err != nil {
		t.Fatalf("parse generated config: %v", err)
	}
	logs := yamlNodeAtPath(root.Content[0], []string{"log"})
	global := mappingValue(logs, "compress")
	if global == nil || global.Value != "false" {
		t.Fatalf("generated logs.compress = %v, want false", global)
	}
	audit := yamlNodeAtPath(logs, []string{"audit", "compress"})
	if audit != nil {
		t.Fatalf("generated logs.audit.compress = %v, want omitted to inherit global", audit)
	}
	compressAudit := false
	cfg.Server.Logging.Audit.Compress = &compressAudit
	generated = generateConfigYAML(cfg)
	if err := yaml.Unmarshal([]byte(generated), &root); err != nil {
		t.Fatalf("parse generated config with audit override: %v", err)
	}
	logs = yamlNodeAtPath(root.Content[0], []string{"log"})
	audit = yamlNodeAtPath(logs, []string{"audit", "compress"})
	if audit == nil || audit.Value != "false" {
		t.Fatalf("generated logs.audit.compress = %v, want explicit false", audit)
	}
	var loaded ApplicationConfig
	if err := yaml.Unmarshal([]byte("server:\n  logs:\n    compress: true\n    audit:\n      compress: false\n"), &loaded); err != nil {
		t.Fatalf("load global and audit compression settings: %v", err)
	}
	if !loaded.Server.Logging.Compress || loaded.Server.Logging.Audit.Compress == nil || *loaded.Server.Logging.Audit.Compress {
		t.Fatalf("loaded compression settings = global %t, audit %v; want true and explicit false", loaded.Server.Logging.Compress, loaded.Server.Logging.Audit.Compress)
	}
	if err := yaml.Unmarshal([]byte("server:\n  logs:\n    compress: true\n    audit:\n      compress: \"\"\n"), &loaded); err != nil {
		t.Fatalf("load empty audit compression override: %v", err)
	}
	if !loaded.Server.Logging.Compress || loaded.Server.Logging.Audit.Compress != nil {
		t.Fatalf("empty audit compression override = global %t, audit %v; want true and unset", loaded.Server.Logging.Compress, loaded.Server.Logging.Audit.Compress)
	}
}

func TestRestoreConfigDefaultsAndSizeUnits(t *testing.T) {
	settings := DefaultApplicationConfig().Server.Restore
	if settings.MaxArchiveSize != "1G" || settings.MaxExpandedSize != "4G" || settings.MaxFiles != 10000 || settings.MaxFileSize != "512M" || settings.MaxRatio != 100 {
		t.Fatalf("restore defaults = %+v", settings)
	}
	if settings.MaxArchiveBytes() != 1<<30 || settings.MaxExpandedBytes() != 4<<30 || settings.MaxFileBytes() != 512<<20 {
		t.Fatalf("restore byte limits = %d/%d/%d", settings.MaxArchiveBytes(), settings.MaxExpandedBytes(), settings.MaxFileBytes())
	}
}
