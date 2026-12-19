package config

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/apimgr/airports/src/common/secret"
	"github.com/apimgr/airports/src/i2p"
	"github.com/apimgr/airports/src/scheduler"
	"github.com/apimgr/airports/src/tor"
)

// ApplicationConfig represents the complete server configuration
type ServerConfig struct {
	Server               ServerSettings `yaml:"server"`
	Web                  WebConfig      `yaml:"web"`
	Data                 DataConfig     `yaml:"data,omitempty"`
	CLI                  CLIConfig      `yaml:"cli,omitempty"`
	Output               OutputConfig   `yaml:"output,omitempty"`
	Launch               LaunchConfig   `yaml:"-"`
	Version              string         `yaml:"-"`
	CommitID             string         `yaml:"-"`
	BuildEpoch           string         `yaml:"-"`
	OfficialSite         string         `yaml:"-"`
	generatedSecretPaths []string
}

// ApplicationConfig is the full file-backed configuration and runtime config.
type ApplicationConfig = ServerConfig

// GeneratedSecretPaths returns the names of secrets generated during this
// load. Callers use the names to write config.secret_generated audit events;
// secret values are never returned.
func (cfg *ServerConfig) GeneratedSecretPaths() []string {
	if cfg == nil {
		return nil
	}
	return append([]string(nil), cfg.generatedSecretPaths...)
}

// DataConfig contains remote security data sources per AI.md PART 18.
type DataConfig struct {
	CVE   CVEConfig   `yaml:"cve"`
	Trivy TrivyConfig `yaml:"trivy"`
}

// CLIConfig controls the server-side binary download endpoint per AI.md PART 32.
type CLIConfig struct {
	BinaryDownload CLIBinaryDownloadConfig `yaml:"binary_download"`
}

type CLIBinaryDownloadConfig struct {
	// Dir defaults to {data_dir}/cli when empty.
	Dir         string `yaml:"dir,omitempty"`
	RequireAuth bool   `yaml:"require_auth"`
}

// OutputConfig controls terminal colors and emoji output. Nil booleans mean
// the setting is unspecified, allowing NO_COLOR and terminal detection.
type OutputConfig struct {
	Color *bool `yaml:"color,omitempty"`
	Emoji *bool `yaml:"emoji,omitempty"`
}

// ServerSettings contains the YAML-backed server settings.
type ServerSettings struct {
	SecretsUnreadable     bool   `yaml:"-"`
	OperatorTokenInvalid  bool   `yaml:"-"`
	ConfigConflict        bool   `yaml:"-"`
	ConfigMigrationFailed bool   `yaml:"-"`
	Port                  string `yaml:"port"`    // Single port (HTTP) or dual (8090,64453)
	FQDN                  string `yaml:"fqdn"`    // Fully qualified domain name
	Address               string `yaml:"address"` // Listen address
	Mode                  string `yaml:"mode"`    // Application mode: production or development
	// Debug settings are only activated by the independent debug flag.
	Debug      DebugConfig `yaml:"debug"`
	APIVersion string      `yaml:"api_version"` // API version prefix used in /api/{api_version}/ routes
	// Lang selects the output language or auto-detects the system locale.
	Lang string `yaml:"lang"`
	// BaseURL is the external URL path prefix, such as /myproject.
	BaseURL      string             `yaml:"baseurl"`
	URLDetection URLDetectionConfig `yaml:"url_detection"`
	// I18n contains the default language and supported locale codes.
	I18n           I18nConfig           `yaml:"i18n"`
	Update         UpdateConfig         `yaml:"update"`          // Update channel/auto-install/defer settings (PART 22)
	Healthz        HealthzConfig        `yaml:"healthz"`         // /server/healthz behavior
	Branding       BrandingConfig       `yaml:"branding"`        // Branding text
	SEO            SEOConfig            `yaml:"seo"`             // SEO metadata
	User           string               `yaml:"user"`            // System user (auto-detected if empty)
	Group          string               `yaml:"group"`           // System group (auto-detected if empty)
	PIDFile        bool                 `yaml:"pidfile"`         // Write a PID file
	Daemonize      bool                 `yaml:"daemonize"`       // Detach from terminal on start
	SSL            SSLConfig            `yaml:"ssl"`             // SSL/TLS configuration
	Scheduler      SchedulerConfig      `yaml:"scheduler"`       // Background task scheduling
	RateLimit      RateLimitConfig      `yaml:"rate_limit"`      // Rate limiting
	Database       DatabaseConfig       `yaml:"database"`        // Database connection
	CORS           CORSConfig           `yaml:"cors"`            // CORS settings
	TrustedProxies TrustedProxiesConfig `yaml:"trusted_proxies"` // Additional trusted proxy IPs/CIDRs (private ranges always trusted)
	// Limits configures HTTP request and connection limits (PART 12).
	Limits LimitsConfig `yaml:"limits"`
	// Restore sets backup archive expansion limits (PART 21).
	Restore RestoreConfig `yaml:"restore"`
	// Tokens controls owner token issuance and retention (PART 8).
	Tokens OwnerTokensConfig `yaml:"tokens"`
	// Compression controls response gzip settings (PART 12).
	Compression CompressionConfig `yaml:"compression"`
	Maintenance MaintenanceConfig `yaml:"maintenance"` // Self-healing maintenance mode
	GeoIP       GeoIPConfig       `yaml:"geoip"`       // GeoIP settings
	Metrics     MetricsConfig     `yaml:"metrics"`     // Metrics/observability
	Logging     LoggingConfig     `yaml:"logs"`        // Logging settings (server.logs.*)
	// Privacy contains cookie-consent and CCPA settings.
	Privacy PrivacyConfig `yaml:"privacy"`
	// Contact is the unified notification recipient tree defined in PART 12.
	Contact    ContactConfig     `yaml:"contact"`
	Pages      ServerPagesConfig `yaml:"pages"`
	Tracking   TrackingConfig    `yaml:"tracking"`
	Cache      CacheConfig       `yaml:"cache"`         // Cache backend (memory/valkey/redis)
	Security   SecurityConfig    `yaml:"security"`      // IP allowlist/blocklist management
	CVE        CVEConfig         `yaml:"cve,omitempty"` // Legacy alias; canonical key is data.cve
	Backup     BackupConfig      `yaml:"backup"`        // Backup encryption/retention settings
	Compliance ComplianceConfig  `yaml:"compliance"`    // Compliance-standard enforcement
	Tor        tor.TorConfig     `yaml:"tor"`           // Tor hidden service settings (PART 31)
	// I2P configures the optional eepsite.
	I2P           i2p.I2PConfig             `yaml:"i2p"`
	Notifications ServerNotificationsConfig `yaml:"notifications"` // WebUI toast + operator email settings (PART 17)
	CSRF          CSRFConfig                `yaml:"csrf"`          // Double-submit CSRF protection for browser forms (PART 16)
	Session       SessionConfig             `yaml:"session"`
	// Token is the global operator token (AI.md PART 8 "server.token"),
	// auto-generated on first run. It authorizes destructive operator-only
	// actions such as "--maintenance restore" when the process is neither
	// root nor facing an empty database (AI.md PART 21 "Restore
	// Authorization"). Never logged and never returned by any API surface.
	Token string `yaml:"token"`
}

// DebugConfig controls diagnostics available while the independent debug flag
// is enabled. Application mode alone never enables these features.
type DebugConfig struct {
	Pprof                bool   `yaml:"pprof"`
	LogQueries           bool   `yaml:"log_queries"`
	LogCache             bool   `yaml:"log_cache"`
	LogBodies            bool   `yaml:"log_bodies"`
	MaxBodyLogSize       string `yaml:"max_body_log_size"`
	BlockProfileRate     int    `yaml:"block_profile_rate"`
	MutexProfileFraction int    `yaml:"mutex_profile_fraction"`
	RuntimeEndpoints     bool   `yaml:"runtime_endpoints"`
}

// URLDetectionConfig controls trusted-proxy host learning and live URL refresh.
type URLDetectionConfig struct {
	Learning     bool   `yaml:"learning"`
	MinSamples   int    `yaml:"min_samples"`
	SampleWindow string `yaml:"sample_window"`
	LogChanges   bool   `yaml:"log_changes"`
	LiveReload   bool   `yaml:"live_reload"`
}

// LimitsConfig sets HTTP request-body and connection timeout limits.
type LimitsConfig struct {
	MaxBodySize       string       `yaml:"max_body_size"`
	MaxActiveRequests *OptionalInt `yaml:"max_active_requests,omitempty"`
	ReadTimeout       string       `yaml:"read_timeout"`
	WriteTimeout      string       `yaml:"write_timeout"`
	IdleTimeout       string       `yaml:"idle_timeout"`
}

// OptionalInt retains malformed YAML scalar input so validation can warn and
// fall back to the documented default instead of rejecting the whole config.
type OptionalInt struct {
	Value int
	Raw   string
	Valid bool
}

func (v *OptionalInt) UnmarshalYAML(node *yaml.Node) error {
	v.Raw = node.Value
	parsed, err := strconv.Atoi(strings.TrimSpace(node.Value))
	if err != nil {
		v.Valid = false
		return nil
	}
	v.Value = parsed
	v.Valid = true
	return nil
}

// RestoreConfig limits backup expansion before any destination is modified.
type RestoreConfig struct {
	MaxArchiveSize  string `yaml:"max_archive_size"`
	MaxExpandedSize string `yaml:"max_expanded_size"`
	MaxFiles        int    `yaml:"max_files"`
	MaxFileSize     string `yaml:"max_file_size"`
	MaxRatio        int    `yaml:"max_ratio"`
}

func (c RestoreConfig) MaxArchiveBytes() int64 { return restoreConfigBytes(c.MaxArchiveSize, 1<<30) }

func (c RestoreConfig) MaxExpandedBytes() int64 { return restoreConfigBytes(c.MaxExpandedSize, 4<<30) }

func (c RestoreConfig) MaxFileBytes() int64 { return restoreConfigBytes(c.MaxFileSize, 512<<20) }

func restoreConfigBytes(value string, fallback int64) int64 {
	value = strings.TrimSpace(strings.ToUpper(value))
	units := []struct {
		unit   string
		factor int64
	}{{"GIB", 1 << 30}, {"GB", 1 << 30}, {"G", 1 << 30}, {"MIB", 1 << 20}, {"MB", 1 << 20}, {"M", 1 << 20}, {"KIB", 1 << 10}, {"KB", 1 << 10}, {"K", 1 << 10}, {"B", 1}}
	for _, suffix := range units {
		if strings.HasSuffix(value, suffix.unit) {
			number, err := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(value, suffix.unit)), 10, 64)
			if err != nil || number <= 0 || number > int64(^uint64(0)>>1)/suffix.factor {
				return fallback
			}
			return number * suffix.factor
		}
	}
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number <= 0 {
		return fallback
	}
	return number
}

// CompressionConfig controls gzip response compression.
type CompressionConfig struct {
	Enabled bool     `yaml:"enabled"`
	Level   int      `yaml:"level"`
	Types   []string `yaml:"types"`
}

var defaultCompressionTypes = []string{
	"text/html",
	"text/css",
	"text/javascript",
	"application/json",
	"application/xml",
}

// MaxBodyBytes parses max_body_size using byte units such as KB, MB, and GB.
func (c LimitsConfig) MaxBodyBytes() int64 {
	bytes, err := parseConfigByteSize(c.MaxBodySize)
	if err != nil {
		return 10 * 1024 * 1024
	}
	return bytes
}

// MaxActiveRequests returns the configured request concurrency or the
// documented CPU-scaled default when no valid override is present.
func (c LimitsConfig) ActiveRequestLimit() int {
	if c.MaxActiveRequests != nil && c.MaxActiveRequests.Valid && c.MaxActiveRequests.Value >= 1 && c.MaxActiveRequests.Value <= 65536 {
		return c.MaxActiveRequests.Value
	}
	return max(32, min(4096, runtime.NumCPU()*64))
}

func parseConfigByteSize(raw string) (int64, error) {
	value := strings.TrimSpace(strings.ToUpper(raw))
	unit := int64(1)
	for _, suffix := range []struct {
		name       string
		multiplier int64
	}{{"GIB", 1 << 30}, {"GB", 1 << 30}, {"G", 1 << 30}, {"MIB", 1 << 20}, {"MB", 1 << 20}, {"M", 1 << 20}, {"KIB", 1 << 10}, {"KB", 1 << 10}, {"K", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(value, suffix.name) {
			unit = suffix.multiplier
			value = strings.TrimSpace(strings.TrimSuffix(value, suffix.name))
			break
		}
	}
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number <= 0 || number > int64(^uint64(0)>>1)/unit {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}
	return number * unit, nil
}

func (c LimitsConfig) ReadTimeoutDuration() time.Duration {
	return parseLimitDuration(c.ReadTimeout, 30*time.Second)
}

func (c LimitsConfig) WriteTimeoutDuration() time.Duration {
	return parseLimitDuration(c.WriteTimeout, 30*time.Second)
}

func (c LimitsConfig) IdleTimeoutDuration() time.Duration {
	return parseLimitDuration(c.IdleTimeout, 120*time.Second)
}

func parseLimitDuration(value string, fallback time.Duration) time.Duration {
	duration, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || duration <= 0 {
		return fallback
	}
	return duration
}

// CSRFConfig controls the stateless double-submit CSRF protection applied to
// mutating browser form POSTs per AI.md PART 16 "CSRF Protection". API/CLI
// requests carrying a Bearer/API-Token Authorization header are never
// subject to this check (they can't be forged by a third-party page the way
// a cookie-backed browser session can).
type CSRFConfig struct {
	Enabled     bool     `yaml:"enabled"`      // Validate CSRF token on mutating (POST/PUT/PATCH/DELETE) browser requests
	TokenLength int      `yaml:"token_length"` // Random token size in bytes before hex-encoding
	CookieName  string   `yaml:"cookie_name"`  // Double-submit cookie name
	HeaderName  string   `yaml:"header_name"`  // Header name clients may submit the token in
	Secure      string   `yaml:"secure"`       // auto, true, or false — cookie Secure attribute
	ExemptPaths []string `yaml:"exempt_paths"` // Glob patterns bypassing CSRF validation (e.g. JSON API endpoints)
}

// SessionConfig defines defaults for cookies issued by browser-session
// features. A zero max_age creates a browser-session cookie.
type SessionConfig struct {
	CookieName string `yaml:"cookie_name"`
	MaxAge     string `yaml:"max_age"`
	Secure     string `yaml:"secure"`
	HTTPOnly   bool   `yaml:"http_only"`
	SameSite   string `yaml:"same_site"`
}

// OwnerTokensConfig controls linked token limits and owner-token cookies.
type OwnerTokensConfig struct {
	MaxLinked     int    `yaml:"max_linked"`
	CookieMaxAge  string `yaml:"cookie_max_age"`
	IdlePurgeDays int    `yaml:"idle_purge_days"`
}

// ServerNotificationsConfig contains WebUI toast (visitor-facing, client
// side only) and operator email settings per AI.md PART 17 "EMAIL &
// NOTIFICATIONS". This is distinct from Web.UI.Notifications, which
// controls the server-rendered site announcement banner (yaml path
// web.ui.notifications) - the two never collide.
type ServerNotificationsConfig struct {
	WebUI         NotifyWebUIConfig   `yaml:"webui"` // Toast position/duration
	Email         NotifyEmailConfig   `yaml:"email"` // Operator email notifications
	DiskLow       DiskLowConfig       `yaml:"disk_low"`
	DatabaseError DatabaseErrorConfig `yaml:"database_error"`
}

// DiskLowConfig controls per-volume low-disk warnings and repeat cadence.
type DiskLowConfig struct {
	Enabled          bool   `yaml:"enabled"`
	ThresholdPercent int    `yaml:"threshold_percent"`
	Repeat           string `yaml:"repeat"`
}

// DatabaseErrorConfig controls failed-probe thresholds and repeat notification cadence.
type DatabaseErrorConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Failures int    `yaml:"failures"`
	Repeat   string `yaml:"repeat"`
}

// NotifyWebUIConfig controls the public WebUI toast notification corner and
// auto-dismiss duration per AI.md PART 17 "Sane Defaults".
type NotifyWebUIConfig struct {
	// Position is top-right, top-left, bottom-right or bottom-left.
	Position string `yaml:"position"`
	// Duration is the success/info lifetime in seconds; 0 means manual dismiss.
	Duration int `yaml:"duration"`
	// WarningDuration is the warning lifetime in seconds; 0 means manual dismiss.
	WarningDuration int `yaml:"warning_duration"`
}

// NotifyEmailConfig controls operator email delivery per AI.md PART 17
// "SMTP Configuration". Enabled is auto-managed by the server based on
// SMTP availability (autodetect success or startup connection test) - it
// is not a manual operator toggle, but the field is still yaml-persisted
// so the hand-rolled generateConfigYAML round-trips it across restarts.
type NotifyEmailConfig struct {
	Enabled bool             `yaml:"enabled"`
	SMTP    NotifySMTPConfig `yaml:"smtp"`
	From    NotifyFromConfig `yaml:"from"`
	ReplyTo string           `yaml:"reply_to"` // Reply-To address; omitted from templates if empty
	// Events maps template name to whether an email is sent for that event,
	// per AI.md PART 17 "Configuration". Absent key defaults to true.
	Events map[string]bool `yaml:"events"`
}

// NotifySMTPConfig holds SMTP connection settings, overridable via SMTP_*
// env vars per AI.md PART 17 "Environment Variable Priority".
type NotifySMTPConfig struct {
	Host     string `yaml:"host"`     // Empty = autodetect on startup
	Port     int    `yaml:"port"`     // Default 587
	Username string `yaml:"username"` // Optional SMTP auth username
	Password string `yaml:"password"` // Optional SMTP auth password, never exposed via GetSanitizedApplicationConfig()
	TLS      string `yaml:"tls"`      // auto, starttls, tls, none
}

// NotifyFromConfig holds the notification sender identity.
type NotifyFromConfig struct {
	Name  string `yaml:"name"`  // Default: app title
	Email string `yaml:"email"` // Default: no-reply@{fqdn}
}

// notificationEventOrder is the fixed key order used when rendering
// server.notifications.email.events to YAML, since Go map iteration order
// is non-deterministic. Matches AI.md PART 17 "Configuration".
var notificationEventOrder = []string{
	"startup",
	"shutdown",
	"backup_complete",
	"backup_failed",
	"ssl_expiring",
	"ssl_renewed",
	"ssl_renewal_failed",
	"security_alert",
	"security_report_received",
	"security_report_acknowledgment",
	"security_report_status",
	"scheduler_error",
	"update_available",
	"update_installed",
	"update_failed",
	"update_staged",
	"disk_low",
}

// SecurityConfig contains IP Block Management settings per AI.md PART 11
// "IP Block Management". Allowlist entries always bypass blocklist/rate
// limit/GeoIP/auto-block (never CSRF/path-security/TLS); BlockedIPs are
// permanent, config-file-only blocks released only by editing the config.
type SecurityConfig struct {
	Allowlist            []AllowlistEntry      `yaml:"allowlist"`      // Trusted IPs/CIDRs, bypass blocklist/rate-limit/GeoIP/auto-block
	BlockedIPs           []BlockedIPEntry      `yaml:"blocked_ips"`    // Permanent config-file blocks
	EncryptionKey        string                `yaml:"encryption_key"` // AES-256-GCM key for at-rest sensitive data (DNS-01 provider credentials, backups); never exposed via GetSanitizedApplicationConfig()
	EncryptionKeyVersion int                   `yaml:"encryption_key_version,omitempty"`
	Reports              SecurityReportsConfig `yaml:"reports"`
	AbuseDetection       AbuseDetectionConfig  `yaml:"abuse_detection"` // Request-flood auto-block + auto-alert (PART 11 "Abuse Detection")
	Blocklists           BlocklistsConfig      `yaml:"blocklists"`
}

type BlocklistsConfig struct {
	Enabled       bool                    `yaml:"enabled"`
	AutoUpdate    bool                    `yaml:"auto_update"`
	Action        string                  `yaml:"action"`
	RejectMessage string                  `yaml:"reject_message,omitempty"`
	LogBlocked    bool                    `yaml:"log_blocked"`
	ExtraSources  []BlocklistSourceConfig `yaml:"extra_sources"`
}

type BlocklistSourceConfig struct {
	ID      string `yaml:"id"`
	Type    string `yaml:"type"`
	URL     string `yaml:"url"`
	Format  string `yaml:"format"`
	Enabled bool   `yaml:"enabled"`
}

func (source *BlocklistSourceConfig) UnmarshalYAML(node *yaml.Node) error {
	type sourceFields BlocklistSourceConfig
	parsed := sourceFields{Enabled: true, Format: "auto"}
	if err := node.Decode(&parsed); err != nil {
		return err
	}
	*source = BlocklistSourceConfig(parsed)
	return nil
}

// SecurityReportsConfig controls security-report retention per AI.md PART 11.
type SecurityReportsConfig struct {
	RetentionDays int `yaml:"retention_days"`
}

// AbuseDetectionConfig controls the built-in abuse-detection auto-block/
// auto-alert behavior per AI.md PART 11 "Abuse Detection". All-enabled by
// default; auto-blocking always respects server.security.allowlist (never
// auto-blocks a trusted IP).
type AbuseDetectionConfig struct {
	RequestFlood RequestFloodConfig `yaml:"request_flood"` // Request-flood detection thresholds
	AutoBlockIP  bool               `yaml:"auto_block_ip"` // Automatically add a temporary block for offending IPs
	AutoAlert    bool               `yaml:"auto_alert"`    // Automatically send a security_alert notification
}

// RequestFloodConfig controls the "10x rate limit in short burst from same
// IP" detection trigger (Medium severity, Block IP + alert via email) per
// AI.md PART 11 "Abuse Detection" table.
type RequestFloodConfig struct {
	Multiplier    int    `yaml:"multiplier"`     // Rate-limit rejections (within the window) that trigger auto-block
	BlockDuration string `yaml:"block_duration"` // Auto-block duration (Go duration string)
}

// CVEConfig contains NVD CVE 2.0 API feed settings for the scheduled
// cve_update task per AI.md PART 18/19.
type CVEConfig struct {
	APIKey string `yaml:"api_key"` // Optional NVD API key (raises rate limit from 5/30s to 50/30s)
}

type TrivyConfig struct {
	Enabled bool   `yaml:"enabled"`
	Source  string `yaml:"source"`
}

// BackupConfig contains backup encryption and retention settings per AI.md
// PART 21 "Backup Encryption" / "Backup Retention".
type BackupConfig struct {
	// EncryptionPassword, when non-empty, AES-256-GCM-encrypts backups (key
	// derived via Argon2id). Required when any compliance standard is enabled.
	// Never exposed via GetSanitizedApplicationConfig() or logs.
	EncryptionPassword string          `yaml:"encryption_password"`
	Retention          BackupRetention `yaml:"retention"` // Retention limits
}

// BackupRetention controls how many backups of each cadence are kept, plus
// an optional hard size cap, per AI.md PART 21 "Backup Retention".
type BackupRetention struct {
	MaxBackups   int    `yaml:"max_backups"`    // 1-365: daily full backups to keep
	KeepWeekly   int    `yaml:"keep_weekly"`    // 0-52: Sunday backups (0 = disabled)
	KeepMonthly  int    `yaml:"keep_monthly"`   // 0-12: 1st-of-month backups (0 = disabled)
	KeepYearly   int    `yaml:"keep_yearly"`    // 0-10: January 1st backups (0 = disabled)
	MaxTotalSize string `yaml:"max_total_size"` // Percent ("10%") or absolute ("50G") hard cap; "0" = disabled
}

// ComplianceConfig controls compliance-standard enforcement per AI.md
// PART 11 "Compliance" / PART 21 "Compliance Mode Enforcement". When
// Any enabled standard activates compliance mode; backups require
// server.backup.encryption_password.
type ComplianceConfig struct {
	GDPR     bool `yaml:"gdpr"`
	CCPA     bool `yaml:"ccpa"`
	HIPAA    bool `yaml:"hipaa"`
	SOC2     bool `yaml:"soc2"`
	PCIDSS   bool `yaml:"pci_dss"`
	ISO27001 bool `yaml:"iso27001"`
	FedRAMP  bool `yaml:"fedramp"`
	LGPD     bool `yaml:"lgpd"`
	PIPEDA   bool `yaml:"pipeda"`
	APPI     bool `yaml:"appi"`
	PDPA     bool `yaml:"pdpa"`
	// GDPRAllowedRegions records operator-selected data residency regions.
	GDPRAllowedRegions []string `yaml:"gdpr_allowed_regions"`
	// FedRAMPImpactLevel is Low, Moderate, or High when FedRAMP is enabled.
	FedRAMPImpactLevel string `yaml:"fedramp_impact_level"`
}

func (c ComplianceConfig) IsEnabled() bool {
	return c.GDPR || c.CCPA || c.HIPAA || c.SOC2 || c.PCIDSS || c.ISO27001 || c.FedRAMP || c.LGPD || c.PIPEDA || c.APPI || c.PDPA
}

// CacheConfig contains cache backend settings per AI.md PART 12 "Cache
// Configuration" — memory is the default; valkey/redis are opt-in for
// production. When URL is set it takes precedence over the discrete
// host/port/username/password/db fields.
type CacheConfig struct {
	Type          string `yaml:"type"`            // none, memory (default), valkey, redis
	URL           string `yaml:"url"`             // Connection URL, takes precedence over host/port fields
	Host          string `yaml:"host"`            // Cache host (used when URL is empty)
	Port          int    `yaml:"port"`            // Cache port (used when URL is empty)
	Username      string `yaml:"username"`        // Cache auth username (ACL, Redis 6+)
	Password      string `yaml:"password"`        // Cache auth password
	DB            int    `yaml:"db"`              // Cache logical DB index
	TLS           bool   `yaml:"tls"`             // Enable TLS for the connection
	TLSSkipVerify bool   `yaml:"tls_skip_verify"` // Skip TLS certificate verification
	TLSCA         string `yaml:"tls_ca"`
	TLSCert       string `yaml:"tls_cert"`
	TLSKey        string `yaml:"tls_key"`
	PoolSize      int    `yaml:"pool_size"` // Connection pool size
	MinIdle       int    `yaml:"min_idle"`  // Minimum idle connections
	Timeout       string `yaml:"timeout"`   // Connection/operation timeout (Go duration string)
	Prefix        string `yaml:"prefix"`    // Key prefix, defaults to "{project_name}:"
	TTL           string `yaml:"ttl"`       // Default entry TTL (Go duration string)
}

// HealthzConfig contains /server/healthz behavior settings
type HealthzConfig struct {
	Root HealthzRootConfig `yaml:"root"` // Optional /healthz root-alias behavior
}

// HealthzRootConfig controls the optional /healthz compatibility alias
type HealthzRootConfig struct {
	Enabled bool `yaml:"enabled"` // Mount /healthz to the same handler as /server/healthz
}

// I18nConfig controls the default and supported interface languages.
type I18nConfig struct {
	DefaultLanguage string   `yaml:"default_language"`
	Supported       []string `yaml:"available_languages"`
}

// BrandingConfig contains project branding text
type BrandingConfig struct {
	Title       string                     `yaml:"title"`       // Displayed project title
	Tagline     string                     `yaml:"tagline"`     // Short tagline
	Description string                     `yaml:"description"` // Longer description
	Favicon     string                     `yaml:"favicon"`
	Logo        string                     `yaml:"logo"`
	Content     map[string]BrandingContent `yaml:"content"`
}

// BrandingContent is an operator-managed public page extension.
type BrandingContent struct {
	Format string      `yaml:"format"`
	Body   interface{} `yaml:"body"`
}

// SEOConfig contains SEO metadata
type SEOConfig struct {
	Keywords       []string              `yaml:"keywords"`
	Author         string                `yaml:"author"`
	OGImage        string                `yaml:"og_image"`
	TwitterHandle  string                `yaml:"twitter_handle"`
	TitleSeparator string                `yaml:"title_separator"`
	MetaTags       map[string]string     `yaml:"meta_tags"`
	Canonical      string                `yaml:"canonical"`
	NoIndex        bool                  `yaml:"noindex"`
	OpenGraph      SEOOpenGraphConfig    `yaml:"opengraph"`
	Twitter        SEOTwitterConfig      `yaml:"twitter"`
	Verification   SEOVerificationConfig `yaml:"verification"`
	Sitemap        SEOSitemapConfig      `yaml:"sitemap"`
	Feed           SEOFeedConfig         `yaml:"feed"`
}

type SEOOpenGraphConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Type     string `yaml:"type"`
	SiteName string `yaml:"site_name"`
}

type SEOTwitterConfig struct {
	Enabled bool   `yaml:"enabled"`
	Card    string `yaml:"card"`
	Creator string `yaml:"creator"`
}

type SEOSitemapConfig struct {
	MaxURLs       int  `yaml:"max_urls"`
	IncludeImages bool `yaml:"include_images"`
}

type SEOFeedConfig struct {
	MaxItems int    `yaml:"max_items"`
	Title    string `yaml:"title"`
}

type SEOVerificationConfig struct {
	Google    string             `yaml:"google"`
	Bing      string             `yaml:"bing"`
	Yandex    string             `yaml:"yandex"`
	Baidu     string             `yaml:"baidu"`
	Pinterest string             `yaml:"pinterest"`
	Facebook  string             `yaml:"facebook"`
	Custom    []SEOCustomMetaTag `yaml:"custom"`
}

type SEOCustomMetaTag struct {
	Name     string `yaml:"name"`
	Property string `yaml:"property"`
	Content  string `yaml:"content"`
}

// SSLConfig contains SSL/TLS settings
type SSLConfig struct {
	Enabled     bool              `yaml:"enabled"`     // Enable SSL
	Cert        string            `yaml:"cert"`        // Manual certificate override path
	Key         string            `yaml:"key"`         // Manual key override path
	MinVersion  string            `yaml:"min_version"` // TLS1.2 or TLS1.3
	LetsEncrypt LetsEncryptConfig `yaml:"letsencrypt"` // Let's Encrypt configuration
	// LastExpiryWarningDays is the smallest expiry-countdown threshold
	// (30/14/7/3/1) already warned about for the current certificate, so
	// the daily ssl_renewal task's expiry check fires each threshold's
	// log/email once rather than every day inside the window (PART 17
	// "Sent 7, 3, 1 days before expiry"). Reset to 0 once a renewal
	// succeeds and a fresh expiry date is in effect.
	LastExpiryWarningDays int `yaml:"last_expiry_warning_days,omitempty"`
}

// LetsEncryptConfig contains Let's Encrypt settings. DNS-01 provider
// selection is fully dynamic per AI.md PART 15 "DNS-01 Provider
// Configuration" / api-rules.md "NEVER let a project's DNS-01 provider
// list be limited" — DNSProvider accepts ANY lego-supported provider name
// (https://go-acme.github.io/lego/dns/), and DNSCredentials holds that
// provider's arbitrary field set (lego env var name -> value), never a
// fixed struct of named fields.
type LetsEncryptConfig struct {
	Enabled   bool   `yaml:"enabled"`   // Enable Let's Encrypt
	Email     string `yaml:"email"`     // Contact email
	Challenge string `yaml:"challenge"` // Challenge type: dns-01, tls-alpn-01, http-01
	Staging   bool   `yaml:"staging"`   // Use Let's Encrypt staging server for testing
	// DNSProvider is any lego-supported provider name (e.g. "cloudflare",
	// "route53", "digitalocean", "rfc2136", ...) — never a fixed enum.
	DNSProvider string `yaml:"dns_provider"`
	// DNSCredentials is a flat map of lego environment variable names to
	// enc:v1 encrypted values in secrets.yml. Plaintext YAML values are an
	// input form and are moved to secrets.yml during startup.
	DNSCredentials map[string]string `yaml:"dns_credentials,omitempty"`
}

// SchedulerConfig contains built-in scheduler settings — never external cron
type SchedulerConfig struct {
	Enabled       bool           `yaml:"enabled"`         // Enable the scheduler
	Timezone      string         `yaml:"timezone"`        // IANA timezone for schedule evaluation
	CatchUpWindow string         `yaml:"catch_up_window"` // Missed-task catch-up window (Go duration string)
	Tasks         SchedulerTasks `yaml:"tasks"`           // Built-in scheduled tasks
}

// SchedulerTasks contains every built-in scheduled task's configuration,
// per AI.md PART 18 "Built-in Tasks (Required)".
type SchedulerTasks struct {
	SSLRenewal        SSLRenewalConfig `yaml:"ssl_renewal"`
	GeoIPUpdate       TaskConfig       `yaml:"geoip_update"`
	PublicIPRefresh   TaskConfig       `yaml:"public_ip_refresh"`
	BlocklistUpdate   TaskConfig       `yaml:"blocklist_update"`
	CVEUpdate         TaskConfig       `yaml:"cve_update"`
	UpdateCheck       TaskConfig       `yaml:"update_check"`
	DiskCheck         TaskConfig       `yaml:"disk_check"`
	DatabaseCheck     TaskConfig       `yaml:"database_check"`
	TokenCleanup      TaskConfig       `yaml:"token_cleanup"`
	LogRotation       TaskConfig       `yaml:"log_rotation"`
	Backup            BackupTaskConfig `yaml:"backup_daily"`
	BackupHourly      TaskConfig       `yaml:"backup_hourly"`
	HealthCheck       TaskConfig       `yaml:"healthcheck_self"`
	TorHealth         TaskConfig       `yaml:"tor_health"`
	CookieKeyRotation TaskConfig       `yaml:"cookie_key_rotation"`
	KeyserverRetry    TaskConfig       `yaml:"keyserver_retry"`
	SecurityCleanup   TaskConfig       `yaml:"security_cleanup"`
	IPBlockCleanup    TaskConfig       `yaml:"ip_block_cleanup"`
	HealthProbe       TaskConfig       `yaml:"health_probe"`
	I2PHealth         TaskConfig       `yaml:"i2p_health"`
}

// TaskConfig is the common shape shared by most scheduled tasks
type TaskConfig struct {
	Enabled     bool   `yaml:"enabled"`
	Schedule    string `yaml:"schedule"`
	RetryOnFail bool   `yaml:"retry_on_fail"`
	RetryDelay  string `yaml:"retry_delay"`
	Timeout     string `yaml:"timeout"`
}

// BackupTaskConfig is the scheduled backup task's configuration
type BackupTaskConfig struct {
	Enabled     bool   `yaml:"enabled"`
	Schedule    string `yaml:"schedule"`
	RetryOnFail bool   `yaml:"retry_on_fail"`
	RetryDelay  string `yaml:"retry_delay"`
	Timeout     string `yaml:"timeout"`
}

// SSLRenewalConfig is the scheduled SSL renewal task's configuration
type SSLRenewalConfig struct {
	Enabled     bool   `yaml:"enabled"`
	Schedule    string `yaml:"schedule"`
	RetryOnFail bool   `yaml:"retry_on_fail"`
	RetryDelay  string `yaml:"retry_delay"`
	Timeout     string `yaml:"timeout"`
}

// RateLimitConfig contains rate limiting settings
type RateLimitConfig struct {
	Read         RateLimitBucket `yaml:"read"`
	Write        RateLimitBucket `yaml:"write"`
	Health       RateLimitBucket `yaml:"health"`
	Strict       RateLimitBucket `yaml:"strict"`
	AuthFailures RateLimitBucket `yaml:"auth_failures"`
	GlobalBurst  int             `yaml:"global_burst"`
}

// RateLimitBucket is a single requests-per-window rate limit rule
type RateLimitBucket struct {
	Requests int `yaml:"requests"` // Requests allowed per window
	Window   int `yaml:"window"`   // Window length in seconds
}

// DatabaseConfig contains database connection settings
type DatabaseConfig struct {
	Driver string             `yaml:"driver"`          // sqlite or libsql
	URL    string             `yaml:"url"`             // Connection URL (auto-created path for sqlite)
	Token  string             `yaml:"token,omitempty"` // libsql authentication token; stored in secrets.yml
	Pool   DatabasePoolConfig `yaml:"pool"`            // Connection pool tuning (AI.md PART 10 "Connection Pooling")
	// Cache configures the always-on local SQLite mirror for remote libSQL.
	Cache DatabaseCacheConfig `yaml:"cache"`
}

// DatabaseCacheConfig controls the local SQLite mirror for remote libSQL.
type DatabaseCacheConfig struct {
	Path         string `yaml:"path,omitempty"`
	SyncInterval string `yaml:"sync_interval,omitempty"`
	MaxAge       string `yaml:"max_age,omitempty"`
}

// DatabasePoolConfig contains connection pool tuning settings (AI.md PART 10
// "Pool Configuration"). SQLite is single-writer, so the shipped defaults
// stay small (4/4) regardless of the guideline table's libsql-oriented
// numbers.
type DatabasePoolConfig struct {
	MaxOpen     int    `yaml:"max_open"`      // Max open connections
	MaxIdle     int    `yaml:"max_idle"`      // Max idle connections
	MaxLifetime string `yaml:"max_lifetime"`  // Max connection lifetime (e.g. "5m")
	MaxIdleTime string `yaml:"max_idle_time"` // Max idle time before close (e.g. "1m")
}

// CORSConfig contains CORS settings
type CORSConfig struct {
	AllowedOrigins []string `yaml:"allowed_origins"`
}

// MaintenanceConfig contains self-healing maintenance mode settings
type MaintenanceConfig struct {
	SelfHealing SelfHealingConfig `yaml:"self_healing"`
	Cleanup     CleanupConfig     `yaml:"cleanup"`
	Notify      MaintenanceNotify `yaml:"notify"`
}

// SelfHealingConfig controls maintenance-mode self-healing retries
type SelfHealingConfig struct {
	RetryInterval string `yaml:"retry_interval"`
	MaxAttempts   int    `yaml:"max_attempts"` // 0 = unlimited
}

// CleanupConfig controls maintenance-mode auto-cleanup thresholds
type CleanupConfig struct {
	DiskThreshold    int `yaml:"disk_threshold"`
	LogRetentionDays int `yaml:"log_retention_days"`
	BackupKeepCount  int `yaml:"backup_keep_count"`
}

// MaintenanceNotify controls maintenance mode enter/exit notifications
type MaintenanceNotify struct {
	OnEnter bool `yaml:"on_enter"`
	OnExit  bool `yaml:"on_exit"`
}

// GeoIPConfig contains GeoIP settings
type GeoIPConfig struct {
	AllowCountries  []string `yaml:"allow_countries"` // Allowed countries (empty = all)
	DenyCountries   []string `yaml:"deny_countries"`  // Denied countries
	UnknownBehavior string   `yaml:"unknown_behavior"`
	TorBehavior     string   `yaml:"tor_behavior"`
	// Presets holds named, operator-authored country lists for reuse across
	// allow_countries/deny_countries, per AI.md PART 19 "Country Blocking
	// Presets". Ships empty; a preset is never auto-applied.
	Presets             map[string][]string `yaml:"presets"`
	ContentRestrictions map[string][]string `yaml:"content_restrictions"`
}

// MetricsConfig contains metrics settings
type MetricsConfig struct {
	// Enabled controls the metrics endpoint.
	Enabled bool `yaml:"enabled"`
	// IncludeSystem controls system metrics collection.
	IncludeSystem        bool               `yaml:"include_system"`
	AllowUnauthenticated bool               `yaml:"allow_unauthenticated"`
	Prometheus           MetricsTokenConfig `yaml:"prometheus"`
	Grafana              MetricsTokenConfig `yaml:"grafana"`
	Root                 MetricsRootConfig  `yaml:"root"`
	IncludeRuntime       bool               `yaml:"include_runtime"`
	Loki                 MetricsLokiConfig  `yaml:"loki"`
	// DurationBuckets overrides the histogram buckets (seconds) used for
	// *_http_request_duration_seconds per AI.md PART 20 "Configuration".
	DurationBuckets []float64 `yaml:"duration_buckets"`
	// SizeBuckets overrides the histogram buckets (bytes) used for
	// *_http_request_size_bytes / *_http_response_size_bytes per AI.md
	// PART 20 "Configuration".
	SizeBuckets []float64 `yaml:"size_buckets"`
}

type MetricsRootConfig struct {
	Enabled bool `yaml:"enabled"`
}

type MetricsLokiConfig struct {
	Enabled     bool                   `yaml:"enabled"`
	URL         string                 `yaml:"url"`
	Debug       bool                   `yaml:"debug"`
	Tenant      string                 `yaml:"tenant"`
	Username    string                 `yaml:"username"`
	Password    string                 `yaml:"password"`
	Environment string                 `yaml:"environment"`
	Token       MetricsLokiTokenConfig `yaml:"token"`
}

// LogSyslogConfig configures the optional RFC 5424 remote syslog sink.
type LogSyslogConfig struct {
	Enabled           bool           `yaml:"enabled"`
	ForwardDebug      bool           `yaml:"forward_debug"`
	Address           string         `yaml:"address"`
	Transport         string         `yaml:"transport"`
	AppName           string         `yaml:"app_name"`
	Facility          SyslogFacility `yaml:"facility"`
	TLSVerifyPeer     bool           `yaml:"tls_verify_peer"`
	TLSCAFile         string         `yaml:"tls_ca_file"`
	TLSClientCertFile string         `yaml:"tls_client_cert_file"`
	TLSClientKeyFile  string         `yaml:"tls_client_key_file"`
}

// SyslogFacility stores RFC 5424 facility numbers and accepts their standard names.
type SyslogFacility int

var syslogFacilityNames = map[string]SyslogFacility{
	"kern": 0, "user": 1, "mail": 2, "daemon": 3, "auth": 4, "syslog": 5,
	"lpr": 6, "news": 7, "uucp": 8, "cron": 9, "authpriv": 10, "ftp": 11,
	"local0": 16, "local1": 17, "local2": 18, "local3": 19,
	"local4": 20, "local5": 21, "local6": 22, "local7": 23,
}

func (facility *SyslogFacility) UnmarshalYAML(node *yaml.Node) error {
	value := strings.ToLower(strings.TrimSpace(node.Value))
	if named, ok := syslogFacilityNames[value]; ok {
		*facility = named
		return nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 0 || number > 23 {
		return fmt.Errorf("invalid syslog facility %q", node.Value)
	}
	*facility = SyslogFacility(number)
	return nil
}

func (facility SyslogFacility) MarshalYAML() (interface{}, error) {
	for name, number := range syslogFacilityNames {
		if facility == number {
			return name, nil
		}
	}
	return int(facility), nil
}

func (facility SyslogFacility) String() string {
	for name, number := range syslogFacilityNames {
		if facility == number {
			return name
		}
	}
	return strconv.Itoa(int(facility))
}

// MetricsTokenConfig stores one service's bearer token.
type MetricsTokenConfig struct {
	Token string `yaml:"token"`
}

// MetricsLokiTokenConfig stores independent push and pull tokens.
type MetricsLokiTokenConfig struct {
	Push string `yaml:"push"`
	Pull string `yaml:"pull"`
}

// LoggingConfig contains logging settings
type LoggingConfig struct {
	// Level is the global minimum log level: debug, info, warn or error.
	Level string `yaml:"level"`
	// Compress enables gzip compression for rotated files of every log kind.
	Compress bool            `yaml:"compress"`
	Syslog   LogSyslogConfig `yaml:"syslog"`
	Access   LogAccessConfig `yaml:"access"` // access.log
	Server   LogFileConfig   `yaml:"server"` // server.log
	Error    LogFileConfig   `yaml:"error"`  // error.log
	// App is app.log (or "{project_name}.log") — general application
	// events (info/warn). Per AI.md's "Log Files" table; the table is
	// the more complete source than the main config block example, which
	// omits it (an AI.md self-inconsistency).
	App LogFileConfig `yaml:"app"`
	// Auth is auth.log — authentication events (token issue/revoke,
	// failures). Same table-vs-block-example inconsistency in AI.md.
	Auth     LogFileConfig  `yaml:"auth"`
	Audit    LogAuditConfig `yaml:"audit"`    // audit.log
	Security LogFileConfig  `yaml:"security"` // security.log
	Debug    LogDebugConfig `yaml:"debug"`    // debug.log
}

// LogFileConfig is the shared shape of every entry under server.logs.* per
// AI.md PART 11 "Logging" § Configuration.
type LogFileConfig struct {
	Filename string `yaml:"filename"` // Log file name relative to the logs directory
	Format   string `yaml:"format"`   // Output format (varies per log type)
	Custom   string `yaml:"custom"`   // Custom format string, used when format == "custom"
	Rotate   string `yaml:"rotate"`   // Rotation policy, e.g. "weekly,50MB"
	Keep     string `yaml:"keep"`     // Retention policy, e.g. "none", "30d", "4", "forever"
}

// LogAccessConfig extends LogFileConfig with the access log's health-check
// suppression toggle.
type LogAccessConfig struct {
	LogFileConfig   `yaml:",inline"`
	LogHealthChecks bool `yaml:"log_health_checks"` // Log successful (2xx) health-check requests
}

// LogAuditConfig extends LogFileConfig with the audit log's enable/compress
// toggles.
type LogAuditConfig struct {
	LogFileConfig `yaml:",inline"`
	// Enabled controls whether the audit log is written.
	Enabled bool `yaml:"enabled"`
	// Compress optionally overrides the global log compression setting.
	Compress *bool `yaml:"compress,omitempty"`

	// Events toggles which audit event categories are logged.
	Events LogAuditEventsConfig `yaml:"events"`
}

func (config *LogAuditConfig) UnmarshalYAML(node *yaml.Node) error {
	normalized := cloneYAMLNode(node)
	if normalized != nil && normalized.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(normalized.Content); i += 2 {
			key, value := normalized.Content[i], normalized.Content[i+1]
			if key.Value == "compress" && value.Kind == yaml.ScalarNode && value.Tag == "!!str" && value.Value == "" {
				value.Tag = "!!null"
				value.Value = ""
			}
		}
	}
	type logAuditConfig LogAuditConfig
	var decoded logAuditConfig
	if err := normalized.Decode(&decoded); err != nil {
		return err
	}
	*config = LogAuditConfig(decoded)
	return nil
}

// LogAuditEventsConfig toggles which audit event categories are written,
// per AI.md "Audit Log Configuration" § events. All categories default to
// true.
type LogAuditEventsConfig struct {
	Configuration bool `yaml:"configuration"` // config.* events
	Security      bool `yaml:"security"`      // security.* events
	Backup        bool `yaml:"backup"`        // backup.* events
	Server        bool `yaml:"server"`        // server.*/scheduler.* events
}

// LogDebugConfig extends LogFileConfig with the debug log's enable toggle
// (debug.log is the only log type disabled by default).
type LogDebugConfig struct {
	LogFileConfig `yaml:",inline"`
	Enabled       bool `yaml:"enabled"` // Whether the debug log is written at all
}

// WebConfig contains frontend/web-facing settings
type WebConfig struct {
	Headers       WebHeadersConfig    `yaml:"headers"`
	UI            WebUIConfig         `yaml:"ui"`
	Robots        WebRobotsConfig     `yaml:"robots"`
	LLMS          WebLLMSConfig       `yaml:"llms"`
	Reports       WebReportsConfig    `yaml:"reports"`
	Security      WebSecurityConfig   `yaml:"security"`
	Announcements AnnouncementsConfig `yaml:"announcements"` // Site banner announcements (PART 16 "Site Banner")
	APIContact    string              `yaml:"api_contact"`
}

type WebHeadersConfig struct {
	HonorDNT                bool `yaml:"honor_dnt"`
	ServerTimingInDebugOnly bool `yaml:"server_timing_in_debug_only"`
}

// WebReportsConfig controls public browser-report intake limits.
type WebReportsConfig struct {
	RateLimitPerMinute  int `yaml:"rate_limit_per_minute"`
	RateLimitPerIPBurst int `yaml:"rate_limit_per_ip_burst"`
}

// WebLLMSConfig controls the generated AI-agent discovery document.
type WebLLMSConfig struct {
	Enabled          bool     `yaml:"enabled"`
	IncludeEndpoints bool     `yaml:"include_endpoints"`
	IncludeSchemas   bool     `yaml:"include_schemas"`
	CustomSections   []string `yaml:"custom_sections"`
}

// WebUIConfig contains web UI settings
type WebUIConfig struct {
	Theme         string              `yaml:"theme"` // dark, light, or auto
	Accent        string              `yaml:"accent"`
	Logo          string              `yaml:"logo"`          // Logo URL
	Favicon       string              `yaml:"favicon"`       // Favicon path
	Notifications NotificationsConfig `yaml:"notifications"` // Notification settings
}

// NotificationsConfig contains notification settings
type NotificationsConfig struct {
	Enabled bool `yaml:"enabled"` // Enable notifications
}

// AnnouncementsConfig contains the site-wide announcement banner settings
// per AI.md PART 16 "Site Banner" / "Announcements".
type AnnouncementsConfig struct {
	Enabled  bool                  `yaml:"enabled"`  // Turn announcements on/off
	Messages []AnnouncementMessage `yaml:"messages"` // List of announcement messages
}

// AnnouncementMessage is a single site banner announcement per AI.md PART 16
// "Announcement Structure".
type AnnouncementMessage struct {
	ID          string `yaml:"id"`          // Stable id; changing it resets everyone's dismissal
	Type        string `yaml:"type"`        // warning, info, error, success
	Title       string `yaml:"title"`       // Short title
	Message     string `yaml:"message"`     // Full message content
	Start       string `yaml:"start"`       // ISO 8601 UTC - when to start showing
	End         string `yaml:"end"`         // ISO 8601 UTC - when to stop showing
	Dismissible bool   `yaml:"dismissible"` // Allow visitors to dismiss
}

// WebRobotsConfig contains robots.txt settings
type WebRobotsConfig struct {
	Allow []string `yaml:"allow"` // Allowed paths
	Deny  []string `yaml:"deny"`  // Denied paths
}

// WebSecurityConfig contains security.txt / contact settings
type WebSecurityConfig struct {
	Admin      string   `yaml:"admin"`
	ReportURL  string   `yaml:"report_url"`
	Contact    string   `yaml:"contact"`
	Expires    string   `yaml:"expires"`
	Policy     string   `yaml:"policy"`
	Keyservers []string `yaml:"keyservers"`
}

// PrivacyConfig controls cookie-consent and CCPA behavior. Dynamic messaging
// switches on Data.Sold.
type PrivacyConfig struct {
	Data       DataPolicy       `yaml:"data"`
	Retention  RetentionPolicy  `yaml:"retention"`
	Consent    ConsentConfig    `yaml:"consent"`
	Cookies    CookieCategories `yaml:"cookies"`
	ThirdParty ThirdPartyConfig `yaml:"third_party"`
	Content    PrivacyContent   `yaml:"content"`
	// Contact retains legacy privacy.contact values for migration.
	Contact LegacyContactConfig `yaml:"contact,omitempty"`
}

// LegacyContactConfig retains the old privacy.contact shape for loading older
// config files; new configuration uses the canonical server.contact tree.
type LegacyContactConfig struct {
	General string `yaml:"general"`
	Abuse   string `yaml:"abuse"`
}

// DataPolicy controls CCPA "Do Not Sell" messaging.
type DataPolicy struct {
	Sold           bool               `yaml:"sold"`
	StoredOnServer bool               `yaml:"stored_on_server"`
	Sharing        []SharingCondition `yaml:"sharing"`
}

type SharingCondition struct {
	Condition string `yaml:"condition"`
	When      string `yaml:"when"`
	Data      string `yaml:"data"`
}

type RetentionPolicy struct {
	Period            string `yaml:"period"`
	ExportAvailable   bool   `yaml:"export_available"`
	DeletionAvailable bool   `yaml:"deletion_available"`
}

// ConsentConfig configures the cookie consent banner per AI.md PART 16.
type ConsentConfig struct {
	Message               string `yaml:"message"`         // Shown when Data.Sold = false
	MessageIfSold         string `yaml:"message_if_sold"` // Shown when Data.Sold = true
	ShowUntilAcknowledged bool   `yaml:"show_until_acknowledged"`
	Policy                struct {
		Text    string `yaml:"text"`
		URL     string `yaml:"url"`
		Version string `yaml:"version"`
	} `yaml:"policy"`
	Buttons struct {
		Decline string `yaml:"decline"`
		Accept  string `yaml:"accept"`
	} `yaml:"buttons"`
	Position        string `yaml:"position"` // "top" or "bottom"
	ShowPreferences bool   `yaml:"show_preferences"`
	PreferencesText string `yaml:"preferences_text"`
}

type CookieCategories struct {
	Essential   CookieCategory  `yaml:"essential"`
	Preferences CookieCategory  `yaml:"preferences"`
	Analytics   AnalyticsCookie `yaml:"analytics"`
}

type CookieCategory struct {
	Enabled     bool   `yaml:"enabled"`
	Description string `yaml:"description"`
}

type AnalyticsCookie struct {
	CookieCategory           `yaml:",inline"`
	DescriptionSuffixNotSold string `yaml:"description_suffix_not_sold"`
	DescriptionSuffixSold    string `yaml:"description_suffix_sold"`
}

type ThirdPartyConfig struct {
	Services []ThirdPartyService `yaml:"services"`
}

type ThirdPartyService struct {
	Name      string `yaml:"name"`
	Purpose   string `yaml:"purpose"`
	DataSent  string `yaml:"data_sent"`
	PolicyURL string `yaml:"policy_url"`
}

type PrivacyContent struct {
	DataCollection  string `yaml:"data_collection"`
	DataUsage       string `yaml:"data_usage"`
	DataUsageIfSold string `yaml:"data_usage_if_sold"`
	DataSecurity    string `yaml:"data_security"`
}

// TrackingConfig selects a supported analytics provider and its identifiers.
type TrackingConfig struct {
	Type string `yaml:"type"`
	ID   string `yaml:"id"`
	URL  string `yaml:"url"`
}

// GetConsentMessage returns MessageIfSold when Data.Sold is true, otherwise
// Message, per AI.md PART 16 "Dynamic Message Selection".
func (p *PrivacyConfig) GetConsentMessage() string {
	if p.Data.Sold {
		return p.Consent.MessageIfSold
	}
	return p.Consent.Message
}

func (p *PrivacyConfig) GetAnalyticsDescription() string {
	base := p.Cookies.Analytics.Description
	if p.Data.Sold {
		return base + " " + p.Cookies.Analytics.DescriptionSuffixSold
	}
	return base + " " + p.Cookies.Analytics.DescriptionSuffixNotSold
}

func (p *PrivacyConfig) GetDataUsageContent() string {
	if p.Data.Sold {
		return p.Content.DataUsageIfSold
	}
	return p.Content.DataUsage
}

func (p *PrivacyConfig) IsCCPAApplicable() bool {
	return p.Data.Sold
}

// ContactConfig is the unified destination tree for server notifications,
// security reports, abuse reports, and contact-form submissions per PART 12.
type ContactConfig struct {
	Admin    ContactRoleConfig `yaml:"admin"`
	Security ContactRoleConfig `yaml:"security"`
	Abuse    ContactRoleConfig `yaml:"abuse"`
	DPO      DPOContactConfig  `yaml:"dpo"`
	General  ContactRoleConfig `yaml:"general"`
}

// DPOContactConfig defines the public data protection officer contact.
type DPOContactConfig struct {
	Name  string `yaml:"name"`
	Email string `yaml:"email"`
}

// ContactRoleConfig contains one role's email and named webhook destinations.
type ContactRoleConfig struct {
	Email    string            `yaml:"email"`
	Webhooks map[string]string `yaml:"webhooks"`
}

// ServerPagesConfig contains configurable public-page behavior.
type ServerPagesConfig struct {
	Contact ContactPageConfig `yaml:"contact"`
	Help    HelpPagesConfig   `yaml:"help"`
}

type HelpPagesConfig struct {
	Content string `yaml:"content"`
	MCP     string `yaml:"mcp"`
}

// ContactPageConfig controls the public contact form per PART 16.
type ContactPageConfig struct {
	Enabled          bool                  `yaml:"enabled"`
	Captcha          string                `yaml:"captcha"`
	CaptchaSiteKey   string                `yaml:"captcha_site_key"`
	CaptchaSecretKey string                `yaml:"captcha_secret_key"`
	Antispam         ContactAntispamConfig `yaml:"antispam"`
	SuccessMessage   string                `yaml:"success_message"`
}

// ContactAntispamConfig controls the server-side contact-form protections
// described in AI.md PART 16 "Contact antispam".
type ContactAntispamConfig struct {
	Honeypot             bool     `yaml:"honeypot"`
	MinFillSeconds       int      `yaml:"min_fill_seconds"`
	MaxAgeSeconds        int      `yaml:"max_age_seconds"`
	PerIP                int      `yaml:"per_ip"`
	PerEmail             int      `yaml:"per_email"`
	Global               int      `yaml:"global"`
	Window               string   `yaml:"window"`
	MaxLinks             int      `yaml:"max_links"`
	RejectMarkup         bool     `yaml:"reject_markup"`
	BlockedWords         []string `yaml:"blocked_words"`
	BlockedEmailDomains  []string `yaml:"blocked_email_domains"`
	Strikes              int      `yaml:"strikes"`
	BanHours             int      `yaml:"ban_hours"`
	ReviewMinSeconds     int      `yaml:"review_min_seconds"`
	ReviewMaxSeconds     int      `yaml:"review_max_seconds"`
	DuplicateWindowHours int      `yaml:"duplicate_window_hours"`
}

// ResolveEmail returns the role's configured email using PART 12 fallback
// ordering. Admin has no fallback; its empty value is a configuration issue.
func (c ContactConfig) ResolveEmail(role string) string {
	switch role {
	case "admin":
		return strings.TrimSpace(c.Admin.Email)
	case "security":
		return firstContactEmail(c.Security.Email, c.Admin.Email)
	case "abuse":
		return firstContactEmail(c.Abuse.Email, c.General.Email, c.Admin.Email)
	case "dpo":
		return firstContactEmail(c.DPO.Email, c.General.Email)
	case "general":
		return firstContactEmail(c.General.Email, c.Admin.Email)
	default:
		return ""
	}
}

// ResolveWebhook returns the role's configured transport URL using PART 12
// fallback ordering.
func (c ContactConfig) ResolveWebhook(role, transport string) string {
	var candidates []string
	switch role {
	case "admin":
		candidates = []string{c.Admin.Webhooks[transport]}
	case "security":
		candidates = []string{c.Security.Webhooks[transport], c.Admin.Webhooks[transport]}
	case "abuse":
		candidates = []string{c.Abuse.Webhooks[transport], c.General.Webhooks[transport], c.Admin.Webhooks[transport]}
	case "general":
		candidates = []string{c.General.Webhooks[transport], c.Admin.Webhooks[transport]}
	}
	return firstContactEmail(candidates...)
}

// ResolveWebhookSigningSecret returns the signing secret that belongs to the
// effective URL selected by ResolveWebhook's role fallback order.
func (c ContactConfig) ResolveWebhookSigningSecret(role, transport string) string {
	roles := []*ContactRoleConfig{}
	switch role {
	case "admin":
		roles = []*ContactRoleConfig{&c.Admin}
	case "security":
		roles = []*ContactRoleConfig{&c.Security, &c.Admin}
	case "abuse":
		roles = []*ContactRoleConfig{&c.Abuse, &c.General, &c.Admin}
	case "general":
		roles = []*ContactRoleConfig{&c.General, &c.Admin}
	}
	for _, candidate := range roles {
		if strings.TrimSpace(candidate.Webhooks[transport]) != "" {
			return strings.TrimSpace(candidate.Webhooks[transport+"_secret"])
		}
	}
	return ""
}

func firstContactEmail(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// TrustedProxiesConfig lists additional IPs/CIDRs/DNS names trusted to set
// X-Forwarded-* headers, on top of the always-trusted private ranges
// (loopback, RFC1918, RFC4193, link-local) per AI.md PART 12 "Trusted Proxies".
type TrustedProxiesConfig struct {
	Additional []string `yaml:"additional"` // Additional IPs/CIDRs/DNS names to trust
}

// UpdateConfig controls the self-update channel, auto-install behavior, and
// defer window used by `--update`/`--maintenance update` and the scheduled
// `update_check` task per AI.md PART 22 "Update Configuration".
type UpdateConfig struct {
	// Release channel: stable, beta, or devel.
	Branch      string `yaml:"branch"`
	AutoInstall bool   `yaml:"auto_install"` // Auto-install updates found by update_check (default off)
	DeferDays   int    `yaml:"defer_days"`   // Days a release must age before update_check adopts it

	// LastNotifiedVersion is internal state (not operator-set) recording the
	// newest version update_check has already notified about, so the
	// WARN log + update_available email fire once per version, not on
	// every scheduler run, per PART 22 "Surfacing rules".
	LastNotifiedVersion string `yaml:"last_notified_version,omitempty"`
	// CLIMinVersion is the oldest client accepted; empty disables this minimum.
	CLIMinVersion string `yaml:"cli_min_version"`
}

var (
	current                     *ApplicationConfig
	mu                          sync.RWMutex
	configPath                  string
	configSources               = make(map[string]configValueSource)
	persistedConfig             *ApplicationConfig
	configConflict              bool
	configConflictWarningLogged bool
	configMigrationBackupNeeded bool
	configMigrationFailed       bool
	legacyDNSCredentialPaths    = make(map[string]map[string][]string)
	legacyAppSecretValues       = make(map[string]string)
	legacyAppSecretSources      = make(map[string][]legacyAppSecretSource)
	errInvalidSecretsFile       = errors.New("invalid secrets configuration")
	envReferencePattern         = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)
)

type configValueSource struct {
	file     string
	value    string
	yamlPath []string
}

func LoadApplicationConfig(path string) (*ApplicationConfig, error) {
	mu.Lock()
	defer mu.Unlock()
	previousConfigPath := configPath

	// Migrate .yaml to .yml if needed
	path = migrateYamlToYml(path)
	previousSources := cloneConfigSources(configSources)
	if previousConfigPath != path {
		previousSources = make(map[string]configValueSource)
	}
	configSources = make(map[string]configValueSource)
	persistedConfig = nil
	configConflict = false
	configConflictWarningLogged = false
	configMigrationFailed = false
	legacyDNSCredentialPaths = make(map[string]map[string][]string)
	legacyAppSecretValues = make(map[string]string)
	legacyAppSecretSources = make(map[string][]legacyAppSecretSource)
	configPath = path
	if err := secureConfigDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	dropInDir := configDropInDirectory(filepath.Dir(path))

	// Check if config file exists
	if _, err := os.Stat(path); os.IsNotExist(err) {
		// Create default config
		cfg := DefaultApplicationConfig()
		if err := loadConfigDropIns(cfg, dropInDir); err != nil {
			return nil, err
		}
		cfg.Server.ConfigConflict = configConflict
		applyInitOnlyEnvOverrides(cfg)
		applySMTPEnvOverrides(cfg)
		applyI2PEnvOverrides(cfg)
		secretsPath := filepath.Join(filepath.Dir(path), "secrets.yml")
		if _, err := loadSecrets(secretsPath, cfg); err != nil {
			log.Printf("ERROR: unable to load secrets file %s: %v", secretsPath, err)
			cfg.Server.SecretsUnreadable = true
			if err := clearSecretConfigValues(cfg); err != nil {
				return nil, fmt.Errorf("clear unavailable secrets: %w", err)
			}
			applyEnvironmentReferences(cfg)
			validateConfig(cfg)
			current = cfg
			pruneConfigValueSources(cfg)
			persistedConfig = cloneApplicationConfig(cfg)
			return cfg, nil
		}
		applyEnvironmentReferences(cfg)
		applyInitialConnectionEnvOverrides(cfg)
		cfg.Server.CVE = cfg.Data.CVE
		generated := make([]string, 0, 8)
		if changed, err := ensureEncryptionKey(cfg); err != nil {
			return nil, err
		} else if changed {
			generated = append(generated, "server.security.encryption_key")
		}
		if _, err := migrateLegacyEncryptedDNSCredentials(path, cfg); err != nil {
			log.Printf("ERROR: legacy DNS credential migration could not be completed: %v", err)
			configMigrationFailed = true
		}
		cfg.Server.ConfigMigrationFailed = configMigrationFailed
		if changed, err := ensureOperatorToken(cfg); err != nil {
			return nil, err
		} else if changed {
			generated = append(generated, "server.token")
		}
		metricsMissing := missingMetricsTokenPaths(cfg)
		if _, err := ensureMetricsTokens(cfg); err != nil {
			return nil, err
		}
		generated = append(generated, metricsMissing...)
		webhookSecrets, err := ensureWebhookSigningSecrets(cfg)
		if err != nil {
			return nil, err
		}
		generated = append(generated, webhookSecrets...)
		cfg.generatedSecretPaths = generated
		cfg.Server.OperatorTokenInvalid = cfg.Server.Token != "" && !validOperatorToken(cfg.Server.Token)
		validateConfig(cfg)
		secretPath := filepath.Join(filepath.Dir(path), "secrets.yml")
		secretSourceMigrations, err := prepareConfigSecretSourceMigrations(cfg)
		if err != nil {
			return nil, err
		}
		previousSecrets, err := os.ReadFile(secretPath)
		previousSecretsExisted := err == nil
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("cannot snapshot existing secrets before migration: %w", err)
		}
		persistedSecrets, err := saveInitialApplicationConfig(cfg, path)
		if err != nil {
			if rollbackErr := restoreConfigFileIfUnchanged(secretPath, persistedSecrets, previousSecrets, previousSecretsExisted); rollbackErr != nil {
				return nil, errors.Join(fmt.Errorf("failed to create default config: %w", err), fmt.Errorf("cannot roll back persisted secrets: %w", rollbackErr))
			}
			return nil, fmt.Errorf("failed to create default config: %w", err)
		}
		if err := applyConfigSecretSourceMigrations(secretSourceMigrations); err != nil {
			if rollbackErr := restoreConfigFileIfUnchanged(secretPath, persistedSecrets, previousSecrets, previousSecretsExisted); rollbackErr != nil {
				return nil, errors.Join(err, fmt.Errorf("cannot roll back persisted secrets: %w", rollbackErr))
			}
			return nil, err
		}
		current = cfg
		pruneConfigValueSources(cfg)
		persistedConfig = cloneApplicationConfig(cfg)
		return cfg, nil
	}

	// Read existing config
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}
	data = migrateLegacyConfigYAML(path, data)
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("failed to secure config file: %w", err)
	}
	previousConfig := current

	cfg := DefaultApplicationConfig()
	if err := applyConfigYAML(cfg, data, path); err != nil {
		log.Printf("Warning: ignoring invalid config file %s: %v", path, err)
		cfg = previousConfigOrDefaults(previousConfig)
		configSources = previousSources
	} else {
		recordConfigValueSources(data, path, cfg)
	}
	if err := loadConfigDropIns(cfg, dropInDir); err != nil {
		return nil, err
	}
	cfg.Server.ConfigConflict = configConflict
	legacyCVEKey := cfg.Server.CVE.APIKey
	if cfg.Data.CVE.APIKey == "" {
		cfg.Data.CVE.APIKey = legacyCVEKey
	}
	cfg.Server.CVE = cfg.Data.CVE
	fileSecrets := secretConfigValues(cfg)
	secretPath := filepath.Join(filepath.Dir(path), "secrets.yml")
	if _, err := loadSecrets(secretPath, cfg); err != nil {
		log.Printf("ERROR: unable to load secrets file %s: %v", secretPath, err)
		cfg.Server.SecretsUnreadable = true
		if previousConfig != nil {
			if err := overlaySecretConfigValues(cfg, previousConfig); err != nil {
				return nil, fmt.Errorf("preserve last good secrets: %w", err)
			}
		} else if err := clearSecretConfigValues(cfg); err != nil {
			return nil, fmt.Errorf("clear unavailable secrets: %w", err)
		}
	}
	applyEnvironmentReferences(cfg)
	cfg.Server.CVE = cfg.Data.CVE
	originalUpdateBranch := cfg.Server.Update.Branch

	applySMTPEnvOverrides(cfg)
	warnIgnoredConnectionEnvOverrides(cfg)
	loadedConfig := cloneApplicationConfig(cfg)
	validateConfig(cfg)
	if cfg.Server.SecretsUnreadable {
		cfg.Server.OperatorTokenInvalid = cfg.Server.Token != "" && !validOperatorToken(cfg.Server.Token)
		current = cfg
		persistedConfig = cloneApplicationConfig(cfg)
		return cfg, nil
	}

	needsPersist := len(fileSecrets) > 0
	configNeedsPersist := false
	secretsPersisted := false
	var previousSecrets []byte
	var persistedSecrets []byte
	previousSecretsExisted := false
	var secretSourceMigrations []configSecretSourceMigration
	generated := make([]string, 0, 8)
	if changed, err := ensureEncryptionKey(cfg); err != nil {
		return nil, err
	} else if changed {
		needsPersist = true
		generated = append(generated, "server.security.encryption_key")
	}
	legacyDNSCredentialsMigrated, err := migrateLegacyEncryptedDNSCredentials(path, cfg)
	if err != nil {
		log.Printf("ERROR: legacy DNS credential migration could not be completed: %v", err)
		configMigrationFailed = true
	} else if legacyDNSCredentialsMigrated {
		needsPersist = true
	}
	cfg.Server.ConfigMigrationFailed = configMigrationFailed
	if cfg.Server.Update.Branch != originalUpdateBranch {
		configNeedsPersist = true
	}
	if legacyCVEKey != "" {
		needsPersist = true
	}
	operatorTokenGenerated, err := ensureOperatorToken(cfg)
	if err != nil {
		return nil, err
	} else if operatorTokenGenerated {
		needsPersist = true
		generated = append(generated, "server.token")
	}
	metricsMissing := missingMetricsTokenPaths(cfg)
	if changed, err := ensureMetricsTokens(cfg); err != nil {
		return nil, err
	} else if changed {
		needsPersist = true
		generated = append(generated, metricsMissing...)
	}
	webhookSecrets, err := ensureWebhookSigningSecrets(cfg)
	if err != nil {
		return nil, err
	}
	if len(webhookSecrets) > 0 {
		needsPersist = true
		generated = append(generated, webhookSecrets...)
	}
	cfg.generatedSecretPaths = generated
	cfg.Server.OperatorTokenInvalid = cfg.Server.Token != "" && !validOperatorToken(cfg.Server.Token)
	if needsPersist {
		secretSourceMigrations, err = prepareConfigSecretSourceMigrations(cfg)
		if err != nil {
			return nil, err
		}
	}
	if needsPersist {
		previousSecrets, err = os.ReadFile(secretPath)
		if err == nil {
			previousSecretsExisted = true
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("cannot snapshot existing secrets before migration: %w", err)
		}
	}
	if needsPersist {
		if persistErr := saveSecrets(secretPath, cfg); persistErr != nil {
			if errors.Is(persistErr, errInvalidSecretsFile) {
				log.Printf("Warning: generated server secrets remain in memory because %s is invalid", secretPath)
			} else {
				return nil, fmt.Errorf("failed to persist generated server secrets: %w", persistErr)
			}
		} else {
			secretsPersisted = true
			persistedSecrets, err = os.ReadFile(secretPath)
			if err != nil {
				return nil, fmt.Errorf("cannot snapshot persisted secrets before migration: %w", err)
			}
		}
	}
	if secretsPersisted {
		if err := applyConfigSecretSourceMigrations(secretSourceMigrations); err != nil {
			if rollbackErr := restoreConfigFileIfUnchanged(secretPath, persistedSecrets, previousSecrets, previousSecretsExisted); rollbackErr != nil {
				return nil, errors.Join(err, fmt.Errorf("cannot roll back persisted secrets: %w", rollbackErr))
			}
			return nil, err
		}
	}
	if configNeedsPersist {
		if err := saveConfigChanges(loadedConfig, cfg, path); err != nil {
			return nil, fmt.Errorf("failed to persist normalized configuration: %w", err)
		}
	}
	current = cfg
	pruneConfigValueSources(cfg)
	persistedConfig = cloneApplicationConfig(cfg)
	return cfg, nil
}

func previousConfigOrDefaults(previous *ApplicationConfig) *ApplicationConfig {
	if previous == nil {
		return DefaultApplicationConfig()
	}
	data, err := yaml.Marshal(previous)
	if err != nil {
		return DefaultApplicationConfig()
	}
	copy := DefaultApplicationConfig()
	if err := yaml.Unmarshal(data, copy); err != nil {
		return DefaultApplicationConfig()
	}
	return copy
}

func validateYAMLDocument(data []byte) error {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return err
	}
	var visit func(*yaml.Node) error
	visit = func(node *yaml.Node) error {
		if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
			return fmt.Errorf("explicit null at line %d", node.Line)
		}
		if node.Kind == yaml.MappingNode {
			keys := make(map[string]int, len(node.Content)/2)
			for index := 0; index+1 < len(node.Content); index += 2 {
				key := node.Content[index]
				if key.Kind == yaml.ScalarNode {
					if first, exists := keys[key.Value]; exists {
						return fmt.Errorf("duplicate key %q at lines %d and %d", key.Value, first, key.Line)
					}
					keys[key.Value] = key.Line
				}
			}
		}
		for _, child := range node.Content {
			if err := visit(child); err != nil {
				return err
			}
		}
		return nil
	}
	return visit(&document)
}

type invalidYAMLValue struct {
	path []string
	line int
}

func applyConfigYAML(cfg *ApplicationConfig, data []byte, source string) error {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return err
	}
	if len(document.Content) > 0 {
		normalizeConfigNodeToRuntime(document.Content[0])
	}
	if len(document.Content) > 0 {
		normalizeBooleanConfigNodes(document.Content[0], reflect.TypeOf(*cfg), nil)
		if err := validateKnownConfigKeys(document.Content[0], reflect.TypeOf(*cfg), nil, make(map[*yaml.Node]bool), source); err != nil {
			return fmt.Errorf("%s: %w", source, err)
		}
	}
	invalid := make([]invalidYAMLValue, 0)
	var sanitize func(*yaml.Node, []string)
	sanitize = func(node *yaml.Node, parent []string) {
		if node.Kind == yaml.MappingNode {
			counts := make(map[string]int, len(node.Content)/2)
			for index := 0; index+1 < len(node.Content); index += 2 {
				if node.Content[index].Kind == yaml.ScalarNode {
					counts[node.Content[index].Value]++
				}
			}
			filtered := make([]*yaml.Node, 0, len(node.Content))
			for index := 0; index+1 < len(node.Content); index += 2 {
				key, value := node.Content[index], node.Content[index+1]
				if key.Kind != yaml.ScalarNode {
					filtered = append(filtered, key, value)
					continue
				}
				path := append(append([]string(nil), parent...), key.Value)
				if counts[key.Value] > 1 {
					if counts[key.Value] == 2 {
						invalid = append(invalid, invalidYAMLValue{path: path, line: key.Line})
					}
					continue
				}
				if value.Kind == yaml.ScalarNode && value.Tag == "!!null" {
					invalid = append(invalid, invalidYAMLValue{path: path, line: value.Line})
					continue
				}
				sanitize(value, path)
				filtered = append(filtered, key, value)
			}
			node.Content = filtered
			return
		}
		if node.Kind == yaml.SequenceNode {
			for _, child := range node.Content {
				if child.Kind == yaml.ScalarNode && child.Tag == "!!null" {
					invalid = append(invalid, invalidYAMLValue{path: parent, line: child.Line})
					continue
				}
				sanitize(child, parent)
			}
		}
	}
	if len(document.Content) > 0 {
		sanitize(document.Content[0], nil)
	}
	cleaned, err := yaml.Marshal(&document)
	if err != nil {
		return err
	}
	var incoming map[string]interface{}
	if err := yaml.Unmarshal(cleaned, &incoming); err != nil {
		return err
	}
	currentBytes, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	var currentMap map[string]interface{}
	if err := yaml.Unmarshal(currentBytes, &currentMap); err != nil {
		return err
	}
	merged := mergeConfigMaps(currentMap, incoming)
	for _, bad := range invalid {
		path := bad.path
		if value, exists := getConfigPath(currentMap, path...); exists {
			setConfigPath(merged, value, path...)
		} else {
			deleteConfigPath(merged, path...)
		}
		log.Printf("Warning: invalid config value file=%s line=%d key=%s; using lower-priority value", source, bad.line, strings.Join(path, "."))
	}
	for attempts := 0; attempts < 32; attempts++ {
		result, err := yaml.Marshal(merged)
		if err != nil {
			return err
		}
		candidate := previousConfigOrDefaults(cfg)
		if err := yaml.Unmarshal(result, candidate); err == nil {
			*cfg = *candidate
			return nil
		} else {
			var typeError *yaml.TypeError
			if !errors.As(err, &typeError) || len(typeError.Errors) == 0 {
				return err
			}
			line := yamlErrorLine(typeError.Errors[0])
			var resultDocument yaml.Node
			if parseErr := yaml.Unmarshal(result, &resultDocument); parseErr != nil {
				return err
			}
			path := yamlPathAtLine(resultDocument.Content, line, nil)
			if len(path) == 0 {
				return err
			}
			if value, exists := getConfigPath(currentMap, path...); exists {
				setConfigPath(merged, value, path...)
			} else {
				deleteConfigPath(merged, path...)
			}
			sourceLine := yamlPathLine(&document, path)
			if sourceLine == 0 {
				sourceLine = line
			}
			log.Printf("Warning: invalid config value file=%s line=%d key=%s; using lower-priority value", source, sourceLine, strings.Join(path, "."))
		}
	}
	return fmt.Errorf("too many invalid configuration values in %s", source)
}

func cloneConfigSources(source map[string]configValueSource) map[string]configValueSource {
	clone := make(map[string]configValueSource, len(source))
	for path, value := range source {
		clone[path] = value
	}
	return clone
}

func cloneApplicationConfig(cfg *ApplicationConfig) *ApplicationConfig {
	if cfg == nil {
		return nil
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return nil
	}
	clone := DefaultApplicationConfig()
	if err := yaml.Unmarshal(data, clone); err != nil {
		return nil
	}
	clone.Server.SecretsUnreadable = cfg.Server.SecretsUnreadable
	clone.Server.OperatorTokenInvalid = cfg.Server.OperatorTokenInvalid
	clone.Server.ConfigConflict = cfg.Server.ConfigConflict
	clone.Server.ConfigMigrationFailed = cfg.Server.ConfigMigrationFailed
	return clone
}

func recordConfigValueSources(data []byte, source string, cfg *ApplicationConfig) {
	var originalDocument, sourceDocument, configDocument yaml.Node
	if yaml.Unmarshal(data, &originalDocument) != nil || len(originalDocument.Content) == 0 {
		return
	}
	if yaml.Unmarshal(data, &sourceDocument) != nil || len(sourceDocument.Content) == 0 {
		return
	}
	normalizeConfigNodeToRuntime(sourceDocument.Content[0])
	normalizeBooleanConfigNodes(sourceDocument.Content[0], reflect.TypeOf(*cfg), nil)
	canonicalizeRuntimeConfigNode(sourceDocument.Content[0], source)
	configData, err := yaml.Marshal(cfg)
	if err != nil || yaml.Unmarshal(configData, &configDocument) != nil || len(configDocument.Content) == 0 {
		return
	}
	canonicalizeRuntimeConfigNode(configDocument.Content[0], source)
	rawPaths := make([][]string, 0)
	collectYAMLLeafPaths(originalDocument.Content[0], nil, &rawPaths)
	for _, rawPath := range rawPaths {
		path := canonicalConfigPath(rawPath)
		provided := yamlNodeAtPath(sourceDocument.Content[0], path)
		applied := yamlNodeAtPath(configDocument.Content[0], path)
		if provided == nil || applied == nil || yamlConfigValueFingerprint(provided) != yamlConfigValueFingerprint(applied) {
			continue
		}
		configSources[strings.Join(path, ".")] = configValueSource{file: source, value: yamlConfigValueFingerprint(provided), yamlPath: rawPath}
	}
}

func canonicalConfigPath(rawPath []string) []string {
	path := append([]string(nil), rawPath...)
	legacyServerPath := false
	if len(path) == 1 && path[0] == "pid" {
		return []string{"server", "pid"}
	}
	if len(path) > 1 && path[0] == "server" {
		if processConfigKeys[path[1]] {
			if path[1] == "pidfile" {
				path[1] = "pid"
			}
			return path
		}
		legacyServerPath = true
		path = path[1:]
	}
	if len(path) == 0 {
		return path
	}
	sectionAliases := map[string]string{
		"database": "db", "logs": "log", "notifications": "notify", "pages": "page",
		"tokens": "token", "trusted_proxies": "proxy", "rate_limit": "limit", "limits": "limit",
	}
	if canonical := sectionAliases[path[0]]; canonical != "" {
		path[0] = canonical
	}
	if path[0] == "cors" || path[0] == "csrf" {
		path = append([]string{"web"}, path...)
	}
	if path[0] == "log" && len(path) >= 3 {
		switch path[2] {
		case "filename":
			path[2] = "file"
		case "format":
			path[2] = "type"
		}
	}
	if legacyServerPath && len(path) > 4 {
		path = append(path[:3], strings.Join(path[3:], "_"))
	}
	return path
}

func migrateLegacyConfigYAML(path string, data []byte) []byte {
	configMigrationBackupNeeded = false
	var document yaml.Node
	if yaml.Unmarshal(data, &document) != nil || len(document.Content) == 0 {
		return data
	}
	root := document.Content[0]
	captureLegacyAppSecrets(path, root)
	before := yamlNodeFingerprint(root)
	if server := mappingValue(root, "server"); server != nil {
		collapseDeepYAMLPaths(server)
	}
	canonicalizeRuntimeConfigNode(root, path)
	captureLegacyAppSecrets(path, root)
	migrateLegacyConfigPaths(root)
	if before == yamlNodeFingerprint(root) {
		if configMigrationBackupNeeded {
			info, err := os.Lstat(path)
			if err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() {
				if err := writePrivateConfigFile(path+".bak", data); err != nil {
					log.Printf("Warning: conflicting legacy config in %s could not be backed up: %v", path, err)
				}
			}
		}
		return data
	}
	var output strings.Builder
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(root); err != nil {
		log.Printf("Warning: could not migrate legacy config in %s: %v", path, err)
		return data
	}
	if err := encoder.Close(); err != nil {
		log.Printf("Warning: could not migrate legacy config in %s: %v", path, err)
		return data
	}
	migrated := []byte(output.String())
	preserved, ok, rewriteErr := rewriteYAMLSourceDiff(data, rootBeforeMigration(data), root)
	if rewriteErr != nil {
		log.Printf("Warning: legacy config in %s could not be rewritten without changing unrelated source bytes: %v", path, rewriteErr)
		return migrated
	}
	if !ok {
		log.Printf("Warning: legacy config in %s could not be rewritten without changing unrelated source bytes", path)
		return migrated
	}
	migrated = preserved
	var validated yaml.Node
	if err := yaml.Unmarshal(migrated, &validated); err != nil || len(validated.Content) == 0 {
		if err == nil {
			err = fmt.Errorf("empty YAML document")
		}
		log.Printf("Warning: migrated config in %s was not valid YAML: %v", path, err)
		return data
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		log.Printf("Warning: legacy config in %s was normalized in memory because the source cannot be safely rewritten", path)
		return migrated
	}
	if err := writePrivateConfigFile(path+".bak", data); err != nil {
		log.Printf("Warning: legacy config in %s was normalized in memory because its backup could not be written: %v", path, err)
		return migrated
	}
	if err := writePrivateConfigFile(path, migrated); err != nil {
		log.Printf("Warning: legacy config in %s was normalized in memory because the source could not be rewritten: %v", path, err)
		return migrated
	}
	return migrated
}

func captureLegacyAppSecrets(file string, root *yaml.Node) {
	paths := [][]string{
		{"security", "installation_secret"},
		{"security", "installation_secret_previous"},
		{"security", "installation_secret_previous_expires"},
		{"security", "encryption_key_previous"},
		{"security", "encryption_key_previous_expires"},
		{"server", "security", "installation_secret"},
		{"server", "security", "installation_secret_previous"},
		{"server", "security", "installation_secret_previous_expires"},
		{"server", "security", "encryption_key_previous"},
		{"server", "security", "encryption_key_previous_expires"},
	}
	for _, path := range paths {
		node := yamlNodeAtPath(root, path)
		if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!str" || node.Value == "" {
			continue
		}
		name := path[len(path)-1]
		canonical := strings.TrimSuffix(name, "_expires")
		if strings.HasSuffix(name, "_expires") {
			canonical += "_until"
		}
		if len(path) == 3 && path[0] == "server" {
			path = path[1:]
		}
		legacyAppSecretValues[canonical] = node.Value
		legacyAppSecretSources[file] = append(legacyAppSecretSources[file], legacyAppSecretSource{path: append([]string(nil), path...), value: node.Value})
	}
}

type legacyAppSecretSource struct {
	path  []string
	value string
}

// LegacyAppSecretsForImport returns legacy rotation values and source paths.
// Call it after LoadApplicationConfig and pass the values to DB startup before
// the generated app_secrets defaults are initialized.
func LegacyAppSecretsForImport() (map[string]string, map[string][][]string) {
	mu.RLock()
	defer mu.RUnlock()
	values := make(map[string]string, len(legacyAppSecretValues))
	for name, value := range legacyAppSecretValues {
		values[name] = value
	}
	sources := make(map[string][][]string, len(legacyAppSecretSources))
	for file, entries := range legacyAppSecretSources {
		for _, entry := range entries {
			sources[file] = append(sources[file], append([]string(nil), entry.path...))
		}
	}
	return values, sources
}

// RemoveLegacyAppSecrets backs up each source byte-for-byte before removing
// captured values. Call only after the database import transaction succeeds.
func RemoveLegacyAppSecrets() error {
	mu.Lock()
	defer mu.Unlock()
	files := make([]string, 0, len(legacyAppSecretSources))
	for file := range legacyAppSecretSources {
		files = append(files, file)
	}
	sort.Strings(files)
	for _, file := range files {
		original, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read legacy app secret source %s: %w", file, err)
		}
		var document yaml.Node
		if err := yaml.Unmarshal(original, &document); err != nil || len(document.Content) == 0 {
			return fmt.Errorf("parse legacy app secret source %s: invalid YAML", file)
		}
		updated := append([]byte(nil), original...)
		for _, source := range legacyAppSecretSources[file] {
			path := source.path
			if existing := yamlNodeAtPath(document.Content[0], path); existing == nil || existing.Kind != yaml.ScalarNode || existing.Tag != "!!str" || existing.Value != source.value {
				continue
			}
			var ok bool
			updated, ok, err = removeYAMLSourcePath(updated, document.Content[0], path)
			if err != nil {
				return fmt.Errorf("remove legacy app secret from %s: %w", file, err)
			}
			if !ok {
				continue
			}
			if err := yaml.Unmarshal(updated, &document); err != nil || len(document.Content) == 0 {
				return fmt.Errorf("reparse legacy app secret source %s: invalid YAML", file)
			}
		}
		if bytes.Equal(updated, original) {
			continue
		}
		if err := writePrivateConfigFile(file+".bak", original); err != nil {
			return fmt.Errorf("back up legacy app secret source %s: %w", file, err)
		}
		if err := writePrivateConfigFile(file, updated); err != nil {
			return fmt.Errorf("rewrite legacy app secret source %s: %w", file, err)
		}
	}
	legacyAppSecretValues = make(map[string]string)
	legacyAppSecretSources = make(map[string][]legacyAppSecretSource)
	return nil
}

type yamlSourceEdit struct {
	kind       byte
	path       []string
	parentPath []string
	value      *yaml.Node
}

func rootBeforeMigration(data []byte) *yaml.Node {
	var document yaml.Node
	if yaml.Unmarshal(data, &document) != nil || len(document.Content) == 0 {
		return nil
	}
	return document.Content[0]
}

func rewriteYAMLSourceDiff(data []byte, original, updated *yaml.Node) ([]byte, bool, error) {
	if original == nil || updated == nil {
		return data, false, nil
	}
	var edits []yamlSourceEdit
	if !collectYAMLSourceEdits(original, updated, nil, &edits) {
		return data, false, nil
	}
	priority := map[byte]int{'a': 0, 'r': 1, 's': 2, 'd': 3}
	sort.SliceStable(edits, func(left, right int) bool {
		return priority[edits[left].kind] < priority[edits[right].kind]
	})
	result := append([]byte(nil), data...)
	for _, edit := range edits {
		var document yaml.Node
		parseErr := yaml.Unmarshal(result, &document)
		if parseErr != nil || len(document.Content) == 0 {
			if parseErr == nil {
				parseErr = fmt.Errorf("empty YAML document")
			}
			return data, false, fmt.Errorf("parse source after edit %s: %w", strings.Join(edit.path, "."), parseErr)
		}
		root := document.Content[0]
		switch edit.kind {
		case 'd':
			var ok bool
			var err error
			result, ok, err = removeYAMLSourcePath(result, root, edit.path)
			if err != nil {
				return data, false, fmt.Errorf("remove YAML path %s: %w", strings.Join(edit.path, "."), err)
			}
			if !ok {
				return data, false, nil
			}
		case 's':
			node := yamlNodeAtPath(root, edit.path)
			if node == nil {
				return data, false, nil
			}
			replacement, ok, err := replaceYAMLScalarText(result, node, edit.value)
			if err != nil {
				return data, false, fmt.Errorf("replace YAML scalar %s: %w", strings.Join(edit.path, "."), err)
			}
			if !ok {
				return data, false, nil
			}
			result = replacement
		case 'r':
			var ok bool
			var err error
			result, ok, err = replaceYAMLSourceValueInPlace(result, root, edit.path, edit.value)
			if err != nil {
				return data, false, fmt.Errorf("replace YAML value %s: %w", strings.Join(edit.path, "."), err)
			}
			if !ok {
				return data, false, nil
			}
		case 'a':
			var ok bool
			result, ok = appendYAMLSourceMappingEntry(result, root, edit.parentPath, edit.path[len(edit.path)-1], edit.value)
			if !ok {
				return data, false, nil
			}
		}
	}
	return result, true, nil
}

func collectYAMLSourceEdits(original, updated *yaml.Node, parent []string, edits *[]yamlSourceEdit) bool {
	if original.Kind != yaml.MappingNode || updated.Kind != yaml.MappingNode {
		return false
	}
	seen := make(map[string]bool)
	for index := 0; index+1 < len(original.Content); index += 2 {
		name := original.Content[index].Value
		oldValue := original.Content[index+1]
		newValue := mappingValue(updated, name)
		path := append(append([]string(nil), parent...), name)
		if newValue == nil {
			*edits = append(*edits, yamlSourceEdit{kind: 'd', path: path})
			continue
		}
		seen[name] = true
		if oldValue.Kind == yaml.MappingNode && newValue.Kind == yaml.MappingNode {
			if len(newValue.Content) == 0 {
				*edits = append(*edits, yamlSourceEdit{kind: 'd', path: path})
				continue
			}
			if !collectYAMLSourceEdits(oldValue, newValue, path, edits) {
				return false
			}
			continue
		}
		if yamlConfigValueFingerprint(oldValue) == yamlConfigValueFingerprint(newValue) {
			continue
		}
		if oldValue.Kind == yaml.ScalarNode && newValue.Kind == yaml.ScalarNode {
			*edits = append(*edits, yamlSourceEdit{kind: 's', path: path, value: newValue})
			continue
		}
		*edits = append(*edits, yamlSourceEdit{kind: 'r', path: path, parentPath: append([]string(nil), parent...), value: newValue})
	}
	for index := 0; index+1 < len(updated.Content); index += 2 {
		name := updated.Content[index].Value
		if seen[name] || mappingValue(original, name) != nil {
			continue
		}
		path := append(append([]string(nil), parent...), name)
		*edits = append(*edits, yamlSourceEdit{kind: 'a', parentPath: append([]string(nil), parent...), path: path, value: updated.Content[index+1]})
	}
	return true
}

func appendYAMLSourceMappingEntry(data []byte, root *yaml.Node, parentPath []string, name string, value *yaml.Node) ([]byte, bool) {
	parent := yamlNodeAtPath(root, parentPath)
	if parent == nil || parent.Kind != yaml.MappingNode {
		return data, false
	}
	if parent.Style&yaml.FlowStyle != 0 {
		updated := cloneYAMLNode(parent)
		appendMappingValue(updated, name, cloneYAMLNode(value))
		replacement, ok := replaceYAMLNodeText(data, parent, updated)
		return replacement, ok
	}
	indent := 0
	if len(parentPath) > 0 {
		key := mappingKey(yamlNodeAtPath(root, parentPath[:len(parentPath)-1]), parentPath[len(parentPath)-1])
		if key == nil {
			return data, false
		}
		lineStart, lineEnd := yamlLineOffsets(data, key.Line)
		if lineStart < 0 {
			return data, false
		}
		for lineStart+indent < lineEnd && (data[lineStart+indent] == ' ' || data[lineStart+indent] == '\t') {
			indent++
		}
	}
	insertAt := len(data)
	if len(parentPath) > 0 {
		for line := parent.Line + 1; ; line++ {
			lineStart, lineEnd := yamlLineOffsets(data, line)
			if lineStart < 0 {
				break
			}
			content := data[lineStart:lineEnd]
			spaces := 0
			for spaces < len(content) && (content[spaces] == ' ' || content[spaces] == '\t') {
				spaces++
			}
			if spaces < len(content) && spaces <= indent {
				insertAt = lineStart
				break
			}
		}
	}
	entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, cloneYAMLNode(value)}}
	var encoded strings.Builder
	encoder := yaml.NewEncoder(&encoded)
	encoder.SetIndent(2)
	if encoder.Encode(entry) != nil || encoder.Close() != nil {
		return data, false
	}
	lines := strings.Split(strings.TrimSuffix(encoded.String(), "\n"), "\n")
	childIndent := indent + 2
	if len(parentPath) == 0 {
		childIndent = 0
	}
	prefix := strings.Repeat(" ", childIndent)
	for index := range lines {
		lines[index] = prefix + lines[index]
	}
	newline := "\n"
	if strings.Contains(string(data), "\r\n") {
		newline = "\r\n"
	}
	text := strings.Join(lines, newline) + newline
	if insertAt > 0 && data[insertAt-1] != '\n' {
		text = newline + text
	}
	result := make([]byte, 0, len(data)+len(text))
	result = append(result, data[:insertAt]...)
	result = append(result, text...)
	result = append(result, data[insertAt:]...)
	return result, true
}

func migrateLegacyConfigPaths(root *yaml.Node) {
	migrateLegacyDNSProvider(root)
	migrateLegacyDNSCredentialAliases(root)
	for _, move := range []struct{ from, to string }{
		{"logs", "log"}, {"database", "db"}, {"rate_limit", "limit"},
		{"limits", "limit"}, {"notifications", "notify"}, {"users", "user"},
		{"orgs", "org"}, {"pages", "page"}, {"tokens", "token"},
		{"trusted_proxies", "proxy"},
	} {
		moveLegacyYAMLPath(root, []string{move.from}, []string{move.to})
	}
	for _, move := range []struct{ from, to []string }{
		{[]string{"email", "smtp", "host"}, []string{"notify", "email", "smtp_host"}},
		{[]string{"email", "smtp", "port"}, []string{"notify", "email", "smtp_port"}},
		{[]string{"email", "smtp", "username"}, []string{"notify", "email", "smtp_username"}},
		{[]string{"email", "smtp", "tls"}, []string{"notify", "email", "smtp_tls"}},
		{[]string{"email", "smtp", "password"}, []string{"notify", "email", "smtp_password"}},
		{[]string{"email", "from_name"}, []string{"notify", "email", "from_name"}},
		{[]string{"email", "from_email"}, []string{"notify", "email", "from_email"}},
		{[]string{"notify", "email", "smtp", "host"}, []string{"notify", "email", "smtp_host"}},
		{[]string{"notify", "email", "smtp", "port"}, []string{"notify", "email", "smtp_port"}},
		{[]string{"notify", "email", "smtp", "username"}, []string{"notify", "email", "smtp_username"}},
		{[]string{"notify", "email", "smtp", "tls"}, []string{"notify", "email", "smtp_tls"}},
		{[]string{"notify", "email", "smtp", "password"}, []string{"notify", "email", "smtp_password"}},
		{[]string{"notify", "email", "from_name"}, []string{"notify", "email", "from_name"}},
		{[]string{"notify", "email", "from_email"}, []string{"notify", "email", "from_email"}},
		{[]string{"metrics", "loki", "token"}, []string{"metrics", "loki", "token", "push"}},
		{[]string{"web", "cookie_consent", "message"}, []string{"privacy", "consent", "message"}},
		{[]string{"web", "cookie_consent", "policy_url"}, []string{"privacy", "consent", "policy_url"}},
		{[]string{"security_headers", "hsts"}, []string{"web", "hsts", "enabled"}},
		{[]string{"security_headers", "hsts_max_age"}, []string{"web", "hsts", "max_age_seconds"}},
		{[]string{"security", "csrf"}, []string{"web", "csrf"}},
		{[]string{"security", "hsts"}, []string{"web", "hsts"}},
		{[]string{"branding", "logo_url"}, []string{"branding", "logo"}},
		{[]string{"branding", "favicon_url"}, []string{"branding", "favicon"}},
		{[]string{"branding", "primary_color"}, []string{"web", "ui", "accent"}},
		{[]string{"web", "favicon_url"}, []string{"branding", "favicon"}},
		{[]string{"web", "ui", "favicon"}, []string{"branding", "favicon"}},
		{[]string{"web", "ui", "logo"}, []string{"branding", "logo"}},
		{[]string{"admin", "email"}, []string{"contact", "admin", "email"}},
	} {
		moveLegacyYAMLPath(root, move.from, move.to)
	}
	moveLegacyYAMLPath(root, []string{"title"}, []string{"branding", "title"})
	moveLegacyYAMLPath(root, []string{"description"}, []string{"branding", "description"})
	migrateLegacyLogging(root)
	migrateLegacyDatabase(root)
	migrateLegacyLogRotationCompress(root)
	migrateLegacySchedule(root)
	migrateLegacySEO(root)
	migrateLegacySecurityHeaders(root)
	migrateLegacyBranding(root)
	migrateLegacyPages(root)
	migrateLegacyHTTPSPort(root)
	migrateLegacyMetrics(root)
	migrateLegacyRemovedKeys(root)
}

func migrateLegacyLogRotationCompress(root *yaml.Node) {
	legacyPath := []string{"scheduler", "log_rotation", "compress"}
	legacy := yamlNodeAtPath(root, legacyPath)
	if legacy == nil {
		return
	}
	logNode := mappingValue(root, "log")
	if logNode != nil && logNode.Kind != yaml.MappingNode {
		return
	}
	auditOverride := yamlNodeAtPath(root, []string{"log", "audit", "compress"})
	auditOverrideIsSet := isUsableBoolConfigNode(auditOverride)
	globalCompress := yamlNodeAtPath(root, []string{"log", "compress"})
	if !isUsableBoolConfigNode(globalCompress) && !auditOverrideIsSet {
		setYAMLPath(root, []string{"log", "compress"}, cloneYAMLNode(legacy))
	}
	removeYAMLPath(root, legacyPath)
	if task := yamlNodeAtPath(root, []string{"scheduler", "log_rotation"}); task != nil && task.Kind == yaml.MappingNode && len(task.Content) == 0 {
		removeYAMLPath(root, []string{"scheduler", "log_rotation"})
	}
	if schedulerConfig := mappingValue(root, "scheduler"); schedulerConfig != nil && schedulerConfig.Kind == yaml.MappingNode && len(schedulerConfig.Content) == 0 {
		removeMappingValue(root, "scheduler")
	}
}

func isUsableBoolConfigNode(node *yaml.Node) bool {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag == "!!null" || strings.TrimSpace(node.Value) == "" {
		return false
	}
	_, err := ParseBool(node.Value, false)
	return err == nil
}

func migrateLegacyDNSCredentialAliases(root *yaml.Node) {
	letsEncrypt := yamlNodeAtPath(root, []string{"ssl", "letsencrypt"})
	if letsEncrypt == nil || letsEncrypt.Kind != yaml.MappingNode {
		return
	}
	credentials := mappingValue(letsEncrypt, "dns_credentials")
	for index := 0; index+1 < len(letsEncrypt.Content); {
		key, value := letsEncrypt.Content[index], letsEncrypt.Content[index+1]
		const prefix = "dns_credentials_"
		if key.Kind != yaml.ScalarNode || !strings.HasPrefix(key.Value, prefix) {
			index += 2
			continue
		}
		name := strings.TrimPrefix(key.Value, prefix)
		if name == "" || value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
			configMigrationBackupNeeded = true
			log.Printf("Warning: invalid legacy DNS credential key %q; preserving it", key.Value)
			index += 2
			continue
		}
		if credentials == nil {
			credentials = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			appendMappingValue(letsEncrypt, "dns_credentials", credentials)
		}
		if credentials.Kind != yaml.MappingNode {
			configMigrationBackupNeeded = true
			log.Printf("Warning: legacy DNS credential key %q conflicts with a non-map dns_credentials value; preserving it", key.Value)
			index += 2
			continue
		}
		if existing := mappingValue(credentials, name); existing != nil {
			log.Printf("Warning: canonical DNS credential %q overrides legacy key %q", name, key.Value)
		} else {
			appendMappingValue(credentials, name, cloneYAMLNode(value))
		}
		removeMappingValue(letsEncrypt, key.Value)
	}
}

func migrateLegacyEncryptedDNSCredentials(configFile string, cfg *ApplicationConfig) (bool, error) {
	if cfg == nil {
		return false, nil
	}
	files := []string{configFile}
	dropInDir := configDropInDirectory(filepath.Dir(configFile))
	entries, err := os.ReadDir(dropInDir)
	if err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || (!strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml")) {
				continue
			}
			files = append(files, filepath.Join(dropInDir, name))
		}
	} else if !os.IsNotExist(err) {
		log.Printf("Warning: cannot inspect config drop-ins for legacy DNS credentials: %v", err)
	}
	sort.Strings(files)
	migrated := false
	merged := make(map[string]string)
	for _, file := range files {
		info, statErr := os.Lstat(file)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		data, readErr := os.ReadFile(file)
		if readErr != nil {
			continue
		}
		var document yaml.Node
		if yaml.Unmarshal(data, &document) != nil || len(document.Content) == 0 {
			continue
		}
		root := document.Content[0]
		prefix := []string(nil)
		if mappingValue(root, "server") != nil {
			root = mappingValue(root, "server")
			prefix = []string{"server"}
		}
		legacyPaths := [][]string{
			{"ssl", "dns01", "credentials_encrypted"},
			{"ssl", "letsencrypt", "credentials_encrypted"},
		}
		for index, nodePath := range legacyPaths {
			fullParts := append(append([]string(nil), prefix...), nodePath...)
			legacy := yamlNodeAtPath(root, nodePath)
			if legacy == nil {
				continue
			}
			backup := func() {
				if writeErr := writePrivateConfigFile(file+".bak", data); writeErr != nil {
					log.Printf("ERROR: could not preserve legacy DNS credentials from %s: backup failed", file)
				}
			}
			fail := func(reason string) {
				backup()
				configMigrationFailed = true
				log.Printf("ERROR: legacy DNS credential migration failed for %s; value remains in place (%s)", strings.Join(fullParts, "."), reason)
			}
			if legacy.Kind != yaml.ScalarNode || legacy.Tag != "!!str" {
				fail("invalid value type")
				continue
			}
			if strings.TrimSpace(cfg.Server.SSL.LetsEncrypt.DNSProvider) == "" {
				fail("DNS provider is not configured")
				continue
			}
			credentials, decryptErr := secret.DecryptLegacyDNSCredentials(cfg.Server.Security.EncryptionKey, legacy.Value)
			if decryptErr != nil {
				fail("decryption or JSON validation failed")
				continue
			}
			if credentials == nil {
				fail("invalid credential map")
				continue
			}
			candidate := make(map[string]string, len(credentials))
			valid := true
			for name, value := range credentials {
				if name == "" {
					valid = false
					break
				}
				if existing, exists := cfg.Server.SSL.LetsEncrypt.DNSCredentials[name]; exists {
					if strings.HasPrefix(existing, "enc:v1:") {
						plaintext, decryptErr := secret.DecryptDNSCredential(cfg.Server.Security.EncryptionKey, existing)
						if decryptErr == nil && plaintext == value {
							continue
						}
					}
					valid = false
					break
				}
				if existing, exists := merged[name]; exists && existing != value {
					valid = false
					break
				}
				candidate[name] = value
			}
			if !valid {
				fail("credential names conflict with the canonical map")
				continue
			}
			encrypted, encryptErr := secret.EncryptDNSCredentialsMap(cfg.Server.Security.EncryptionKey, candidate)
			if encryptErr != nil {
				fail("credential encryption failed")
				continue
			}
			if cfg.Server.SSL.LetsEncrypt.DNSCredentials == nil {
				cfg.Server.SSL.LetsEncrypt.DNSCredentials = make(map[string]string)
			}
			for name, value := range encrypted {
				cfg.Server.SSL.LetsEncrypt.DNSCredentials[name] = value
				merged[name] = credentials[name]
			}
			key := fmt.Sprintf("legacy_dns_credentials.%d", index)
			if legacyDNSCredentialPaths[file] == nil {
				legacyDNSCredentialPaths[file] = make(map[string][]string)
			}
			legacyDNSCredentialPaths[file][key] = fullParts
			migrated = true
		}
	}
	cfg.Server.ConfigMigrationFailed = configMigrationFailed
	return migrated, nil
}

func collapseDeepYAMLPaths(root *yaml.Node) {
	if root == nil || root.Kind != yaml.MappingNode {
		return
	}
	for index := 1; index < len(root.Content); index += 2 {
		collapseDeepYAMLPathNode(root.Content[index], []string{root.Content[index-1].Value})
	}
}

func collapseDeepYAMLPathNode(node *yaml.Node, path []string) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	if len(path) < 3 {
		for index := 1; index < len(node.Content); index += 2 {
			collapseDeepYAMLPathNode(node.Content[index], append(append([]string(nil), path...), node.Content[index-1].Value))
		}
		return
	}
	for index := 0; index+1 < len(node.Content); {
		key, value := node.Content[index], node.Content[index+1]
		if value.Kind != yaml.MappingNode {
			index += 2
			continue
		}
		leaves := flattenYAMLPathTail(value, []string{key.Value})
		removeMappingValue(node, key.Value)
		for _, leaf := range leaves {
			if mappingValue(node, leaf.key) == nil {
				appendMappingValue(node, leaf.key, leaf.value)
			}
		}
	}
}

type yamlPathTailLeaf struct {
	key   string
	value *yaml.Node
}

func flattenYAMLPathTail(node *yaml.Node, tail []string) []yamlPathTailLeaf {
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		return []yamlPathTailLeaf{{key: strings.Join(tail, "_"), value: cloneYAMLNode(node)}}
	}
	leaves := make([]yamlPathTailLeaf, 0)
	for index := 0; index+1 < len(node.Content); index += 2 {
		key, value := node.Content[index], node.Content[index+1]
		leaves = append(leaves, flattenYAMLPathTail(value, append(append([]string(nil), tail...), key.Value))...)
	}
	return leaves
}

func migrateLegacyDNSProvider(root *yaml.Node) {
	canonicalPath := []string{"ssl", "letsencrypt", "dns_provider"}
	canonical := yamlNodeAtPath(root, canonicalPath)
	aliases := [][]string{{"ssl", "dns01", "provider"}, {"ssl", "letsencrypt", "provider"}}
	first, second := yamlNodeAtPath(root, aliases[0]), yamlNodeAtPath(root, aliases[1])
	if canonical != nil {
		removeYAMLPath(root, aliases[0])
		removeYAMLPath(root, aliases[1])
		return
	}
	if first != nil && !validLegacyDNSProviderAlias(first) || second != nil && !validLegacyDNSProviderAlias(second) {
		configMigrationBackupNeeded = true
		if !configConflictWarningLogged {
			log.Printf("Warning: invalid legacy DNS provider alias values at %q and %q; preserving them", strings.Join(aliases[0], "."), strings.Join(aliases[1], "."))
			configConflictWarningLogged = true
		}
		return
	}
	if first != nil && second != nil && first.Value != second.Value {
		configConflict = true
		configMigrationBackupNeeded = true
		if !configConflictWarningLogged {
			log.Printf("Warning: conflicting legacy DNS provider aliases %q and %q; preserving both and marking configuration degraded", strings.Join(aliases[0], "."), strings.Join(aliases[1], "."))
			configConflictWarningLogged = true
		}
		return
	}
	legacy := first
	if legacy == nil {
		legacy = second
	}
	if legacy != nil {
		setYAMLPath(root, canonicalPath, cloneYAMLNode(legacy))
	}
	removeYAMLPath(root, aliases[0])
	removeYAMLPath(root, aliases[1])
}

func validLegacyDNSProviderAlias(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && node.Tag == "!!str" && strings.TrimSpace(node.Value) != ""
}

func migrateLegacyMetrics(root *yaml.Node) {
	if token := yamlNodeAtPath(root, []string{"metrics", "loki", "token"}); token != nil && token.Kind == yaml.ScalarNode {
		loki := ensureMappingValue(mappingValue(root, "metrics"), "loki")
		legacyToken := cloneYAMLNode(token)
		removeMappingValue(loki, "token")
		pushPull := ensureMappingValue(loki, "token")
		if mappingValue(pushPull, "push") == nil {
			appendMappingValue(pushPull, "push", legacyToken)
		}
	}
	for _, move := range []struct{ from, to []string }{
		{[]string{"metrics", "token"}, []string{"metrics", "prometheus", "token"}},
		{[]string{"metrics", "auth", "allow_unauthenticated"}, []string{"metrics", "allow_unauthenticated"}},
		{[]string{"metrics", "auth", "tokens", "prometheus"}, []string{"metrics", "prometheus", "token"}},
		{[]string{"metrics", "auth", "tokens", "grafana"}, []string{"metrics", "grafana", "token"}},
		{[]string{"metrics", "auth", "tokens", "loki"}, []string{"metrics", "loki", "token", "pull"}},
		{[]string{"log", "loki", "push_url"}, []string{"metrics", "loki", "url"}},
		{[]string{"log", "loki", "tenant_id"}, []string{"metrics", "loki", "tenant"}},
		{[]string{"log", "loki", "auth_bearer_token"}, []string{"metrics", "loki", "token", "push"}},
	} {
		moveLegacyYAMLPath(root, move.from, move.to)
	}
	if tokens := yamlNodeAtPath(root, []string{"metrics", "auth", "tokens"}); tokens != nil && tokens.Kind == yaml.MappingNode && len(tokens.Content) == 0 {
		removeYAMLPath(root, []string{"metrics", "auth", "tokens"})
	}
	if auth := yamlNodeAtPath(root, []string{"metrics", "auth"}); auth != nil && auth.Kind == yaml.MappingNode && len(auth.Content) == 0 {
		removeYAMLPath(root, []string{"metrics", "auth"})
	}
	if loki := yamlNodeAtPath(root, []string{"log", "loki"}); loki != nil && loki.Kind == yaml.MappingNode && len(loki.Content) == 0 {
		removeYAMLPath(root, []string{"log", "loki"})
	}
	if logging := mappingValue(root, "log"); logging != nil && logging.Kind == yaml.MappingNode && len(logging.Content) == 0 {
		removeMappingValue(root, "log")
	}
}

func moveLegacyYAMLPath(root *yaml.Node, from, to []string) {
	value := yamlNodeAtPath(root, from)
	if value == nil {
		return
	}
	existing := yamlNodeAtPath(root, to)
	if existing == nil {
		setYAMLPath(root, to, cloneYAMLNode(value))
	} else if existing.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
		mergeMappingMissing(existing, value)
	}
	removeYAMLPath(root, from)
}

func migrateLegacyLogging(root *yaml.Node) {
	moveLegacyYAMLPath(root, []string{"logging"}, []string{"log"})
	moveLegacyYAMLPath(root, []string{"log", "access_format"}, []string{"log", "access", "type"})
	for _, kind := range []string{"access", "error", "audit", "syslog"} {
		moveLegacyYAMLPath(root, []string{"log", kind, "filename"}, []string{"log", kind, "file"})
		moveLegacyYAMLPath(root, []string{"log", kind, "format"}, []string{"log", kind, "type"})
	}
}

func migrateLegacyDatabase(root *yaml.Node) {
	moveLegacyYAMLPath(root, []string{"db", "type"}, []string{"db", "driver"})
	primary := yamlNodeAtPath(root, []string{"db", "primary"})
	if primary == nil || primary.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(primary.Content); index += 2 {
		key, value := primary.Content[index], primary.Content[index+1]
		if mappingValue(yamlNodeAtPath(root, []string{"db"}), key.Value) == nil {
			setYAMLPath(root, []string{"db", key.Value}, cloneYAMLNode(value))
		}
	}
	removeYAMLPath(root, []string{"db", "primary"})
}

func migrateLegacySecurityHeaders(root *yaml.Node) {
	movePrefixedYAMLMap(root, []string{"security", "nel"}, []string{"web", "headers"}, "nel_")
	movePrefixedYAMLMap(root, []string{"security", "headers", "clear_site_data"}, []string{"web", "headers"}, "clear_site_data_")
	for _, path := range [][]string{
		{"security_headers", "csp"}, {"security_headers", "x_frame_options"},
		{"security_headers", "x_content_type_options"}, {"security_headers", "referrer_policy"},
		{"security", "headers", "x_frame_options"}, {"security", "headers", "x_content_type_options"},
		{"security", "headers", "referrer_policy"}, {"security", "headers", "permissions_policy"},
	} {
		removeYAMLPath(root, path)
	}
}

func movePrefixedYAMLMap(root *yaml.Node, from, parent []string, prefix string) {
	source := yamlNodeAtPath(root, from)
	if source == nil || source.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(source.Content); index += 2 {
		key, value := source.Content[index], source.Content[index+1]
		name := prefix + key.Value
		if yamlNodeAtPath(root, append(append([]string(nil), parent...), name)) == nil {
			setYAMLPath(root, append(append([]string(nil), parent...), name), cloneYAMLNode(value))
		}
	}
	removeYAMLPath(root, from)
}

func migrateLegacyBranding(root *yaml.Node) {
	if footer := yamlNodeAtPath(root, []string{"branding", "footer_text"}); footer != nil {
		if yamlNodeAtPath(root, []string{"branding", "content", "footer"}) == nil {
			body := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			appendMappingValue(body, "format", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "html"})
			appendMappingValue(body, "body", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "<p>" + htmlEscapeYAMLScalar(footer.Value) + "</p>"})
			setYAMLPath(root, []string{"branding", "content", "footer"}, body)
		}
		removeYAMLPath(root, []string{"branding", "footer_text"})
	}
	if footer := yamlNodeAtPath(root, []string{"web", "footer", "custom_html"}); footer != nil {
		if yamlNodeAtPath(root, []string{"branding", "content", "footer"}) == nil {
			body := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			appendMappingValue(body, "format", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "html"})
			appendMappingValue(body, "body", cloneYAMLNode(footer))
			setYAMLPath(root, []string{"branding", "content", "footer"}, body)
		}
		removeYAMLPath(root, []string{"web", "footer", "custom_html"})
	}
}

func htmlEscapeYAMLScalar(value string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&#39;")
	return replacer.Replace(value)
}

func migrateLegacyPages(root *yaml.Node) {
	for _, page := range []string{"about", "privacy", "terms"} {
		from := []string{"page", page, "content"}
		value := yamlNodeAtPath(root, from)
		if value == nil {
			continue
		}
		to := []string{"branding", "content", page}
		if yamlNodeAtPath(root, to) == nil {
			body := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			appendMappingValue(body, "format", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "md"})
			appendMappingValue(body, "body", cloneYAMLNode(value))
			setYAMLPath(root, to, body)
		}
		removeYAMLPath(root, from)
	}
}

func migrateLegacyHTTPSPort(root *yaml.Node) {
	httpsPort := yamlNodeAtPath(root, []string{"https_port"})
	if httpsPort == nil {
		return
	}
	port := yamlNodeAtPath(root, []string{"server", "port"})
	if port == nil || port.Kind != yaml.ScalarNode || strings.Contains(port.Value, ",") {
		removeYAMLPath(root, []string{"https_port"})
		return
	}
	primaryPort, primaryErr := strconv.Atoi(strings.TrimSpace(port.Value))
	secondaryPort, secondaryErr := strconv.Atoi(strings.TrimSpace(httpsPort.Value))
	if primaryErr == nil && secondaryErr == nil && secondaryPort > 0 {
		value := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.DoubleQuotedStyle, Value: fmt.Sprintf("%d,%d", primaryPort, secondaryPort)}
		setYAMLPath(root, []string{"server", "port"}, value)
	}
	removeYAMLPath(root, []string{"https_port"})
}

func migrateLegacySchedule(root *yaml.Node) {
	schedule := yamlNodeAtPath(root, []string{"schedule"})
	if schedule == nil || schedule.Kind != yaml.MappingNode {
		return
	}
	schedulerConfig := ensureMappingValue(root, "scheduler")
	knownTasks := yamlFieldNames(reflect.TypeOf(SchedulerTasks{}))
	for index := 0; index+1 < len(schedule.Content); index += 2 {
		key, value := schedule.Content[index], schedule.Content[index+1]
		if _, known := knownTasks[key.Value]; !known {
			log.Printf("Warning: legacy scheduler task %q is unknown; preserving it in the configuration backup", key.Value)
			continue
		}
		if value.Kind != yaml.ScalarNode || scheduler.ValidateTaskSchedule(value.Value) != nil {
			log.Printf("Warning: legacy scheduler task %q has a malformed schedule; preserving it in the configuration backup", key.Value)
			continue
		}
		if mappingValue(schedulerConfig, key.Value) != nil {
			continue
		}
		task := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		appendMappingValue(task, "schedule", cloneYAMLNode(value))
		appendMappingPair(schedulerConfig, cloneYAMLNode(key), task)
	}
	removeMappingValue(root, "schedule")
}

func migrateLegacySEO(root *yaml.Node) {
	for _, pair := range []struct{ from, to string }{
		{"default_title", "title"}, {"default_description", "description"},
	} {
		from := []string{"seo", pair.from}
		if yamlNodeAtPath(root, from) == nil {
			continue
		}
		to := []string{"branding", pair.to}
		if existing := yamlNodeAtPath(root, to); existing == nil || strings.TrimSpace(existing.Value) == "" {
			moveLegacyYAMLPath(root, from, to)
		} else {
			removeYAMLPath(root, from)
		}
	}
	for _, pair := range []struct{ from, to string }{
		{"image", "og_image"}, {"description", ""},
	} {
		from := []string{"seo", "opengraph", pair.from}
		if pair.to == "" {
			removeYAMLPath(root, from)
		} else if yamlNodeAtPath(root, []string{"seo", pair.to}) == nil {
			moveLegacyYAMLPath(root, from, []string{"seo", pair.to})
		} else {
			removeYAMLPath(root, from)
		}
	}
	if yamlNodeAtPath(root, []string{"seo", "twitter", "site"}) != nil {
		if yamlNodeAtPath(root, []string{"seo", "twitter_handle"}) == nil {
			moveLegacyYAMLPath(root, []string{"seo", "twitter", "site"}, []string{"seo", "twitter_handle"})
		} else {
			removeYAMLPath(root, []string{"seo", "twitter", "site"})
		}
	}
	for _, path := range [][]string{{"seo", "enabled"}, {"seo", "sitemap", "enabled"}, {"seo", "feed", "enabled"}} {
		removeYAMLPath(root, path)
	}
}

func migrateLegacyRemovedKeys(root *yaml.Node) {
	for _, path := range [][]string{
		{"web", "cookie_consent", "enabled"}, {"security_headers", "csp"},
		{"security_headers", "x_frame_options"}, {"security_headers", "x_content_type_options"},
		{"security_headers", "referrer_policy"},
		{"admin", "path"}, {"admin", "password"}, {"admin", "token"},
		{"admin", "username"}, {"admin", "two_factor"}, {"branding", "theme_color"},
		{"branding", "source_code_url"}, {"web", "permissions_policy"},
		{"web", "honor_dnt"}, {"web", "robots", "ai_bots"},
		{"log", "include_debug"}, {"web", "llms", "enabled"}, {"privacy", "content"},
		{"mcp"}, {"limit", "enabled"}, {"limit", "requests"}, {"limit", "window"},
		{"scheduler", "enabled"}, {"maintenance_mode"}, {"i18n", "auto_detect"},
		{"i18n", "rtl_languages"}, {"i18n", "show_selector"}, {"i18n", "translations_dir"},
		{"geoip", "enabled"}, {"geoip", "dir"}, {"geoip", "databases"},
		{"geoip", "country_mode"}, {"db", "sqlite"}, {"db", "cache", "enabled"},
		{"db", "cache", "offline_mode"}, {"metrics", "endpoint"},
		{"notify", "email_enabled"}, {"notify", "webhook_enabled"},
		{"secret_key"}, {"server", "secret_key"},
	} {
		removeYAMLPath(root, path)
	}
}

func pruneConfigValueSources(cfg *ApplicationConfig) {
	if cfg == nil {
		return
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return
	}
	var document yaml.Node
	if yaml.Unmarshal(data, &document) != nil || len(document.Content) == 0 {
		return
	}
	canonicalizeRuntimeConfigNode(document.Content[0])
	for path, source := range configSources {
		node := yamlNodeAtPath(document.Content[0], strings.Split(path, "."))
		if node == nil || source.value != yamlConfigValueFingerprint(node) {
			delete(configSources, path)
		}
	}
}

func collectYAMLLeafPaths(node *yaml.Node, parent []string, paths *[][]string) {
	if node == nil {
		return
	}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		if len(parent) > 0 {
			*paths = append(*paths, append([]string(nil), parent...))
		}
		return
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		key, value := node.Content[index], node.Content[index+1]
		if key.Kind != yaml.ScalarNode {
			continue
		}
		collectYAMLLeafPaths(value, append(append([]string(nil), parent...), key.Value), paths)
	}
}

func yamlNodeAtPath(root *yaml.Node, path []string) *yaml.Node {
	current := root
	for _, key := range path {
		current = mappingValue(current, key)
		if current == nil {
			return nil
		}
	}
	return current
}

func yamlNodeFingerprint(node *yaml.Node) string {
	if node == nil {
		return ""
	}
	data, err := yaml.Marshal(node)
	if err != nil {
		return ""
	}
	return string(data)
}

func yamlConfigValueFingerprint(node *yaml.Node) string {
	if node == nil {
		return ""
	}
	copyNode := cloneConfigFingerprintNode(node)
	data, err := yaml.Marshal(copyNode)
	if err != nil {
		return ""
	}
	return string(data)
}

func cloneConfigFingerprintNode(node *yaml.Node) *yaml.Node {
	if node == nil {
		return nil
	}
	copyNode := *node
	copyNode.Style = 0
	copyNode.Line = 0
	copyNode.Column = 0
	copyNode.HeadComment = ""
	copyNode.LineComment = ""
	copyNode.FootComment = ""
	copyNode.Content = make([]*yaml.Node, len(node.Content))
	for index, child := range node.Content {
		copyNode.Content[index] = cloneConfigFingerprintNode(child)
	}
	return &copyNode
}

func normalizeBooleanConfigNodes(node *yaml.Node, target reflect.Type, parent []string) {
	if node == nil {
		return
	}
	for target.Kind() == reflect.Pointer {
		target = target.Elem()
	}
	if target.Kind() == reflect.Bool {
		if node.Kind != yaml.ScalarNode || node.Tag == "!!null" {
			return
		}
		value, err := ParseBool(node.Value, false)
		if err != nil || strings.TrimSpace(node.Value) == "" {
			node.Tag = "!!null"
			node.Value = "null"
			return
		}
		node.Tag = "!!bool"
		node.Value = strconv.FormatBool(value)
		return
	}
	if node.Kind == yaml.MappingNode && target.Kind() == reflect.Struct {
		fields := yamlConfigFieldTypes(target)
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			if key.Kind != yaml.ScalarNode {
				continue
			}
			fieldType := fields[key.Value]
			if fieldType == nil {
				for name, candidate := range fields {
					if strings.EqualFold(name, key.Value) {
						fieldType = candidate
						break
					}
				}
			}
			if fieldType != nil {
				normalizeBooleanConfigNodes(value, fieldType, append(parent, key.Value))
			}
		}
		return
	}
	if node.Kind == yaml.SequenceNode && (target.Kind() == reflect.Slice || target.Kind() == reflect.Array) {
		for _, child := range node.Content {
			normalizeBooleanConfigNodes(child, target.Elem(), parent)
		}
	}
}

var canonicalConfigSections = map[string]string{
	"db": "database", "log": "logs", "notify": "notifications", "page": "pages",
	"token": "tokens", "proxy": "trusted_proxies",
}

var runtimeConfigSections = map[string]string{
	"database": "db", "logs": "log", "notifications": "notify", "pages": "page",
	"tokens": "token", "trusted_proxies": "proxy",
}

var processConfigKeys = map[string]bool{
	"port": true, "fqdn": true, "address": true, "mode": true, "api_version": true,
	"baseurl": true, "token": true, "daemonize": true, "pidfile": true, "user": true, "group": true,
}

func normalizeConfigNodeToRuntime(root *yaml.Node) {
	if root == nil || root.Kind != yaml.MappingNode {
		return
	}
	server := mappingValue(root, "server")
	if server == nil || server.Kind != yaml.MappingNode {
		server = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		appendMappingValue(root, "server", server)
	}
	if database := mappingValue(server, "database"); database != nil {
		renameMappingKey(database, "type", "driver")
	}
	if pid := mappingValue(server, "pid"); pid != nil && mappingValue(server, "pidfile") == nil {
		appendMappingValue(server, "pidfile", pid)
		removeMappingValue(server, "pid")
	}
	if pid := mappingValue(root, "pid"); pid != nil && mappingValue(server, "pidfile") == nil {
		appendMappingValue(server, "pidfile", pid)
		removeMappingValue(root, "pid")
	}
	for index := 0; index+1 < len(root.Content); index += 2 {
		key, value := root.Content[index], root.Content[index+1]
		if key.Kind != yaml.ScalarNode || key.Value == "server" || key.Value == "web" || key.Value == "data" || key.Value == "cli" || key.Value == "output" {
			continue
		}
		section := canonicalConfigSections[key.Value]
		if section == "" {
			section = key.Value
		}
		if key.Value == "database" {
			renameMappingKey(value, "type", "driver")
		}
		if !hasConfigSection(section) {
			continue
		}
		if section == "rate_limit" || section == "limits" {
			continue
		}
		if section == "logs" {
			normalizeLogRuntimeMapping(value)
		}
		if section == "notifications" {
			normalizeNotificationRuntimeMapping(value)
		}
		moveMappingValue(server, section, value)
		root.Content = append(root.Content[:index], root.Content[index+2:]...)
		index -= 2
	}
	normalizeSchedulerNodeToRuntime(server)
	if web := mappingValue(root, "web"); web != nil && web.Kind == yaml.MappingNode {
		for _, section := range []string{"cors", "csrf"} {
			if value := mappingValue(web, section); value != nil {
				if mappingValue(server, section) == nil {
					appendMappingValue(server, section, value)
				}
				removeMappingValue(web, section)
			}
		}
	}
	if limit := mappingValue(root, "limit"); limit != nil {
		if rateLimit, limits := splitLimitMapping(limit); rateLimit != nil || limits != nil {
			if rateLimit != nil {
				appendMappingValue(server, "rate_limit", rateLimit)
			}
			if limits != nil {
				appendMappingValue(server, "limits", limits)
			}
			removeMappingValue(root, "limit")
		}
	}
}

func normalizeLogRuntimeMapping(logs *yaml.Node) {
	if logs == nil || logs.Kind != yaml.MappingNode {
		return
	}
	for index := 1; index < len(logs.Content); index += 2 {
		kind := logs.Content[index]
		if kind.Kind != yaml.MappingNode {
			continue
		}
		renameMappingKey(kind, "file", "filename")
		renameMappingKey(kind, "type", "format")
	}
}

func normalizeNotificationRuntimeMapping(notifications *yaml.Node) {
	email := mappingValue(notifications, "email")
	if email == nil || email.Kind != yaml.MappingNode {
		return
	}
	for _, field := range []string{"host", "port", "username", "password", "tls"} {
		moveLegacyYAMLPath(email, []string{"smtp_" + field}, []string{"smtp", field})
	}
}

func hasConfigSection(name string) bool {
	typeOfSettings := reflect.TypeOf(ServerSettings{})
	for index := 0; index < typeOfSettings.NumField(); index++ {
		tag := strings.Split(typeOfSettings.Field(index).Tag.Get("yaml"), ",")[0]
		if tag == name {
			return true
		}
	}
	return false
}

func splitLimitMapping(limit *yaml.Node) (*yaml.Node, *yaml.Node) {
	if limit.Kind != yaml.MappingNode {
		return nil, limit
	}
	rateFields := yamlFieldNames(reflect.TypeOf(RateLimitConfig{}))
	limitFields := yamlFieldNames(reflect.TypeOf(LimitsConfig{}))
	rate := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	limits := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for index := 0; index+1 < len(limit.Content); index += 2 {
		key, value := limit.Content[index], limit.Content[index+1]
		if rateFields[key.Value] {
			appendMappingPair(rate, key, value)
		} else if limitFields[key.Value] {
			appendMappingPair(limits, key, value)
		}
	}
	if len(rate.Content) == 0 {
		rate = nil
	}
	if len(limits.Content) == 0 {
		limits = nil
	}
	return rate, limits
}

func yamlFieldNames(target reflect.Type) map[string]bool {
	fields := make(map[string]bool)
	for target.Kind() == reflect.Pointer {
		target = target.Elem()
	}
	if target.Kind() != reflect.Struct {
		return fields
	}
	for index := 0; index < target.NumField(); index++ {
		name := strings.Split(target.Field(index).Tag.Get("yaml"), ",")[0]
		if name != "" && name != "-" {
			fields[name] = true
		}
	}
	return fields
}

func mappingValue(mapping *yaml.Node, name string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == name {
			return mapping.Content[index+1]
		}
	}
	return nil
}

func ensureMappingValue(mapping *yaml.Node, name string) *yaml.Node {
	if value := mappingValue(mapping, name); value != nil && value.Kind == yaml.MappingNode {
		return value
	}
	value := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	appendMappingValue(mapping, name, value)
	return value
}

func appendMappingValue(mapping *yaml.Node, name string, value *yaml.Node) {
	key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}
	appendMappingPair(mapping, key, value)
}

func appendMappingPair(mapping, key, value *yaml.Node) {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return
	}
	mapping.Content = append(mapping.Content, key, value)
}

func moveMappingValue(mapping *yaml.Node, name string, value *yaml.Node) {
	if existing := mappingValue(mapping, name); existing != nil {
		mergeMappingMissing(existing, value)
		return
	}
	appendMappingValue(mapping, name, value)
}

func mergeMappingMissing(target, source *yaml.Node) {
	if target == nil || source == nil || target.Kind != yaml.MappingNode || source.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(source.Content); index += 2 {
		key, value := source.Content[index], source.Content[index+1]
		if existing := mappingValue(target, key.Value); existing != nil {
			mergeMappingMissing(existing, value)
			continue
		}
		appendMappingPair(target, key, value)
	}
}

func removeMappingValue(mapping *yaml.Node, name string) {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == name {
			mapping.Content = append(mapping.Content[:index], mapping.Content[index+2:]...)
			return
		}
	}
}

func validateKnownConfigKeys(node *yaml.Node, target reflect.Type, parent []string, seen map[*yaml.Node]bool, source string) error {
	if node == nil || seen[node] {
		return nil
	}
	seen[node] = true
	if node.Kind == yaml.AliasNode {
		return validateKnownConfigKeys(node.Alias, target, parent, seen, source)
	}
	for target.Kind() == reflect.Pointer {
		target = target.Elem()
	}
	switch node.Kind {
	case yaml.MappingNode:
		if target.Kind() != reflect.Struct && target.Kind() != reflect.Map {
			return nil
		}
		fields := map[string]reflect.Type{}
		if target.Kind() == reflect.Struct {
			fields = yamlConfigFieldTypes(target)
		}
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				continue
			}
			childType := reflect.Type(nil)
			if target.Kind() == reflect.Map {
				childType = target.Elem()
			} else {
				for name, fieldType := range fields {
					if strings.EqualFold(name, key.Value) {
						childType = fieldType
						break
					}
				}
				if childType == nil {
					path := append(append([]string(nil), parent...), key.Value)
					log.Printf("Warning: unknown config key %q in %s at line %d ignored", strings.Join(path, "."), source, key.Line)
					node.Content = append(node.Content[:index], node.Content[index+2:]...)
					index -= 2
					continue
				}
			}
			path := append(append([]string(nil), parent...), key.Value)
			if err := validateKnownConfigKeys(value, childType, path, seen, source); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		if target.Kind() == reflect.Slice || target.Kind() == reflect.Array {
			for _, child := range node.Content {
				if err := validateKnownConfigKeys(child, target.Elem(), parent, seen, source); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func yamlConfigFieldTypes(target reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type)
	for index := 0; index < target.NumField(); index++ {
		field := target.Field(index)
		if !field.IsExported() {
			continue
		}
		tag := field.Tag.Get("yaml")
		parts := strings.Split(tag, ",")
		name := parts[0]
		inline := false
		for _, option := range parts[1:] {
			if option == "inline" {
				inline = true
			}
		}
		if name == "-" {
			continue
		}
		if inline {
			typeOfField := field.Type
			for typeOfField.Kind() == reflect.Pointer {
				typeOfField = typeOfField.Elem()
			}
			if typeOfField.Kind() == reflect.Struct {
				for nestedName, nestedType := range yamlConfigFieldTypes(typeOfField) {
					fields[nestedName] = nestedType
				}
			}
			continue
		}
		if name == "" {
			name = strings.ToLower(field.Name)
		}
		fields[name] = field.Type
	}
	return fields
}

func yamlErrorLine(value string) int {
	var line int
	_, _ = fmt.Sscanf(value, "line %d:", &line)
	return line
}

func yamlPathAtLine(nodes []*yaml.Node, line int, parent []string) []string {
	for _, node := range nodes {
		if node.Kind == yaml.MappingNode {
			for index := 0; index+1 < len(node.Content); index += 2 {
				key, value := node.Content[index], node.Content[index+1]
				path := append(append([]string(nil), parent...), key.Value)
				if key.Line == line || value.Line == line {
					return path
				}
				if found := yamlPathAtLine([]*yaml.Node{value}, line, path); len(found) != 0 {
					return found
				}
			}
		} else if node.Kind == yaml.SequenceNode {
			for _, child := range node.Content {
				if found := yamlPathAtLine([]*yaml.Node{child}, line, parent); len(found) != 0 {
					return found
				}
				if child.Line == line {
					return parent
				}
			}
		} else if node.Line == line {
			return parent
		}
	}
	return nil
}

func yamlPathLine(document *yaml.Node, path []string) int {
	if document == nil || len(document.Content) == 0 || len(path) == 0 {
		return 0
	}
	var find func(*yaml.Node, []string) int
	find = func(node *yaml.Node, remaining []string) int {
		if node.Kind != yaml.MappingNode || len(remaining) == 0 {
			return 0
		}
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			if key.Value != remaining[0] {
				continue
			}
			if len(remaining) == 1 {
				return value.Line
			}
			return find(value, remaining[1:])
		}
		return 0
	}
	return find(document.Content[0], path)
}

func deleteConfigPath(root map[string]interface{}, path ...string) {
	if len(path) == 0 {
		return
	}
	current := root
	for _, key := range path[:len(path)-1] {
		next, ok := current[key].(map[string]interface{})
		if !ok {
			return
		}
		current = next
	}
	delete(current, path[len(path)-1])
}

func configDropInDirectory(configDir string) string {
	serverDir := filepath.Join(configDir, "server.d")
	legacyDir := filepath.Join(configDir, "yaml.d")
	if _, err := os.Lstat(serverDir); err == nil {
		if _, legacyErr := os.Lstat(legacyDir); legacyErr == nil {
			log.Printf("Warning: ignoring legacy config drop-in directory %s because %s exists", legacyDir, serverDir)
		}
		return serverDir
	}
	if _, err := os.Lstat(legacyDir); err != nil {
		return serverDir
	}
	if err := os.Rename(legacyDir, serverDir); err == nil {
		return serverDir
	} else {
		log.Printf("Warning: using legacy config drop-in directory %s because it cannot be renamed to %s: %v", legacyDir, serverDir, err)
		return legacyDir
	}
}

func loadConfigDropIns(cfg *ApplicationConfig, dropInDir string) error {
	dirInfo, err := os.Lstat(dropInDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		log.Printf("Warning: ignoring config drop-ins because %s cannot be inspected: %v", dropInDir, err)
		return nil
	}
	if !dirInfo.IsDir() && dirInfo.Mode()&os.ModeSymlink == 0 {
		log.Printf("Warning: ignoring config drop-ins because %s is not a directory", dropInDir)
		return nil
	}
	if err := os.Chmod(dropInDir, 0o700); err != nil {
		if dirInfo.Mode().Perm()&0o077 != 0 {
			log.Printf("Warning: ignoring config drop-ins because %s is not private and permissions could not be secured: %v", dropInDir, err)
			return nil
		}
		log.Printf("Warning: using read-only private config drop-in directory %s: %v", dropInDir, err)
	}
	entries, err := os.ReadDir(dropInDir)
	if err != nil {
		log.Printf("Warning: ignoring config drop-ins because %s cannot be read: %v", dropInDir, err)
		return nil
	}
	resolvedDir, err := filepath.EvalSymlinks(dropInDir)
	if err != nil {
		log.Printf("Warning: ignoring config drop-ins because %s cannot be resolved: %v", dropInDir, err)
		return nil
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || (!strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml")) || strings.HasSuffix(name, ".bak") || strings.HasSuffix(name, "~") || strings.HasSuffix(name, ".orig") {
			continue
		}
		path := filepath.Join(dropInDir, name)
		sourcePath := path
		info, err := os.Lstat(path)
		if err != nil {
			log.Printf("Warning: ignoring config drop-in %s: %v", path, err)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, resolveErr := filepath.EvalSymlinks(path)
			if resolveErr != nil {
				log.Printf("Warning: ignoring config drop-in %s: %v", path, resolveErr)
				continue
			}
			relative, relErr := filepath.Rel(resolvedDir, resolved)
			if relErr != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				log.Printf("Warning: ignoring config drop-in %s because its symlink escapes %s", path, dropInDir)
				continue
			}
			path = resolved
			info, err = os.Stat(path)
			if err != nil {
				log.Printf("Warning: ignoring config drop-in %s: %v", path, err)
				continue
			}
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := os.Chmod(path, 0o600); err != nil {
			if info.Mode().Perm()&0o077 != 0 {
				log.Printf("Warning: ignoring config drop-in %s because it is not private and permissions could not be secured: %v", path, err)
				continue
			}
			log.Printf("Warning: using read-only private config drop-in %s: %v", path, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			log.Printf("Warning: ignoring config drop-in %s: %v", path, err)
			continue
		}
		data = migrateLegacyConfigYAML(sourcePath, data)
		candidateData, err := yaml.Marshal(cfg)
		if err != nil {
			log.Printf("Warning: ignoring config drop-in %s because current config cannot be copied: %v", path, err)
			continue
		}
		candidate := DefaultApplicationConfig()
		if err := yaml.Unmarshal(candidateData, candidate); err != nil {
			log.Printf("Warning: ignoring config drop-in %s because current config cannot be copied: %v", path, err)
			continue
		}
		if err := applyConfigYAML(candidate, data, path); err != nil {
			log.Printf("Warning: ignoring invalid config drop-in %s: %v", path, err)
			continue
		}
		recordConfigValueSources(data, sourcePath, candidate)
		*cfg = *candidate
		log.Printf("Loaded config drop-in: %s", filepath.Join(dropInDir, name))
	}
	return nil
}

func loadBrandingDropIn(cfg *ApplicationConfig, configDir string) error {
	return loadConfigDropIns(cfg, configDropInDirectory(configDir))
}

func setConfigPath(root map[string]interface{}, value interface{}, path ...string) {
	current := root
	for _, key := range path[:len(path)-1] {
		next, ok := current[key].(map[string]interface{})
		if !ok {
			next = map[string]interface{}{}
			current[key] = next
		}
		current = next
	}
	current[path[len(path)-1]] = value
}

func getConfigPath(root map[string]interface{}, path ...string) (interface{}, bool) {
	current := root
	for _, key := range path[:len(path)-1] {
		value, ok := current[key].(map[string]interface{})
		if !ok {
			return nil, false
		}
		current = value
	}
	value, ok := current[path[len(path)-1]]
	return value, ok
}

func mergeConfigMaps(lower, higher map[string]interface{}) map[string]interface{} {
	merged := make(map[string]interface{}, len(lower)+len(higher))
	for key, value := range lower {
		merged[key] = value
	}
	for key, value := range higher {
		lowerMap, lowerOK := merged[key].(map[string]interface{})
		higherMap, higherOK := value.(map[string]interface{})
		if lowerOK && higherOK {
			merged[key] = mergeConfigMaps(lowerMap, higherMap)
		} else {
			merged[key] = value
		}
	}
	return merged
}

func applyI2PEnvOverrides(cfg *ApplicationConfig) {
	if value, ok := os.LookupEnv("I2P_ENABLED"); ok {
		cfg.Server.I2P.Enabled = strings.EqualFold(strings.TrimSpace(value), "true") || strings.TrimSpace(value) == "1"
	}
}

// applyInitOnlyEnvOverrides applies environment values used only when the
// first server.yml is created. Existing config always takes precedence.
func applyInitOnlyEnvOverrides(cfg *ApplicationConfig) {
	if value := os.Getenv("APPLICATION_NAME"); value != "" {
		cfg.Server.Branding.Title = value
	}
	if value := os.Getenv("APPLICATION_TAGLINE"); value != "" {
		cfg.Server.Branding.Tagline = value
	}
}

// applyInitialConnectionEnvOverrides lets connection variables seed only a
// first-run installation; saveInitialApplicationConfig then persists their
// values in the owning config file or secrets file.
func applyInitialConnectionEnvOverrides(cfg *ApplicationConfig) {
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	databaseVariables := []string{"DB_TYPE", "DB_HOST", "DB_TOKEN", "DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD"}
	databaseDriver := normalizeDatabaseDriver(os.Getenv("DATABASE_DRIVER"))
	databaseType := normalizeDatabaseDriver(os.Getenv("DB_TYPE"))
	savedDatabaseURL := strings.TrimSpace(cfg.Server.Database.URL)
	if savedDatabaseURL != "" && databaseURL != "" && databaseURL != savedDatabaseURL {
		log.Printf("Warning: DATABASE_URL differs from the saved connection and is ignored")
	}
	if savedDatabaseURL == "" {
		if databaseURL != "" {
			cfg.Server.Database.URL = databaseURL
			if driver := databaseDriverFromURL(databaseURL); driver != "" {
				cfg.Server.Database.Driver = driver
			}
			ignored := setEnvNames(databaseVariables)
			if databaseDriver != "" && databaseDriver != cfg.Server.Database.Driver || databaseType != "" && databaseType != cfg.Server.Database.Driver {
				ignored = append(ignored, "DATABASE_DRIVER")
			}
			if len(ignored) > 0 {
				log.Printf("Warning: %s ignored because DATABASE_URL is set", strings.Join(ignored, ", "))
			}
		} else {
			if databaseType != "" {
				if databaseDriver != "" && databaseDriver != databaseType {
					log.Printf("Warning: DB_TYPE disagrees with DATABASE_DRIVER; DB_TYPE wins")
				}
				databaseDriver = databaseType
			}
			applyInitialDatabaseFieldEnvOverrides(&cfg.Server.Database, databaseDriver)
		}
	}
	cacheURL := strings.TrimSpace(os.Getenv("CACHE_URL"))
	savedCacheURL := strings.TrimSpace(cfg.Server.Cache.URL)
	cacheVariables := []string{"CACHE_TYPE", "CACHE_HOST", "CACHE_PORT", "CACHE_DB", "CACHE_USER", "CACHE_PASSWORD"}
	if savedCacheURL != "" {
		ignored := setEnvNames(cacheVariables)
		if cacheURL != "" && cacheURL != savedCacheURL {
			ignored = append([]string{"CACHE_URL"}, ignored...)
		}
		if len(ignored) > 0 {
			log.Printf("Warning: %s ignored because the saved cache URL takes precedence", strings.Join(ignored, ", "))
		}
	}
	if savedCacheURL == "" && cacheURL != "" {
		cfg.Server.Cache.URL = cacheURL
		if cacheType := cacheTypeFromURL(cacheURL); cacheType != "" {
			cfg.Server.Cache.Type = cacheType
		}
		if ignored := setEnvNames(cacheVariables); len(ignored) > 0 {
			log.Printf("Warning: %s ignored because CACHE_URL is set", strings.Join(ignored, ", "))
		}
	} else if savedCacheURL == "" {
		applyInitialCacheFieldEnvOverrides(&cfg.Server.Cache)
	}
	defaults := DefaultApplicationConfig()
	validateDatabaseDriver(&cfg.Server.Database, defaults.Server.Database.Driver)
	validateDatabaseCache(&cfg.Server.Database.Cache, defaults.Server.Database.Cache)
}

func warnIgnoredConnectionEnvOverrides(cfg *ApplicationConfig) {
	if value := strings.TrimSpace(os.Getenv("DATABASE_URL")); value != "" && value != strings.TrimSpace(cfg.Server.Database.URL) {
		log.Printf("Warning: DATABASE_URL differs from the saved connection and is ignored after first run")
	}
	if value := normalizeDatabaseDriver(os.Getenv("DATABASE_DRIVER")); value != "" && value != normalizeDatabaseDriver(cfg.Server.Database.Driver) {
		log.Printf("Warning: DATABASE_DRIVER differs from the saved connection and is ignored after first run")
	}
	databaseFields := make([]string, 0, 7)
	if value := normalizeDatabaseDriver(os.Getenv("DB_TYPE")); value != "" && value != normalizeDatabaseDriver(cfg.Server.Database.Driver) {
		databaseFields = append(databaseFields, "DB_TYPE")
	}
	if value := normalizeDatabaseDriver(os.Getenv("DATABASE_DRIVER")); value != "" && value != normalizeDatabaseDriver(cfg.Server.Database.Driver) {
		databaseFields = append(databaseFields, "DATABASE_DRIVER")
	}
	if host := strings.TrimSpace(os.Getenv("DB_HOST")); host != "" {
		wantURL := host
		if !strings.HasPrefix(strings.ToLower(host), "file:") && !filepath.IsAbs(host) && normalizeDatabaseDriver(cfg.Server.Database.Driver) == "libsql" {
			wantURL = "libsql://" + host
		}
		if wantURL != strings.TrimSpace(cfg.Server.Database.URL) {
			databaseFields = append(databaseFields, "DB_HOST")
		}
	}
	if value, ok := os.LookupEnv("DB_TOKEN"); ok && value != cfg.Server.Database.Token {
		databaseFields = append(databaseFields, "DB_TOKEN")
	}
	databaseFields = append(databaseFields, setEnvNames([]string{"DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD"})...)
	if len(databaseFields) > 0 {
		log.Printf("Warning: %s differ from or are ignored by the saved database connection after first run", strings.Join(databaseFields, ", "))
	}
	cacheURL := strings.TrimSpace(os.Getenv("CACHE_URL"))
	savedCacheURL := strings.TrimSpace(cfg.Server.Cache.URL)
	cacheFields := setEnvNames([]string{"CACHE_TYPE", "CACHE_HOST", "CACHE_PORT", "CACHE_DB", "CACHE_USER", "CACHE_PASSWORD"})
	if cacheURL != "" || savedCacheURL != "" {
		ignored := cacheFields
		if cacheURL != "" && cacheURL != savedCacheURL {
			ignored = append([]string{"CACHE_URL"}, ignored...)
		}
		if len(ignored) > 0 {
			log.Printf("Warning: %s differs from or is ignored by the saved cache connection after first run", strings.Join(ignored, ", "))
		}
	} else {
		for _, entry := range []struct {
			name  string
			value string
			saved string
		}{
			{"CACHE_TYPE", strings.TrimSpace(os.Getenv("CACHE_TYPE")), strings.TrimSpace(cfg.Server.Cache.Type)},
			{"CACHE_HOST", strings.TrimSpace(os.Getenv("CACHE_HOST")), strings.TrimSpace(cfg.Server.Cache.Host)},
			{"CACHE_PORT", strings.TrimSpace(os.Getenv("CACHE_PORT")), strconv.Itoa(cfg.Server.Cache.Port)},
			{"CACHE_DB", strings.TrimSpace(os.Getenv("CACHE_DB")), strconv.Itoa(cfg.Server.Cache.DB)},
			{"CACHE_USER", strings.TrimSpace(os.Getenv("CACHE_USER")), cfg.Server.Cache.Username},
			{"CACHE_PASSWORD", os.Getenv("CACHE_PASSWORD"), cfg.Server.Cache.Password},
		} {
			if entry.value != "" && entry.value != entry.saved {
				log.Printf("Warning: %s differs from the saved connection and is ignored after first run", entry.name)
			}
		}
	}
}

func setEnvNames(names []string) []string {
	var set []string
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok && value != "" {
			set = append(set, name)
		}
	}
	return set
}

func applyInitialDatabaseFieldEnvOverrides(database *DatabaseConfig, deprecatedDriver string) {
	driver := deprecatedDriver
	if value := normalizeDatabaseDriver(os.Getenv("DB_TYPE")); value != "" {
		driver = value
	}
	if driver != "" {
		database.Driver = driver
	}
	host := strings.TrimSpace(os.Getenv("DB_HOST"))
	if host != "" {
		if strings.HasPrefix(strings.ToLower(host), "file:") || filepath.IsAbs(host) {
			database.URL = host
			database.Driver = "sqlite"
		} else if driver == "libsql" {
			database.URL = "libsql://" + host
		} else if driver == "" {
			log.Printf("ERROR: DB_TYPE is required for a non-SQLite DB_HOST; set DB_TYPE or use a DATABASE_URL")
			database.Driver = "libsql"
			database.URL = "libsql://"
		}
	}
	unsupported := setEnvNames([]string{"DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD"})
	if len(unsupported) > 0 {
		log.Printf("Warning: %s ignored because no supported database driver uses them", strings.Join(unsupported, ", "))
	}
	if database.Driver == "libsql" {
		if token, ok := os.LookupEnv("DB_TOKEN"); ok {
			database.Token = token
		}
	} else if token := strings.TrimSpace(os.Getenv("DB_TOKEN")); token != "" {
		log.Printf("Warning: DB_TOKEN ignored because it is used only with libsql")
	}
}

func applyInitialCacheFieldEnvOverrides(cache *CacheConfig) {
	typeValue := strings.ToLower(strings.TrimSpace(os.Getenv("CACHE_TYPE")))
	host := strings.TrimSpace(os.Getenv("CACHE_HOST"))
	if typeValue != "" {
		switch typeValue {
		case "valkey", "redis", "memory", "none":
			cache.Type = typeValue
		default:
			log.Printf("Warning: invalid CACHE_TYPE; using the default cache type")
		}
	} else if host != "" {
		cache.Type = "valkey"
	}
	if host != "" {
		if strings.HasPrefix(host, "unix://") {
			cache.URL = host
			cache.Type = "valkey"
		} else {
			cache.Host = host
		}
	}
	for _, entry := range []struct {
		name string
		dst  *int
	}{
		{"CACHE_PORT", &cache.Port},
		{"CACHE_DB", &cache.DB},
	} {
		if raw := strings.TrimSpace(os.Getenv(entry.name)); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 0 {
				log.Printf("Warning: invalid %s; using the default cache setting", entry.name)
				continue
			}
			*entry.dst = value
		}
	}
	if value, ok := os.LookupEnv("CACHE_USER"); ok {
		cache.Username = value
	}
	if value, ok := os.LookupEnv("CACHE_PASSWORD"); ok {
		cache.Password = value
	}
}

func normalizeDatabaseDriver(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "sqlite", "sqlite2", "sqlite3":
		return "sqlite"
	case "libsql", "turso":
		return "libsql"
	default:
		return ""
	}
}

func applyEnvironmentReferences(cfg *ApplicationConfig) {
	if cfg == nil {
		return
	}
	resolveEnvironmentReferences(reflect.ValueOf(cfg).Elem())
	if strings.TrimSpace(cfg.Server.Database.URL) != "" {
		if driver := databaseDriverFromURL(cfg.Server.Database.URL); driver != "" {
			cfg.Server.Database.Driver = driver
		}
	}
	if cacheType := cacheTypeFromURL(cfg.Server.Cache.URL); cacheType != "" {
		cfg.Server.Cache.Type = cacheType
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(cfg.Server.Cache.URL)), "rediss://") {
			cfg.Server.Cache.TLS = true
		}
	}
}

func resolveEnvironmentReferences(value reflect.Value) {
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			return
		}
		resolveEnvironmentReferences(value.Elem())
	case reflect.Interface:
		if value.IsNil() || !value.CanSet() {
			return
		}
		inner := value.Elem()
		if inner.Kind() == reflect.String {
			value.Set(reflect.ValueOf(expandEnvironmentReferences(inner.String())))
			return
		}
		copy := reflect.New(inner.Type()).Elem()
		copy.Set(inner)
		resolveEnvironmentReferences(copy)
		value.Set(copy)
	case reflect.Struct:
		for index := 0; index < value.NumField(); index++ {
			field := value.Field(index)
			if field.CanSet() {
				resolveEnvironmentReferences(field)
			}
		}
	case reflect.Map:
		if value.IsNil() {
			return
		}
		iterator := value.MapRange()
		for iterator.Next() {
			item := reflect.New(value.Type().Elem()).Elem()
			item.Set(iterator.Value())
			resolveEnvironmentReferences(item)
			value.SetMapIndex(iterator.Key(), item)
		}
	case reflect.Slice, reflect.Array:
		for index := 0; index < value.Len(); index++ {
			resolveEnvironmentReferences(value.Index(index))
		}
	case reflect.String:
		if value.CanSet() {
			value.SetString(expandEnvironmentReferences(value.String()))
		}
	}
}

func expandEnvironmentReferences(value string) string {
	return envReferencePattern.ReplaceAllStringFunc(value, func(reference string) string {
		matches := envReferencePattern.FindStringSubmatch(reference)
		if len(matches) != 3 {
			return reference
		}
		if replacement, ok := os.LookupEnv(matches[1]); ok {
			return replacement
		}
		return matches[2]
	})
}

func databaseDriverFromURL(value string) string {
	scheme, _, ok := strings.Cut(strings.ToLower(strings.TrimSpace(value)), "://")
	if !ok {
		return "sqlite"
	}
	switch scheme {
	case "libsql", "https", "http":
		return "libsql"
	case "file":
		return "sqlite"
	default:
		return ""
	}
}

func cacheTypeFromURL(value string) string {
	scheme, _, ok := strings.Cut(strings.ToLower(strings.TrimSpace(value)), "://")
	if !ok {
		return ""
	}
	switch scheme {
	case "valkey", "unix":
		return "valkey"
	case "redis", "rediss":
		return "redis"
	default:
		return ""
	}
}

// ensureEncryptionKey generates and assigns a random AES-256-GCM key
// (server.security.encryption_key) the first time server.yml is created or
// loaded without one already set, per PART 15 "Provider Credential
// Storage" (DNS-01 credentials must be encrypted at rest) and
// backend-rules.md's AES-256-GCM at-rest requirement. Returns true if a key
// was generated, so the caller knows to persist it.
func ensureEncryptionKey(cfg *ApplicationConfig) (bool, error) {
	changed := false
	if cfg.Server.Security.EncryptionKey == "" {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return false, fmt.Errorf("generate server.security.encryption_key: %w", err)
		}
		cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(key)
		changed = true
	}
	if cfg.Server.Security.EncryptionKeyVersion == 0 {
		cfg.Server.Security.EncryptionKeyVersion = 1
		changed = true
	}
	return changed, nil
}

// ensureOperatorToken generates and assigns the global operator token
// (server.token) the first time server.yml is created or loaded without one
// already set, per AI.md PART 8 "server.token". The token gates destructive
// operator-only actions (AI.md PART 21 "Restore Authorization"). Returns
// true if a token was generated, so the caller knows to persist it.
func ensureOperatorToken(cfg *ApplicationConfig) (bool, error) {
	if cfg.Server.Token != "" {
		return false, nil
	}
	token, err := randomBase62Token("adm_")
	if err != nil {
		return false, fmt.Errorf("generate server.token: %w", err)
	}
	cfg.Server.Token = token
	return true, nil
}

func validOperatorToken(token string) bool {
	if len(token) != len("adm_")+32 || !strings.HasPrefix(token, "adm_") {
		return false
	}
	for _, char := range token[len("adm_"):] {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') {
			return false
		}
	}
	return true
}

func ensureMetricsTokens(cfg *ApplicationConfig) (bool, error) {
	changed := false
	if cfg.Server.Metrics.Prometheus.Token == "" {
		token, err := randomBase62Token("mtr_")
		if err != nil {
			return changed, fmt.Errorf("generate prometheus metrics token: %w", err)
		}
		cfg.Server.Metrics.Prometheus.Token = token
		changed = true
	}
	if cfg.Server.Metrics.Grafana.Token == "" {
		token, err := randomBase62Token("mtr_")
		if err != nil {
			return changed, fmt.Errorf("generate grafana metrics token: %w", err)
		}
		cfg.Server.Metrics.Grafana.Token = token
		changed = true
	}
	if cfg.Server.Metrics.Loki.Token.Pull == "" {
		token, err := randomBase62Token("mtr_")
		if err != nil {
			return changed, fmt.Errorf("generate loki metrics token: %w", err)
		}
		cfg.Server.Metrics.Loki.Token.Pull = token
		changed = true
	}
	return changed, nil
}

func missingMetricsTokenPaths(cfg *ApplicationConfig) []string {
	missing := make([]string, 0, 3)
	if cfg.Server.Metrics.Prometheus.Token == "" {
		missing = append(missing, "metrics.prometheus.token")
	}
	if cfg.Server.Metrics.Grafana.Token == "" {
		missing = append(missing, "metrics.grafana.token")
	}
	if cfg.Server.Metrics.Loki.Token.Pull == "" {
		missing = append(missing, "metrics.loki.token.pull")
	}
	return missing
}

func ensureWebhookSigningSecrets(cfg *ApplicationConfig) ([]string, error) {
	generated := make([]string, 0)
	roles := []struct {
		name string
		cfg  *ContactRoleConfig
	}{
		{"admin", &cfg.Server.Contact.Admin},
		{"security", &cfg.Server.Contact.Security},
		{"abuse", &cfg.Server.Contact.Abuse},
		{"general", &cfg.Server.Contact.General},
	}
	for _, role := range roles {
		transports := make([]string, 0, len(role.cfg.Webhooks))
		for transport, endpoint := range role.cfg.Webhooks {
			if strings.HasSuffix(transport, "_secret") || strings.TrimSpace(endpoint) == "" {
				continue
			}
			transports = append(transports, transport)
		}
		sort.Strings(transports)
		for _, transport := range transports {
			secretKey := transport + "_secret"
			if strings.TrimSpace(role.cfg.Webhooks[secretKey]) != "" {
				continue
			}
			secretBytes := make([]byte, 32)
			if _, err := rand.Read(secretBytes); err != nil {
				return nil, fmt.Errorf("generate server.contact.%s.webhooks.%s: %w", role.name, secretKey, err)
			}
			role.cfg.Webhooks[secretKey] = base64.RawURLEncoding.EncodeToString(secretBytes)
			generated = append(generated, "server.contact."+role.name+".webhooks."+secretKey)
		}
	}
	return generated, nil
}

func randomBase62Token(prefix string) (string, error) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	out := make([]byte, 0, 32)
	buf := make([]byte, 1)
	for len(out) < 32 {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		if buf[0] >= 248 {
			continue
		}
		out = append(out, alphabet[buf[0]%62])
	}
	return prefix + string(out), nil
}

// applySMTPEnvOverrides applies SMTP_* environment variable overrides on
// top of whatever was loaded from server.yml, per AI.md PART 17
// "Environment Variable Priority" - useful for containers. Only variables
// that are actually set override the config value.
func applySMTPEnvOverrides(cfg *ApplicationConfig) {
	if v := os.Getenv("SMTP_HOST"); v != "" {
		cfg.Server.Notifications.Email.SMTP.Host = v
	}
	if v := os.Getenv("SMTP_PORT"); v != "" {
		if port, err := strconv.Atoi(v); err == nil {
			cfg.Server.Notifications.Email.SMTP.Port = port
		}
	}
	if v := os.Getenv("SMTP_USERNAME"); v != "" {
		cfg.Server.Notifications.Email.SMTP.Username = v
	}
	if v := os.Getenv("SMTP_PASSWORD"); v != "" {
		cfg.Server.Notifications.Email.SMTP.Password = v
	}
	if v := os.Getenv("SMTP_TLS"); v != "" {
		cfg.Server.Notifications.Email.SMTP.TLS = v
	}
	if v := os.Getenv("SMTP_FROM_NAME"); v != "" {
		cfg.Server.Notifications.Email.From.Name = v
	}
	if v := os.Getenv("SMTP_FROM_EMAIL"); v != "" {
		cfg.Server.Notifications.Email.From.Email = v
	}
}

// NormalizeBaseURL validates and canonicalizes an external URL path prefix.
// Empty input and the root path both resolve to "/"; other valid paths have
// no trailing slash.
func NormalizeBaseURL(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || value == "/" {
		return "/", true
	}
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.ContainsAny(value, "?#\\") {
		return "", false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return "", false
	}
	for _, segment := range strings.Split(decoded, "/") {
		if segment == "." || segment == ".." {
			return "", false
		}
	}
	cleaned := pathpkg.Clean(value)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	return cleaned, true
}

// migrateYamlToYml migrates config from .yaml to .yml extension
func migrateYamlToYml(path string) string {
	// If path ends with .yaml, check if we need to migrate
	if strings.HasSuffix(path, ".yaml") {
		ymlPath := strings.TrimSuffix(path, ".yaml") + ".yml"
		// If .yml doesn't exist but .yaml does, rename
		if _, err := os.Stat(ymlPath); os.IsNotExist(err) {
			if _, err := os.Stat(path); err == nil {
				if err := os.Rename(path, ymlPath); err == nil {
					fmt.Printf("Migrated config from %s to %s\n", path, ymlPath)
				}
			}
		}
		return ymlPath
	}
	// If path ends with .yml, check for .yaml to migrate
	if strings.HasSuffix(path, ".yml") {
		yamlPath := strings.TrimSuffix(path, ".yml") + ".yaml"
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if _, err := os.Stat(yamlPath); err == nil {
				if err := os.Rename(yamlPath, path); err == nil {
					fmt.Printf("Migrated config from %s to %s\n", yamlPath, path)
				}
			}
		}
	}
	return path
}

// Get returns the current configuration
func GetApplicationConfig() *ApplicationConfig {
	mu.RLock()
	defer mu.RUnlock()
	if current == nil {
		return DefaultApplicationConfig()
	}
	return current
}

// Sanitized returns a copy of the config with sensitive values redacted,
// safe to expose via /debug/config. Only debug-gated callers should use this.
func GetSanitizedApplicationConfig() *ApplicationConfig {
	cfg := *GetApplicationConfig()
	if len(cfg.Server.SSL.LetsEncrypt.DNSCredentials) > 0 {
		redacted := make(map[string]string, len(cfg.Server.SSL.LetsEncrypt.DNSCredentials))
		for name := range cfg.Server.SSL.LetsEncrypt.DNSCredentials {
			redacted[name] = redactedValue
		}
		cfg.Server.SSL.LetsEncrypt.DNSCredentials = redacted
	}
	if cfg.Server.Security.EncryptionKey != "" {
		cfg.Server.Security.EncryptionKey = redactedValue
	}
	if cfg.Server.Database.URL != "" {
		cfg.Server.Database.URL = redactedValue
	}
	if cfg.Server.Database.Token != "" {
		cfg.Server.Database.Token = redactedValue
	}
	if cfg.Server.Cache.URL != "" {
		cfg.Server.Cache.URL = redactedValue
	}
	if cfg.Server.Cache.Password != "" {
		cfg.Server.Cache.Password = redactedValue
	}
	if cfg.Server.Backup.EncryptionPassword != "" {
		cfg.Server.Backup.EncryptionPassword = redactedValue
	}
	if cfg.Data.CVE.APIKey != "" {
		cfg.Data.CVE.APIKey = redactedValue
	}
	if cfg.Server.CVE.APIKey != "" {
		cfg.Server.CVE.APIKey = redactedValue
	}
	if cfg.Server.Notifications.Email.SMTP.Password != "" {
		cfg.Server.Notifications.Email.SMTP.Password = redactedValue
	}
	if cfg.Server.Token != "" {
		cfg.Server.Token = redactedValue
	}
	if cfg.Server.Pages.Contact.CaptchaSecretKey != "" {
		cfg.Server.Pages.Contact.CaptchaSecretKey = redactedValue
	}
	if cfg.Server.Metrics.Prometheus.Token != "" {
		cfg.Server.Metrics.Prometheus.Token = redactedValue
	}
	if cfg.Server.Metrics.Grafana.Token != "" {
		cfg.Server.Metrics.Grafana.Token = redactedValue
	}
	if cfg.Server.Metrics.Loki.Token.Pull != "" {
		cfg.Server.Metrics.Loki.Token.Pull = redactedValue
	}
	if cfg.Server.Metrics.Loki.Token.Push != "" {
		cfg.Server.Metrics.Loki.Token.Push = redactedValue
	}
	if cfg.Server.Metrics.Loki.Username != "" {
		cfg.Server.Metrics.Loki.Username = redactedValue
	}
	if cfg.Server.Metrics.Loki.Password != "" {
		cfg.Server.Metrics.Loki.Password = redactedValue
	}
	redactContactWebhooks(&cfg.Server.Contact)
	return &cfg
}

func redactContactWebhooks(contact *ContactConfig) {
	if contact.Admin.Email != "" {
		contact.Admin.Email = redactedValue
	}
	for _, role := range []*ContactRoleConfig{
		&contact.Admin, &contact.Security, &contact.Abuse, &contact.General,
	} {
		if len(role.Webhooks) == 0 {
			continue
		}
		redacted := make(map[string]string, len(role.Webhooks))
		for name, value := range role.Webhooks {
			if value != "" {
				redacted[name] = redactedValue
			} else {
				redacted[name] = ""
			}
		}
		role.Webhooks = redacted
	}
}

// redactedValue replaces a sensitive config value in sanitized output.
const redactedValue = "xxxxx"

// Save saves the specified configuration to the specified path
func SaveApplicationConfig(path string, cfg *ApplicationConfig) error {
	mu.Lock()
	defer mu.Unlock()
	if cfg == nil {
		return fmt.Errorf("configuration is nil")
	}
	if path == "" {
		path = configPath
	}
	var err error
	if persistedConfig == nil || path != configPath {
		err = saveConfig(cfg, path)
	} else {
		err = saveConfigChanges(persistedConfig, cfg, path)
	}
	if err != nil {
		return err
	}
	if path != configPath {
		configSources = make(map[string]configValueSource)
	}
	configPath = path
	current = cfg
	persistedConfig = cloneApplicationConfig(cfg)
	pruneConfigValueSources(cfg)
	return nil
}

// SaveCurrent saves the current configuration to file
func SaveCurrentApplicationConfig() error {
	mu.Lock()
	defer mu.Unlock()
	if current == nil || configPath == "" {
		return fmt.Errorf("no configuration loaded")
	}
	if err := saveConfigChanges(persistedConfig, current, configPath); err != nil {
		return err
	}
	persistedConfig = cloneApplicationConfig(current)
	pruneConfigValueSources(current)
	return nil
}

// Update updates the configuration and saves it
func UpdateApplicationConfig(cfg *ApplicationConfig) error {
	mu.Lock()
	defer mu.Unlock()
	if configPath != "" {
		if err := saveConfigChanges(persistedConfig, cfg, configPath); err != nil {
			return err
		}
	}
	current = cfg
	persistedConfig = cloneApplicationConfig(cfg)
	pruneConfigValueSources(cfg)
	return nil
}

func saveConfigChanges(previous, next *ApplicationConfig, path string) error {
	if previous == nil || next == nil {
		return saveConfig(next, path)
	}
	previousRoot, err := canonicalConfigNode(previous)
	if err != nil {
		return err
	}
	nextRoot, err := canonicalConfigNode(next)
	if err != nil {
		return err
	}
	paths := make([][]string, 0)
	collectYAMLLeafPaths(previousRoot, nil, &paths)
	collectYAMLLeafPaths(nextRoot, nil, &paths)
	updates := make(map[string]map[string][]string)
	secretChanged := false
	seen := make(map[string]bool)
	for _, parts := range paths {
		key := strings.Join(parts, ".")
		if seen[key] {
			continue
		}
		seen[key] = true
		before := yamlNodeAtPath(previousRoot, parts)
		after := yamlNodeAtPath(nextRoot, parts)
		if yamlNodeFingerprint(before) == yamlNodeFingerprint(after) {
			continue
		}
		if isSecretConfigValue(key, after) {
			secretChanged = true
			continue
		}
		target := path
		if source, ok := configSources[key]; ok {
			target = source.file
		}
		if updates[target] == nil {
			updates[target] = make(map[string][]string)
		}
		updates[target][key] = parts
	}
	if secretChanged {
		if err := saveSecrets(filepath.Join(filepath.Dir(path), "secrets.yml"), next); err != nil {
			return fmt.Errorf("failed to save secrets: %w", err)
		}
	}
	targets := make([]string, 0, len(updates))
	for target := range updates {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	for _, target := range targets {
		if err := writeConfigSourceChanges(target, updates[target], nextRoot); err != nil {
			return err
		}
	}
	return nil
}

func canonicalConfigNode(cfg *ApplicationConfig) (*yaml.Node, error) {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if len(document.Content) == 0 {
		return nil, fmt.Errorf("configuration has no YAML document")
	}
	canonicalizeRuntimeConfigNode(document.Content[0])
	return document.Content[0], nil
}

func isSecretConfigPath(path string) bool {
	switch path {
	case "server.token", "security.encryption_key", "security.encryption_key_version",
		"notify.email.smtp_password", "cache.password",
		"db.password", "db.token", "page.contact.captcha_secret_key",
		"ssl.letsencrypt.dns_credentials", "data.cve.api_key", "backup.encryption.password",
		"metrics.prometheus.token", "metrics.grafana.token", "metrics.loki.token.pull",
		"metrics.loki.token.push", "metrics.loki.username", "metrics.loki.password",
		"metrics.auth.tokens.prometheus", "metrics.auth.tokens.grafana",
		"metrics.auth.tokens.loki", "log.loki.auth_bearer_token":
		return true
	}
	return strings.HasPrefix(path, "contact.admin.webhooks_") ||
		strings.HasPrefix(path, "contact.security.webhooks_") ||
		strings.HasPrefix(path, "contact.abuse.webhooks_") ||
		strings.HasPrefix(path, "contact.general.webhooks_") ||
		strings.HasPrefix(path, "contact.admin.webhooks.") ||
		strings.HasPrefix(path, "contact.security.webhooks.") ||
		strings.HasPrefix(path, "contact.abuse.webhooks.") ||
		strings.HasPrefix(path, "contact.general.webhooks.") ||
		strings.HasPrefix(path, "ssl.letsencrypt.dns_credentials.")
}

func writeConfigSourceChanges(path string, changes map[string][]string, values *yaml.Node) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("cannot write configuration source %s: not a regular file", path)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("cannot inspect configuration source %s: %w", path, err)
	}
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	var sourceData []byte
	if err == nil {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("cannot read configuration source %s: %w", path, readErr)
		}
		sourceData = data
		var document yaml.Node
		if parseErr := yaml.Unmarshal(data, &document); parseErr != nil || len(document.Content) == 0 {
			if parseErr == nil {
				parseErr = fmt.Errorf("empty YAML document")
			}
			return fmt.Errorf("cannot update configuration source %s: %w", path, parseErr)
		}
		root = document.Content[0]
	}
	sourceBaseData := append([]byte(nil), sourceData...)
	sourceBaseRoot := cloneYAMLNode(root)
	keys := make([]string, 0, len(changes))
	updatedSources := make(map[string]configValueSource, len(changes))
	removedSources := make([]string, 0)
	requiresEncoding := false
	for key := range changes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts := changes[key]
		value := yamlNodeAtPath(values, parts)
		yamlPath := parts
		if source, ok := configSources[key]; ok && source.file == path && len(source.yamlPath) > 0 {
			yamlPath = source.yamlPath
		}
		if requiresEncoding {
			if value == nil {
				removeYAMLPath(root, yamlPath)
				removedSources = append(removedSources, key)
				continue
			}
			setYAMLPath(root, yamlPath, cloneYAMLNode(value))
			updatedSources[key] = configValueSource{file: path, value: yamlConfigValueFingerprint(value), yamlPath: append([]string(nil), yamlPath...)}
			continue
		}
		if value == nil {
			updated, ok, removeErr := removeYAMLSourcePath(sourceData, root, yamlPath)
			if removeErr != nil {
				return fmt.Errorf("cannot update configuration source %s: %w", path, removeErr)
			}
			if ok {
				sourceData = updated
				var document yaml.Node
				if err := yaml.Unmarshal(sourceData, &document); err != nil || len(document.Content) == 0 {
					if err == nil {
						err = fmt.Errorf("empty YAML document")
					}
					return fmt.Errorf("cannot update configuration source %s: %w", path, err)
				}
				root = document.Content[0]
			} else {
				removeYAMLPath(root, yamlPath)
				requiresEncoding = true
			}
			removedSources = append(removedSources, key)
			continue
		}
		updated, ok, patchErr := setYAMLSourcePath(sourceData, root, yamlPath, value)
		if patchErr != nil {
			return fmt.Errorf("cannot update configuration source %s: %w", path, patchErr)
		}
		if ok {
			sourceData = updated
			var document yaml.Node
			if err := yaml.Unmarshal(sourceData, &document); err != nil || len(document.Content) == 0 {
				if err == nil {
					err = fmt.Errorf("empty YAML document")
				}
				return fmt.Errorf("cannot update configuration source %s: %w", path, err)
			}
			root = document.Content[0]
			updatedSources[key] = configValueSource{file: path, value: yamlConfigValueFingerprint(value), yamlPath: append([]string(nil), yamlPath...)}
			continue
		}
		setYAMLPath(root, yamlPath, cloneYAMLNode(value))
		updatedSources[key] = configValueSource{file: path, value: yamlConfigValueFingerprint(value), yamlPath: append([]string(nil), yamlPath...)}
		requiresEncoding = true
	}
	if !requiresEncoding {
		if err := writePrivateConfigFile(path, sourceData); err != nil {
			return fmt.Errorf("cannot write configuration source %s: %w", path, err)
		}
		for key, source := range updatedSources {
			configSources[key] = source
		}
		for _, key := range removedSources {
			delete(configSources, key)
		}
		return nil
	}
	output, preserved, rewriteErr := rewriteYAMLSourceDiff(sourceBaseData, sourceBaseRoot, root)
	if rewriteErr != nil {
		return fmt.Errorf("cannot patch configuration source %s: %w", path, rewriteErr)
	}
	if !preserved {
		return fmt.Errorf("cannot update configuration source %s without changing unrelated YAML bytes", path)
	}
	if err := writePrivateConfigFile(path, output); err != nil {
		return fmt.Errorf("cannot write configuration source %s: %w", path, err)
	}
	for _, key := range removedSources {
		delete(configSources, key)
	}
	for key, source := range updatedSources {
		configSources[key] = source
	}
	return nil
}

func replaceYAMLScalarText(data []byte, existing, replacement *yaml.Node) ([]byte, bool, error) {
	if existing.Line < 1 || existing.Column < 1 {
		return data, false, nil
	}
	if existing.Kind == yaml.ScalarNode && existing.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return replaceYAMLBlockScalarText(data, existing, replacement)
	}
	updated, ok := replaceYAMLNodeText(data, existing, replacement)
	return updated, ok, nil
}

func replaceYAMLBlockScalarText(data []byte, existing, replacement *yaml.Node) ([]byte, bool, error) {
	headerStart, headerEnd := yamlLineOffsets(data, existing.Line)
	valueStart := existing.Column - 1
	if headerStart < 0 || headerEnd < headerStart || valueStart < 0 || valueStart >= headerEnd-headerStart {
		return data, false, nil
	}
	header := data[headerStart:headerEnd]
	if len(header) > 0 && header[len(header)-1] == '\r' {
		header = header[:len(header)-1]
	}
	headerIndent := 0
	for headerIndent < len(header) && (header[headerIndent] == ' ' || header[headerIndent] == '\t') {
		headerIndent++
	}
	if valueStart < headerIndent {
		return data, false, nil
	}
	markerEnd := valueStart
	for markerEnd < len(header) && header[markerEnd] != ' ' && header[markerEnd] != '\t' && header[markerEnd] != '#' {
		markerEnd++
	}
	if markerEnd == valueStart {
		return data, false, nil
	}
	encoded, err := encodeYAMLNode(replacement)
	if err != nil {
		return data, false, err
	}
	encodedLines := strings.Split(strings.TrimSuffix(strings.TrimSuffix(encoded, "\n"), "\r"), "\n")
	if len(encodedLines) == 0 || encodedLines[0] == "" {
		return data, false, nil
	}
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	newHeader := make([]byte, 0, len(header)+len(encodedLines[0]))
	newHeader = append(newHeader, header[:valueStart]...)
	newHeader = append(newHeader, encodedLines[0]...)
	newHeader = append(newHeader, header[markerEnd:]...)
	var newBlock bytes.Buffer
	newBlock.Write(newHeader)
	headerHasNewline := headerEnd < len(data) && (data[headerEnd] == '\n' || data[headerEnd] == '\r' && headerEnd+1 < len(data) && data[headerEnd+1] == '\n')
	if len(encodedLines) > 1 || headerHasNewline {
		newBlock.WriteString(newline)
	}
	for _, line := range encodedLines[1:] {
		if line != "" {
			newBlock.Write(bytes.Repeat([]byte(" "), headerIndent))
		}
		newBlock.WriteString(line)
		newBlock.WriteString(newline)
	}
	var bodyEnd int
	foundBodyEnd := false
	for lineNumber := existing.Line + 1; ; lineNumber++ {
		lineStart, lineEnd := yamlLineOffsets(data, lineNumber)
		if lineStart < 0 {
			bodyEnd = len(data)
			foundBodyEnd = true
			break
		}
		content := data[lineStart:lineEnd]
		if len(content) > 0 && content[len(content)-1] == '\r' {
			content = content[:len(content)-1]
		}
		indent := 0
		for indent < len(content) && (content[indent] == ' ' || content[indent] == '\t') {
			indent++
		}
		if indent < len(content) && indent <= headerIndent {
			bodyEnd = lineStart
			foundBodyEnd = true
			break
		}
	}
	if !foundBodyEnd {
		return data, false, nil
	}
	updated := make([]byte, 0, len(data)+newBlock.Len()-(bodyEnd-headerStart))
	updated = append(updated, data[:headerStart]...)
	updated = append(updated, newBlock.Bytes()...)
	updated = append(updated, data[bodyEnd:]...)
	return updated, true, nil
}

func replaceYAMLNodeText(data []byte, existing, replacement *yaml.Node) ([]byte, bool) {
	if existing == nil || replacement == nil || existing.Line < 1 || existing.Column < 1 {
		return data, false
	}
	if (existing.Kind == yaml.MappingNode || existing.Kind == yaml.SequenceNode) && existing.Style&yaml.FlowStyle != 0 {
		lineStart, _ := yamlLineOffsets(data, existing.Line)
		if lineStart < 0 {
			return data, false
		}
		start := lineStart + existing.Column - 1
		end, ok := yamlFlowCollectionEnd(data, start)
		if !ok {
			return data, false
		}
		replacement.Style |= yaml.FlowStyle
		encoded, err := encodeYAMLNode(replacement)
		if err != nil {
			return data, false
		}
		updated := make([]byte, 0, len(data)+len(encoded)-(end-start))
		updated = append(updated, data[:start]...)
		updated = append(updated, encoded...)
		updated = append(updated, data[end:]...)
		return updated, true
	}
	start, end := yamlLineOffsets(data, existing.Line)
	if start < 0 || end < start {
		return data, false
	}
	line := data[start:end]
	valueStart := existing.Column - 1
	if valueStart < 0 || valueStart >= len(line) {
		return data, false
	}
	encoded, err := encodeYAMLNode(replacement)
	if err != nil {
		return data, false
	}
	if strings.ContainsAny(encoded, "\r\n") {
		return data, false
	}
	contentEnd := len(line)
	if contentEnd > 0 && line[contentEnd-1] == '\r' {
		contentEnd--
	}
	content := line[:contentEnd]
	valueEnd := contentEnd
	comment := yamlInlineCommentOffset(content, valueStart)
	if comment >= 0 {
		valueEnd = comment
		for valueEnd > valueStart && (line[valueEnd-1] == ' ' || line[valueEnd-1] == '\t') {
			valueEnd--
		}
	} else {
		for valueEnd > valueStart && (line[valueEnd-1] == ' ' || line[valueEnd-1] == '\t') {
			valueEnd--
		}
	}
	updatedLine := make([]byte, 0, len(line)+len(encoded))
	updatedLine = append(updatedLine, line[:valueStart]...)
	updatedLine = append(updatedLine, encoded...)
	updatedLine = append(updatedLine, line[valueEnd:]...)
	updated := make([]byte, 0, len(data)+len(encoded))
	updated = append(updated, data[:start]...)
	updated = append(updated, updatedLine...)
	updated = append(updated, data[end:]...)
	return updated, true
}

func yamlFlowCollectionEnd(data []byte, start int) (int, bool) {
	if start < 0 || start >= len(data) || (data[start] != '{' && data[start] != '[') {
		return 0, false
	}
	stack := []byte{data[start]}
	var quote byte
	escaped := false
	comment := false
	scalarHasContent := false
	propertyToken := false
	propertyReady := false
	for index := start + 1; index < len(data); index++ {
		char := data[index]
		if comment {
			if char == '\n' {
				comment = false
			}
			continue
		}
		if quote == '"' {
			if escaped {
				escaped = false
				continue
			}
			if char == '\\' {
				escaped = true
				continue
			}
			if char == quote {
				quote = 0
			}
			continue
		}
		if quote == '\'' {
			if char == '\'' {
				if index+1 < len(data) && data[index+1] == '\'' {
					index++
				} else {
					quote = 0
				}
			}
			continue
		}
		if propertyToken {
			if char == ' ' || char == '\t' || char == '\r' || char == '\n' {
				propertyToken = false
				propertyReady = true
			}
			continue
		}
		if char == '#' && (index == start+1 || data[index-1] == ' ' || data[index-1] == '\t' || data[index-1] == '\n') {
			comment = true
			continue
		}
		if char == '"' || char == '\'' {
			if scalarHasContent && !propertyReady {
				continue
			}
			quote = char
			propertyReady = false
			continue
		}
		if (char == '!' || char == '&') && !scalarHasContent {
			propertyToken = true
			continue
		}
		if char == '{' || char == '[' {
			stack = append(stack, char)
			scalarHasContent = false
			propertyReady = false
			continue
		}
		if char == ',' || char == ':' {
			scalarHasContent = false
			propertyReady = false
			continue
		}
		if char != '}' && char != ']' {
			if char != ' ' && char != '\t' && char != '\r' && char != '\n' {
				scalarHasContent = true
				propertyReady = false
			}
			continue
		}
		if len(stack) == 0 || (char == '}' && stack[len(stack)-1] != '{') || (char == ']' && stack[len(stack)-1] != '[') {
			return 0, false
		}
		stack = stack[:len(stack)-1]
		scalarHasContent = true
		if len(stack) == 0 {
			return index + 1, true
		}
	}
	return 0, false
}

func encodeYAMLNode(value *yaml.Node) (string, error) {
	var output strings.Builder
	encoder := yaml.NewEncoder(&output)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	if err := encoder.Close(); err != nil {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(output.String(), "\n"), "\r"), nil
}

func yamlLineOffsets(data []byte, targetLine int) (int, int) {
	line, start := 1, 0
	for index, char := range data {
		if line == targetLine && char == '\n' {
			return start, index
		}
		if char == '\n' {
			line++
			start = index + 1
		}
	}
	if line == targetLine {
		return start, len(data)
	}
	return -1, -1
}

func yamlInlineCommentOffset(line []byte, start int) int {
	var quote byte
	escaped := false
	for index := start; index < len(line); index++ {
		char := line[index]
		if quote == '"' {
			if escaped {
				escaped = false
				continue
			}
			if char == '\\' {
				escaped = true
				continue
			}
			if char == '"' {
				quote = 0
			}
			continue
		}
		if quote == '\'' {
			if char == '\'' {
				if index+1 < len(line) && line[index+1] == '\'' {
					index++
				} else {
					quote = 0
				}
			}
			continue
		}
		if char == '"' || char == '\'' {
			quote = char
			continue
		}
		if char == '#' && (index == start || line[index-1] == ' ' || line[index-1] == '\t') {
			for index > start && (line[index-1] == ' ' || line[index-1] == '\t') {
				index--
			}
			return index
		}
	}
	return -1
}

func removeYAMLSourcePath(data []byte, root *yaml.Node, path []string) ([]byte, bool, error) {
	if len(path) == 0 {
		return data, false, nil
	}
	parent := yamlNodeAtPath(root, path[:len(path)-1])
	if parent == nil || parent.Kind != yaml.MappingNode {
		return data, false, nil
	}
	if parent.Style&yaml.FlowStyle != 0 {
		updated := cloneYAMLNode(parent)
		removeMappingValue(updated, path[len(path)-1])
		patched, ok := replaceYAMLNodeText(data, parent, updated)
		return patched, ok, nil
	}
	key := mappingKey(parent, path[len(path)-1])
	if key == nil || key.Line < 1 {
		return data, false, nil
	}
	start, end := yamlLineOffsets(data, key.Line)
	if start < 0 {
		return data, false, nil
	}
	lineStart := start
	for lineStart > 0 && data[lineStart-1] != '\n' {
		lineStart--
	}
	indent := 0
	for lineStart+indent < end && (data[lineStart+indent] == ' ' || data[lineStart+indent] == '\t') {
		indent++
	}
	endLine := key.Line
	for line := key.Line + 1; ; line++ {
		nextStart, nextEnd := yamlLineOffsets(data, line)
		if nextStart < 0 {
			break
		}
		content := data[nextStart:nextEnd]
		spaces := 0
		for spaces < len(content) && (content[spaces] == ' ' || content[spaces] == '\t') {
			spaces++
		}
		if spaces < len(content) && spaces <= indent {
			break
		}
		endLine = line
	}
	_, endOffset := yamlLineOffsets(data, endLine)
	if endOffset < len(data) && data[endOffset] == '\n' {
		endOffset++
	}
	return append(append([]byte(nil), data[:lineStart]...), data[endOffset:]...), true, nil
}

func mappingKey(node *yaml.Node, name string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == name {
			return node.Content[index]
		}
	}
	return nil
}

func setYAMLSourcePath(data []byte, root *yaml.Node, path []string, value *yaml.Node) ([]byte, bool, error) {
	if len(path) == 0 || value == nil {
		return data, false, nil
	}
	existing := yamlNodeAtPath(root, path)
	if existing != nil && existing.Kind == yaml.ScalarNode && value.Kind == yaml.ScalarNode {
		updated, ok, err := replaceYAMLScalarText(data, existing, value)
		if err != nil || ok {
			return updated, ok, err
		}
	}
	if existing != nil && existing.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
		updatedRoot := cloneYAMLNode(root)
		setYAMLPath(updatedRoot, path, cloneYAMLNode(value))
		updated, ok, err := rewriteYAMLSourceDiff(data, root, updatedRoot)
		return updated, ok, err
	}
	if existing != nil {
		return replaceYAMLSourceValueInPlace(data, root, path, value)
	}
	return appendYAMLSourcePath(data, root, path, value)
}

func replaceYAMLSourceValueInPlace(data []byte, root *yaml.Node, path []string, replacement *yaml.Node) ([]byte, bool, error) {
	existing := yamlNodeAtPath(root, path)
	if existing == nil || replacement == nil {
		return data, false, nil
	}
	if existing.Style&yaml.FlowStyle != 0 && (replacement.Kind == yaml.MappingNode || replacement.Kind == yaml.SequenceNode) {
		updated := cloneYAMLNode(replacement)
		updated.Style |= yaml.FlowStyle
		changed, ok := replaceYAMLNodeText(data, existing, updated)
		return changed, ok, nil
	}
	if existing.Kind != yaml.ScalarNode || (replacement.Kind != yaml.MappingNode && replacement.Kind != yaml.SequenceNode) || existing.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return data, false, nil
	}
	parent := yamlNodeAtPath(root, path[:len(path)-1])
	if parent == nil || parent.Kind != yaml.MappingNode {
		return data, false, nil
	}
	if parent.Style&yaml.FlowStyle != 0 {
		updated := cloneYAMLNode(replacement)
		updated.Style |= yaml.FlowStyle
		changed, ok := replaceYAMLNodeText(data, existing, updated)
		return changed, ok, nil
	}
	lineStart, lineEnd := yamlLineOffsets(data, existing.Line)
	valueStart := existing.Column - 1
	if lineStart < 0 || lineEnd < lineStart || valueStart < 0 || valueStart >= lineEnd-lineStart {
		return data, false, nil
	}
	line := data[lineStart:lineEnd]
	contentEnd := len(line)
	if contentEnd > 0 && line[contentEnd-1] == '\r' {
		contentEnd--
	}
	content := line[:contentEnd]
	if valueStart >= len(content) {
		return data, false, nil
	}
	commentStart := yamlInlineCommentOffset(content, valueStart)
	newHeader := append([]byte(nil), content[:valueStart]...)
	if commentStart >= 0 {
		newHeader = append(newHeader, content[commentStart:]...)
	} else {
		newHeader = bytes.TrimRight(newHeader, " \t")
	}
	indent := 0
	for indent < len(content) && (content[indent] == ' ' || content[indent] == '\t') {
		indent++
	}
	encoded, err := encodeYAMLNode(replacement)
	if err != nil {
		return data, false, err
	}
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	var replacementText bytes.Buffer
	replacementText.Write(newHeader)
	replacementText.WriteString(newline)
	for _, encodedLine := range strings.Split(encoded, "\n") {
		replacementText.Write(bytes.Repeat([]byte(" "), indent+2))
		replacementText.WriteString(encodedLine)
		replacementText.WriteString(newline)
	}
	end := lineEnd
	if end < len(data) && data[end] == '\n' {
		end++
	}
	updated := make([]byte, 0, len(data)+replacementText.Len()-(end-lineStart))
	updated = append(updated, data[:lineStart]...)
	updated = append(updated, replacementText.Bytes()...)
	updated = append(updated, data[end:]...)
	return updated, true, nil
}

func appendYAMLSourcePath(data []byte, root *yaml.Node, path []string, value *yaml.Node) ([]byte, bool, error) {
	for parentLength := len(path) - 1; parentLength >= 0; parentLength-- {
		parent := yamlNodeAtPath(root, path[:parentLength])
		if parent == nil || parent.Kind != yaml.MappingNode {
			continue
		}
		nested := cloneYAMLNode(value)
		for index := len(path) - 1; index > parentLength; index-- {
			mapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			appendMappingValue(mapping, path[index], nested)
			nested = mapping
		}
		updated, ok := appendYAMLSourceMappingEntry(data, root, path[:parentLength], path[parentLength], nested)
		return updated, ok, nil
	}
	return data, false, nil
}

func isSecretConfigValue(path string, value *yaml.Node) bool {
	if path == "db.url" || path == "cache.url" {
		return value != nil && value.Kind == yaml.ScalarNode && hasCredentialURL(value.Value)
	}
	return isSecretConfigPath(path)
}

type configSecretSourceMigration struct {
	path     string
	original []byte
	updated  []byte
	keys     []string
}

func prepareConfigSecretSourceMigrations(cfg *ApplicationConfig) ([]configSecretSourceMigration, error) {
	canonical, err := canonicalConfigNode(cfg)
	if err != nil {
		return nil, fmt.Errorf("cannot inspect configuration secrets: %w", err)
	}
	files := make(map[string]map[string][]string)
	for key, source := range configSources {
		value := yamlNodeAtPath(canonical, strings.Split(key, "."))
		if !isSecretConfigValue(key, value) || len(source.yamlPath) == 0 {
			continue
		}
		if files[source.file] == nil {
			files[source.file] = make(map[string][]string)
		}
		files[source.file][key] = source.yamlPath
	}
	for path, legacyPaths := range legacyDNSCredentialPaths {
		if files[path] == nil {
			files[path] = make(map[string][]string)
		}
		for key, yamlPath := range legacyPaths {
			files[path][key] = yamlPath
		}
	}
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	migrations := make([]configSecretSourceMigration, 0, len(paths))
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("cannot inspect secret source %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("cannot hand off secrets from %s: source is not a regular file", path)
		}
		original, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("cannot read secret source %s: %w", path, err)
		}
		var document yaml.Node
		if err := yaml.Unmarshal(original, &document); err != nil || len(document.Content) == 0 {
			if err == nil {
				err = fmt.Errorf("empty YAML document")
			}
			return nil, fmt.Errorf("cannot remove secrets from %s: %w", path, err)
		}
		keys := make([]string, 0, len(files[path]))
		for key := range files[path] {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		updated := append([]byte(nil), original...)
		root := document.Content[0]
		for _, key := range keys {
			var ok bool
			updated, ok, err = removeYAMLSourcePath(updated, root, files[path][key])
			if err != nil {
				return nil, fmt.Errorf("cannot remove secret %s from %s: %w", key, path, err)
			}
			if !ok {
				return nil, fmt.Errorf("cannot hand off secret %s from %s without changing unrelated YAML bytes", key, path)
			}
			if err := yaml.Unmarshal(updated, &document); err != nil || len(document.Content) == 0 {
				if err == nil {
					err = fmt.Errorf("empty YAML document")
				}
				return nil, fmt.Errorf("cannot remove secret from %s: %w", path, err)
			}
			root = document.Content[0]
		}
		migrations = append(migrations, configSecretSourceMigration{path: path, original: original, updated: updated, keys: keys})
	}
	return migrations, nil
}

func applyConfigSecretSourceMigrations(migrations []configSecretSourceMigration) error {
	for _, migration := range migrations {
		current, err := os.ReadFile(migration.path)
		if err != nil {
			return fmt.Errorf("cannot recheck secret source %s before hand-off: %w", migration.path, err)
		}
		if !bytes.Equal(current, migration.original) {
			return fmt.Errorf("cannot hand off secrets from %s: source changed after preflight", migration.path)
		}
	}
	changed := make([]configSecretSourceMigration, 0, len(migrations))
	for _, migration := range migrations {
		current, err := os.ReadFile(migration.path)
		if err != nil {
			return rollbackConfigSecretSources(changed, fmt.Errorf("cannot recheck secret source %s before hand-off: %w", migration.path, err))
		}
		if !bytes.Equal(current, migration.original) {
			return rollbackConfigSecretSources(changed, fmt.Errorf("cannot hand off secrets from %s: source changed after preflight", migration.path))
		}
		if err := writePrivateConfigFile(migration.path+".bak", migration.original); err != nil {
			return rollbackConfigSecretSources(changed, fmt.Errorf("cannot back up secret source %s: %w", migration.path, err))
		}
		changed = append(changed, migration)
		if err := writePrivateConfigFile(migration.path, migration.updated); err != nil {
			return rollbackConfigSecretSources(changed, fmt.Errorf("cannot remove secrets from source %s: %w", migration.path, err))
		}
	}
	for _, migration := range migrations {
		for _, key := range migration.keys {
			delete(configSources, key)
		}
	}
	return nil
}

func rollbackConfigSecretSources(migrations []configSecretSourceMigration, cause error) error {
	for index := len(migrations) - 1; index >= 0; index-- {
		migration := migrations[index]
		current, err := os.ReadFile(migration.path)
		if err == nil && bytes.Equal(current, migration.original) {
			continue
		}
		if err != nil {
			cause = errors.Join(cause, fmt.Errorf("cannot inspect secret source %s before restore: %w", migration.path, err))
			continue
		}
		if !bytes.Equal(current, migration.updated) {
			cause = errors.Join(cause, fmt.Errorf("cannot restore secret source %s: source changed during hand-off", migration.path))
			continue
		}
		if err := writePrivateConfigFile(migration.path, migration.original); err != nil {
			cause = errors.Join(cause, fmt.Errorf("cannot restore secret source %s: %w", migration.path, err))
		}
	}
	return cause
}

func restoreConfigFileIfUnchanged(path string, expected, data []byte, existed bool) error {
	current, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if os.IsNotExist(err) {
		if !existed {
			return nil
		}
		return fmt.Errorf("%s disappeared before rollback", path)
	}
	if existed && bytes.Equal(current, data) {
		return nil
	}
	if !bytes.Equal(current, expected) {
		return fmt.Errorf("%s changed during secret hand-off; preserving the newer file", path)
	}
	if existed {
		return writePrivateConfigFile(path, data)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func migrateConfigSecretsFromSources(cfg *ApplicationConfig) error {
	migrations, err := prepareConfigSecretSourceMigrations(cfg)
	if err != nil {
		return err
	}
	return applyConfigSecretSourceMigrations(migrations)
}

func setYAMLPath(root *yaml.Node, path []string, value *yaml.Node) {
	if len(path) == 0 {
		return
	}
	current := root
	for _, part := range path[:len(path)-1] {
		child := mappingValue(current, part)
		if child == nil || child.Kind != yaml.MappingNode {
			child = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			appendMappingValue(current, part, child)
		}
		current = child
	}
	name := path[len(path)-1]
	for index := 0; index+1 < len(current.Content); index += 2 {
		if current.Content[index].Value != name {
			continue
		}
		old := current.Content[index+1]
		value.HeadComment = old.HeadComment
		value.LineComment = old.LineComment
		value.FootComment = old.FootComment
		current.Content[index+1] = value
		return
	}
	appendMappingValue(current, name, value)
}

func removeYAMLPath(root *yaml.Node, path []string) {
	if len(path) == 0 {
		return
	}
	current := root
	for _, part := range path[:len(path)-1] {
		current = mappingValue(current, part)
		if current == nil {
			return
		}
	}
	removeMappingValue(current, path[len(path)-1])
}

func cloneYAMLNode(node *yaml.Node) *yaml.Node {
	data, err := yaml.Marshal(node)
	if err != nil {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	var clone yaml.Node
	if yaml.Unmarshal(data, &clone) != nil || len(clone.Content) == 0 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	return clone.Content[0]
}

// saveConfig writes configuration to a YAML file with comments
func saveConfig(cfg *ApplicationConfig, path string) error {
	if cfg.Data.CVE.APIKey != "" {
		cfg.Server.CVE = cfg.Data.CVE
	} else if cfg.Server.CVE.APIKey != "" {
		cfg.Data.CVE = cfg.Server.CVE
	}
	// Ensure directory exists
	dir := filepath.Dir(path)
	if err := secureConfigDirectory(dir); err != nil {
		return err
	}
	if err := saveSecrets(filepath.Join(dir, "secrets.yml"), cfg); err != nil {
		return fmt.Errorf("failed to save secrets: %w", err)
	}
	// Generate YAML with comments
	content := generateConfigYAML(cfg)

	if err := writePrivateConfigFile(path, []byte(content)); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}

func saveInitialApplicationConfig(cfg *ApplicationConfig, path string) ([]byte, error) {
	dir := filepath.Dir(path)
	if err := secureConfigDirectory(dir); err != nil {
		return nil, err
	}
	secretsPath := filepath.Join(dir, "secrets.yml")
	if err := saveSecrets(secretsPath, cfg); err != nil {
		return nil, fmt.Errorf("failed to save secrets: %w", err)
	}
	persistedSecrets, err := os.ReadFile(secretsPath)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect saved secrets: %w", err)
	}
	if err := writePrivateConfigFile(path, []byte(generateInitialConfigYAML(cfg))); err != nil {
		return persistedSecrets, err
	}
	return persistedSecrets, nil
}

func secureConfigDirectory(dir string) error {
	if dir == "." || dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("failed to create private config directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		info, statErr := os.Stat(dir)
		if statErr != nil || info.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("failed to secure config directory: %w", err)
		}
		log.Printf("Warning: using read-only private config directory %s: %v", dir, err)
	}
	return nil
}

// generateConfigYAML generates the node-specific server.yml content.
func generateConfigYAML(cfg *ApplicationConfig) string {
	return generateConfigYAMLWithBranding(cfg, false)
}

func generateInitialConfigYAML(cfg *ApplicationConfig) string {
	return generateConfigYAMLWithBranding(cfg, true)
}

func generateConfigYAMLWithBranding(cfg *ApplicationConfig, includeBranding bool) string {
	configCopy := *cfg
	configCopy.Server.Token = ""
	configCopy.Server.Security.EncryptionKey = ""
	configCopy.Server.Security.EncryptionKeyVersion = 0
	configCopy.Server.Database.Token = ""
	if hasCredentialURL(configCopy.Server.Database.URL) {
		configCopy.Server.Database.URL = ""
	}
	configCopy.Server.Cache.Password = ""
	if hasCredentialURL(configCopy.Server.Cache.URL) {
		configCopy.Server.Cache.URL = ""
	}
	configCopy.Server.Notifications.Email.SMTP.Password = ""
	configCopy.Server.Pages.Contact.CaptchaSecretKey = ""
	configCopy.Server.SSL.LetsEncrypt.DNSCredentials = nil
	configCopy.Server.CVE.APIKey = ""
	configCopy.Data.CVE.APIKey = ""
	configCopy.Server.Backup.EncryptionPassword = ""
	configCopy.Server.Metrics.Prometheus.Token = ""
	configCopy.Server.Metrics.Grafana.Token = ""
	configCopy.Server.Metrics.Loki.Token = MetricsLokiTokenConfig{}
	configCopy.Server.Metrics.Loki.Username = ""
	configCopy.Server.Metrics.Loki.Password = ""
	configCopy.Server.Contact.Admin.Webhooks = nil
	configCopy.Server.Contact.Security.Webhooks = nil
	configCopy.Server.Contact.Abuse.Webhooks = nil
	configCopy.Server.Contact.General.Webhooks = nil
	cfg = &configCopy
	outputYAML := "output: {}\n"
	outputFields := make([]string, 0, 2)
	if cfg.Output.Color != nil {
		outputFields = append(outputFields, fmt.Sprintf("  color: %t", *cfg.Output.Color))
	}
	if cfg.Output.Emoji != nil {
		outputFields = append(outputFields, fmt.Sprintf("  emoji: %t", *cfg.Output.Emoji))
	}
	if len(outputFields) > 0 {
		outputYAML = "output:\n  # Explicit values override automatic terminal detection.\n" + strings.Join(outputFields, "\n") + "\n"
	}
	content := fmt.Sprintf(`# Airports API Server Configuration
# Documentation: /docs

%s

server:
  # Single port (HTTP) or dual port (8090,64453 - second is HTTPS)
  port: "%s"
  # Fully qualified domain name
  fqdn: "%s"
  # Listen address ([::] for all interfaces IPv4/IPv6)
  address: "%s"
  # Application mode: production or development
  mode: "%s"
  # Debug diagnostics are gated by --debug / DEBUG, not by application mode
  debug:
    pprof: %t
    log_queries: %t
    log_cache: %t
    log_bodies: %t
    max_body_log_size: "%s"
    block_profile_rate: %d
    mutex_profile_fraction: %d
    runtime_endpoints: %t
  # Language for server output: auto detects LC_ALL/LANG, or set a language code
  lang: "%s"
  # API version prefix used in /api/{api_version}/ routes
  api_version: "%s"
  # External URL path prefix; reverse proxy headers take precedence
  baseurl: "%s"
  url_detection:
    learning: %t
    min_samples: %d
    sample_window: "%s"
    log_changes: %t
    live_reload: %t
  # Interface language settings
  i18n:
    default_language: "%s"
    available_languages: %s
  # Browser-session cookie defaults; max_age 0s means browser-session lifetime
  session:
    cookie_name: "%s"
    max_age: "%s"
    secure: "%s"
    http_only: %t
    same_site: "%s"
  update:
    # Release channel: stable | beta | devel (aliases normalize to devel)
    branch: "%s"
    # Auto-install updates found by the update_check task (default off)
    auto_install: %t
    # Defer window in days (0-365): a release is only eligible once this old
    defer_days: %d
    # Minimum CLI version accepted by the server; empty disables the minimum
    cli_min_version: "%s"
    # Internal state: newest version update_check has already notified about
    # (not operator-set; prevents re-notifying every scheduler run)
    last_notified_version: "%s"

  healthz:
    root:
      # Mount /healthz as an alias for /server/healthz
      enabled: %t

  # System user (auto-detected if empty)
  user: "%s"
  # System group (auto-detected if empty)
  group: "%s"
  # Write a PID file
  pidfile: %t
  # Detach from terminal on start
  daemonize: %t

  # SSL/TLS configuration
  ssl:
    enabled: %t
    # Manual certificate override path (leave empty for auto-detection)
    cert: "%s"
    # Manual key override path (leave empty for auto-detection)
    key: "%s"
    # TLS1.2 or TLS1.3
    min_version: "%s"
    # Let's Encrypt configuration
    letsencrypt:
      enabled: %t
      # Contact email for Let's Encrypt
      email: "%s"
      # Challenge type: dns-01, tls-alpn-01, http-01
      challenge: "%s"
      # Use Let's Encrypt staging server for testing
      staging: %t
      # For dns-01: ANY lego-supported provider name, e.g. cloudflare,
      # route53, digitalocean, godaddy, namecheap, rfc2136 - full list:
      # https://go-acme.github.io/lego/dns/
      dns_provider: "%s"
      # Provider credentials live encrypted in secrets.yml.
    # Smallest expiry-countdown threshold (30/14/7/3/1) already warned
    # about for the current certificate — internal state, do not edit.
    last_expiry_warning_days: %d

  # Built-in scheduler — never external cron
  scheduler:
    # IANA timezone used to evaluate cron schedules
    timezone: "%s"
    # How long after restart a missed task may still run
    catch_up_window: "%s"
    tasks:
      geoip_update:
        enabled: %t
        schedule: "%s"
        retry_on_fail: %t
        retry_delay: "%s"
      public_ip_refresh:
        enabled: %t
        schedule: "%s"
      blocklist_update:
        enabled: %t
        schedule: "%s"
        retry_on_fail: %t
        retry_delay: "%s"
      cve_update:
        enabled: %t
        schedule: "%s"
        retry_on_fail: %t
        retry_delay: "%s"
      update_check:
        enabled: %t
        schedule: "%s"
      disk_check:
        enabled: %t
        schedule: "%s"
      database_check:
        enabled: %t
        schedule: "%s"
      log_rotation:
        enabled: %t
        schedule: "%s"
      token_cleanup:
        enabled: %t
        schedule: "%s"
      backup_daily:
        enabled: %t
        schedule: "%s"
      backup_hourly:
        enabled: %t
        schedule: "%s"
      ssl_renewal:
        enabled: %t
        schedule: "%s"
      healthcheck_self:
        enabled: %t
        schedule: "%s"
      tor_health:
        enabled: %t
        schedule: "%s"

  # Rate limiting
  rate_limit:
    read:
      requests: %d
      window: %d
    write:
      requests: %d
      window: %d
    health:
      requests: %d
      window: %d
    strict:
      # token reveal, rotate and restore (PART 8), per IP or per owner; every attempt, valid or not, counts
      requests: %d
      window: %d
    auth_failures:
      # failed authentication (invalid, revoked or expired token), per IP; at the limit the IP is locked out until the window passes
      requests: %d
      window: %d
    global_burst: %d

  # Database connection
  database:
    driver: "%s"
    url: "%s"
    cache:
      # Local SQLite mirror for a remote libSQL primary
      path: %s
      sync_interval: %s
      max_age: %s

  # Optional shared cache
  cache:
    type: %q
    url: %s
    host: %s
    port: %d
    username: %s
    password: ""
    db: %d
    tls: %t
    tls_skip_verify: %t
    tls_ca: %s
    tls_cert: %s
    tls_key: %s
    pool_size: %d
    min_idle: %d
    timeout: %s
    prefix: %s
    ttl: %s

  # CORS
  cors:
    allowed_origins: %s

  # Trusted proxies (private ranges always trusted)
  trusted_proxies:
    # Additional IPs/CIDRs/DNS names to trust for X-Forwarded-* headers
    additional: %s

  # Request body and connection limits
  limits:
    max_body_size: "10MB"
    # max_active_requests: 128
    read_timeout: "30s"
    write_timeout: "30s"
    idle_timeout: "120s"

  # Compress configured MIME types when the client accepts gzip
  compression:
    enabled: true
    level: 5
    types:
      - text/html
      - text/css
      - text/javascript
      - application/json
      - application/xml

  # Self-healing maintenance mode
  maintenance:
    self_healing:
      retry_interval: "%s"
      # 0 = unlimited
      max_attempts: %d
    cleanup:
      # Start cleanup when disk usage exceeds this percent
      disk_threshold: %d
      log_retention_days: %d
      backup_keep_count: %d
    notify:
      on_enter: %t
      on_exit: %t

  # GeoIP settings
  geoip:
    # Allowed countries (empty = allow all)
    allow_countries: %s
    # Blocked countries
    deny_countries: %s
    # Named, operator-authored country lists for reuse across the allow/deny
    # fields above. Ships empty and is never auto-applied.
    presets: %s
    content_restrictions: %s
    unknown_behavior: %q
    tor_behavior: %q

  # Metrics/observability
  metrics:
    enabled: %t
    # Include CPU, memory, disk metrics
    include_system: %t
    allow_unauthenticated: %t
    root:
      enabled: %t
    prometheus:
      token: "%s"
    grafana:
      token: "%s"
    include_runtime: %t
    loki:
      enabled: %t
      url: %q
      debug: %t
      tenant: %q
      username: %q
      password: %q
      environment: %q
      token:
        push: %q
        pull: %q
    # Histogram buckets for request duration (seconds)
    duration_buckets: %s
    # Histogram buckets for request size (bytes)
    size_buckets: %s

  # Logging configuration
  logs:
    # Global log level: debug, info, warn, error
    level: "%s"
    # Compress rotated files of every log kind with gzip
    compress: %t

    access:
      filename: "%s"
      # Format: apache, nginx, json, custom
      format: "%s"
      custom: "%s"
      rotate: "%s"
      keep: "%s"
      # Log successful health-check requests (failures always log)
      log_health_checks: %t

    server:
      filename: "%s"
      # Format: text, json
      format: "%s"
      custom: "%s"
      rotate: "%s"
      keep: "%s"

    error:
      filename: "%s"
      # Format: text, json
      format: "%s"
      custom: "%s"
      rotate: "%s"
      keep: "%s"

    audit:
      enabled: %t
      filename: "%s"
      # Format: json only (must be machine-parseable)
      format: "%s"
      rotate: "%s"
      keep: "%s"

    security:
      filename: "%s"
      # Format: fail2ban, syslog, cef, json, text
      format: "%s"
      custom: "%s"
      rotate: "%s"
      keep: "%s"

    debug:
      enabled: %t
      filename: "%s"
      # Format: text, json
      format: "%s"
      custom: "%s"
      rotate: "%s"
      keep: "%s"

    syslog:
      enabled: %t
      forward_debug: %t
      address: %q
      transport: %q
      app_name: %q
      facility: %q
      tls_verify_peer: %t
      tls_ca_file: %q
      tls_client_cert_file: %q
      tls_client_key_file: %q

  # IP Block Management (PART 11): allowlist bypasses blocklist/rate-limit/
  # GeoIP/auto-block (never CSRF/path-security/TLS); blocked_ips are
  # permanent config-file-only blocks, released only by editing this file.
  security:
    allowlist: %s
    blocked_ips: %s
    # AES-256-GCM key for at-rest sensitive data (DNS-01 provider
    # credentials, backups). Auto-generated on first run if empty; never
    # exposed via /debug/config or logs.
    encryption_key: "%s"
    reports:
      # Closed reports are purged after this many days; open reports are retained.
      retention_days: %d
    # Abuse detection: auto-block + auto-alert on request floods (all
    # enabled by default). Auto-blocking never applies to allowlisted IPs.
    abuse_detection:
      request_flood:
        # Rate-limit rejections (within the window) that trigger auto-block
        multiplier: %d
        block_duration: "%s"
      auto_block_ip: %t
      auto_alert: %t

  # Backup encryption and retention (PART 21)
  backup:
    # AES-256-GCM backup encryption password (Argon2id-derived key). Never
    # logged or exposed via /debug/config. Required when
    # Any server.compliance standard is enabled.
    encryption_password: "%s"
    retention:
      # 1-365: daily full backups to keep
      max_backups: %d
      # 0-52: Sunday backups (0 = disabled)
      keep_weekly: %d
      # 0-12: 1st-of-month backups (0 = disabled)
      keep_monthly: %d
      # 0-10: January 1st backups (0 = disabled)
      keep_yearly: %d
      # Hard size cap: percent of backup volume or absolute size; 0 = disabled
      max_total_size: "%s"

  # Compliance standards (PART 11): all disabled by default. Enabling any
  # standard turns on compliance backup enforcement (PART 21).
  compliance:
    gdpr: false
    ccpa: false
    hipaa: false
    soc2: false
    pci_dss: false
    iso27001: false
    fedramp: false
    lgpd: false
    pipeda: false
    appi: false
    pdpa: false
    # Used only when GDPR is enabled; empty means residency is not configured.
    gdpr_allowed_regions: []
    # FedRAMP impact level: Low, Moderate, or High.
    fedramp_impact_level: ""

  # WebUI toast + operator email notifications (PART 17). WebUI toasts are
  # visitor-facing (client-side only); email is operator-facing and
  # requires a working SMTP connection - no SMTP means no email, ever.
  notifications:
    webui:
      # top-right, top-left, bottom-right, bottom-left
      position: "%s"
      # seconds (0 = manual dismiss)
      duration: %d
      # warning seconds (0 = manual dismiss)
      warning_duration: %d
    email:
      # Auto-managed: true only when SMTP is detected/configured and
      # verified working. Not a manual operator toggle.
      enabled: %t
      smtp:
        # If empty: autodetect local SMTP on startup. If set: test connection.
        host: "%s"
        port: %d
        username: "%s"
        password: "%s"
        # TLS mode: auto, starttls, tls, none
        tls: "%s"
      from:
        # Default: app title
        name: "%s"
        # Default: no-reply@{fqdn}
        email: "%s"
      # Optional Reply-To address, omitted from templates if empty
      reply_to: "%s"
      # Per-event email settings (override defaults). Missing key = true.
      events:%s
    disk_low:
      enabled: %t
      threshold_percent: %d
      repeat: "%s"
    database_error:
      enabled: %t
      failures: %d
      repeat: "%s"

  # Optional I2P eepsite, disabled by default.
  i2p:
    enabled: %t
    binary: ""
    sam_address: "127.0.0.1:7656"
    virtual_port: 80
    inbound_length: 3
    outbound_length: 3
    inbound_quantity: 5
    outbound_quantity: 5
    signature_type: 7
    bootstrap_timeout: 300

  # Tor hidden service (PART 31): starts automatically when a tor binary is found.
  # There is no enable/disable toggle. Never use default Tor ports - this app
  # always runs its own isolated Tor process with an auto-assigned control port.
  tor:
    # Path to Tor binary (auto-detected if empty)
    binary: "%s"

    # --- Outbound Network Settings ---
    # Use Tor network for outbound connections (server-wide setting)
    use_network: %t

    # --- Performance Settings ---
    # Maximum circuits to keep open (higher = faster but more memory)
    max_circuits: %d

    # Circuit timeout in seconds (how long before giving up)
    circuit_timeout: %d

    # Bootstrap timeout in seconds (wait for Tor network connection)
    bootstrap_timeout: %d

    # --- Security Settings ---
    # Scrub sensitive info from Tor logs
    safe_logging: %t

    # Maximum concurrent streams per circuit
    max_streams_per_circuit: %d

    # Close circuit when stream limit exceeded
    close_circuit_on_stream_limit: %t

    # --- Bandwidth Settings ---
    # Maximum bandwidth rate per second (e.g., "1 MB", "500 KB")
    bandwidth_rate: "%s"

    # Maximum bandwidth burst per second (e.g., "2 MB", "1 MB")
    bandwidth_burst: "%s"

    # Maximum monthly bandwidth (e.g., "100 GB", "50 GB", "unlimited")
    max_monthly_bandwidth: "%s"

    # --- Hidden Service Settings ---
    # Number of introduction points (3-10, more = resilient but more traffic)
    num_intro_points: %d

    # Virtual port for hidden service (what users connect to)
    virtual_port: %d

%s
web:
  headers:
    honor_dnt: %t
    server_timing_in_debug_only: %t
  reports:
    # Maximum accepted reports per minute from one IP.
    rate_limit_per_minute: %d
    # Allow short bursts up to this per-IP count.
    rate_limit_per_ip_burst: %d
  ui:
    notifications:
      enabled: %t
  # Site-wide announcement banners (see PART 16 -> "Site Banner")
  announcements:
    enabled: %t
    # List of announcement messages
    messages: %s
  llms:
    enabled: %t
    include_endpoints: %t
    include_schemas: %t
    custom_sections: %s
  api_contact: %q
  # robots.txt configuration
  robots:
    # Allowed paths
    allow: %s
    # Denied paths
    deny: %s
  security:
    # Primary project security reporting URL
    report_url: %q
    # Secondary security contact email or mailto: URI
    contact: %q
    # security.txt expiration date, or {1year} for automatic renewal
    expires: %q
    # Coordinated disclosure policy body
    policy: %q
    # OpenPGP keyservers used when publishing a project key
    keyservers: %s
    admin: "%s"
data:
  cve:
    api_key: "%s"
  trivy:
    enabled: %t
    source: %q
`,
		outputYAML,
		cfg.Server.Port,
		cfg.Server.FQDN,
		cfg.Server.Address,
		cfg.Server.Mode,
		cfg.Server.Debug.Pprof,
		cfg.Server.Debug.LogQueries,
		cfg.Server.Debug.LogCache,
		cfg.Server.Debug.LogBodies,
		cfg.Server.Debug.MaxBodyLogSize,
		cfg.Server.Debug.BlockProfileRate,
		cfg.Server.Debug.MutexProfileFraction,
		cfg.Server.Debug.RuntimeEndpoints,
		cfg.Server.Lang,
		cfg.Server.APIVersion,
		cfg.Server.BaseURL,
		cfg.Server.URLDetection.Learning,
		cfg.Server.URLDetection.MinSamples,
		cfg.Server.URLDetection.SampleWindow,
		cfg.Server.URLDetection.LogChanges,
		cfg.Server.URLDetection.LiveReload,
		cfg.Server.I18n.DefaultLanguage,
		formatStringSlice(cfg.Server.I18n.Supported),
		cfg.Server.Session.CookieName,
		cfg.Server.Session.MaxAge,
		cfg.Server.Session.Secure,
		cfg.Server.Session.HTTPOnly,
		cfg.Server.Session.SameSite,
		cfg.Server.Update.Branch,
		cfg.Server.Update.AutoInstall,
		cfg.Server.Update.DeferDays,
		cfg.Server.Update.CLIMinVersion,
		cfg.Server.Update.LastNotifiedVersion,
		cfg.Server.Healthz.Root.Enabled,
		cfg.Server.User,
		cfg.Server.Group,
		cfg.Server.PIDFile,
		cfg.Server.Daemonize,
		cfg.Server.SSL.Enabled,
		cfg.Server.SSL.Cert,
		cfg.Server.SSL.Key,
		cfg.Server.SSL.MinVersion,
		cfg.Server.SSL.LetsEncrypt.Enabled,
		cfg.Server.SSL.LetsEncrypt.Email,
		cfg.Server.SSL.LetsEncrypt.Challenge,
		cfg.Server.SSL.LetsEncrypt.Staging,
		cfg.Server.SSL.LetsEncrypt.DNSProvider,
		cfg.Server.SSL.LastExpiryWarningDays,
		cfg.Server.Scheduler.Timezone,
		cfg.Server.Scheduler.CatchUpWindow,
		cfg.Server.Scheduler.Tasks.GeoIPUpdate.Enabled,
		cfg.Server.Scheduler.Tasks.GeoIPUpdate.Schedule,
		cfg.Server.Scheduler.Tasks.GeoIPUpdate.RetryOnFail,
		cfg.Server.Scheduler.Tasks.GeoIPUpdate.RetryDelay,
		cfg.Server.Scheduler.Tasks.PublicIPRefresh.Enabled,
		cfg.Server.Scheduler.Tasks.PublicIPRefresh.Schedule,
		cfg.Server.Scheduler.Tasks.BlocklistUpdate.Enabled,
		cfg.Server.Scheduler.Tasks.BlocklistUpdate.Schedule,
		cfg.Server.Scheduler.Tasks.BlocklistUpdate.RetryOnFail,
		cfg.Server.Scheduler.Tasks.BlocklistUpdate.RetryDelay,
		cfg.Server.Scheduler.Tasks.CVEUpdate.Enabled,
		cfg.Server.Scheduler.Tasks.CVEUpdate.Schedule,
		cfg.Server.Scheduler.Tasks.CVEUpdate.RetryOnFail,
		cfg.Server.Scheduler.Tasks.CVEUpdate.RetryDelay,
		cfg.Server.Scheduler.Tasks.UpdateCheck.Enabled,
		cfg.Server.Scheduler.Tasks.UpdateCheck.Schedule,
		cfg.Server.Scheduler.Tasks.DiskCheck.Enabled,
		cfg.Server.Scheduler.Tasks.DiskCheck.Schedule,
		cfg.Server.Scheduler.Tasks.DatabaseCheck.Enabled,
		cfg.Server.Scheduler.Tasks.DatabaseCheck.Schedule,
		cfg.Server.Scheduler.Tasks.LogRotation.Enabled,
		cfg.Server.Scheduler.Tasks.LogRotation.Schedule,
		cfg.Server.Scheduler.Tasks.TokenCleanup.Enabled,
		cfg.Server.Scheduler.Tasks.TokenCleanup.Schedule,
		cfg.Server.Scheduler.Tasks.Backup.Enabled,
		cfg.Server.Scheduler.Tasks.Backup.Schedule,
		cfg.Server.Scheduler.Tasks.BackupHourly.Enabled,
		cfg.Server.Scheduler.Tasks.BackupHourly.Schedule,
		cfg.Server.Scheduler.Tasks.SSLRenewal.Enabled,
		cfg.Server.Scheduler.Tasks.SSLRenewal.Schedule,
		cfg.Server.Scheduler.Tasks.HealthCheck.Enabled,
		cfg.Server.Scheduler.Tasks.HealthCheck.Schedule,
		cfg.Server.Scheduler.Tasks.TorHealth.Enabled,
		cfg.Server.Scheduler.Tasks.TorHealth.Schedule,
		cfg.Server.RateLimit.Read.Requests,
		cfg.Server.RateLimit.Read.Window,
		cfg.Server.RateLimit.Write.Requests,
		cfg.Server.RateLimit.Write.Window,
		cfg.Server.RateLimit.Health.Requests,
		cfg.Server.RateLimit.Health.Window,
		cfg.Server.RateLimit.Strict.Requests,
		cfg.Server.RateLimit.Strict.Window,
		cfg.Server.RateLimit.AuthFailures.Requests,
		cfg.Server.RateLimit.AuthFailures.Window,
		cfg.Server.RateLimit.GlobalBurst,
		cfg.Server.Database.Driver,
		cfg.Server.Database.URL,
		strconv.Quote(cfg.Server.Database.Cache.Path),
		strconv.Quote(cfg.Server.Database.Cache.SyncInterval),
		strconv.Quote(cfg.Server.Database.Cache.MaxAge),
		strconv.Quote(cfg.Server.Cache.Type),
		strconv.Quote(cfg.Server.Cache.URL),
		strconv.Quote(cfg.Server.Cache.Host),
		cfg.Server.Cache.Port,
		strconv.Quote(cfg.Server.Cache.Username),
		cfg.Server.Cache.DB,
		cfg.Server.Cache.TLS,
		cfg.Server.Cache.TLSSkipVerify,
		strconv.Quote(cfg.Server.Cache.TLSCA),
		strconv.Quote(cfg.Server.Cache.TLSCert),
		strconv.Quote(cfg.Server.Cache.TLSKey),
		cfg.Server.Cache.PoolSize,
		cfg.Server.Cache.MinIdle,
		strconv.Quote(cfg.Server.Cache.Timeout),
		strconv.Quote(cfg.Server.Cache.Prefix),
		strconv.Quote(cfg.Server.Cache.TTL),
		formatStringSlice(cfg.Server.CORS.AllowedOrigins),
		formatStringSlice(cfg.Server.TrustedProxies.Additional),
		cfg.Server.Maintenance.SelfHealing.RetryInterval,
		cfg.Server.Maintenance.SelfHealing.MaxAttempts,
		cfg.Server.Maintenance.Cleanup.DiskThreshold,
		cfg.Server.Maintenance.Cleanup.LogRetentionDays,
		cfg.Server.Maintenance.Cleanup.BackupKeepCount,
		cfg.Server.Maintenance.Notify.OnEnter,
		cfg.Server.Maintenance.Notify.OnExit,
		formatStringSlice(cfg.Server.GeoIP.AllowCountries),
		formatStringSlice(cfg.Server.GeoIP.DenyCountries),
		formatCountryPresets(cfg.Server.GeoIP.Presets),
		formatCountryPresets(cfg.Server.GeoIP.ContentRestrictions),
		cfg.Server.GeoIP.UnknownBehavior,
		cfg.Server.GeoIP.TorBehavior,
		cfg.Server.Metrics.Enabled,
		cfg.Server.Metrics.IncludeSystem,
		cfg.Server.Metrics.AllowUnauthenticated,
		cfg.Server.Metrics.Root.Enabled,
		cfg.Server.Metrics.Prometheus.Token,
		cfg.Server.Metrics.Grafana.Token,
		cfg.Server.Metrics.IncludeRuntime,
		cfg.Server.Metrics.Loki.Enabled,
		cfg.Server.Metrics.Loki.URL,
		cfg.Server.Metrics.Loki.Debug,
		cfg.Server.Metrics.Loki.Tenant,
		cfg.Server.Metrics.Loki.Username,
		cfg.Server.Metrics.Loki.Password,
		cfg.Server.Metrics.Loki.Environment,
		cfg.Server.Metrics.Loki.Token.Push,
		cfg.Server.Metrics.Loki.Token.Pull,
		formatFloatSlice(cfg.Server.Metrics.DurationBuckets),
		formatFloatSlice(cfg.Server.Metrics.SizeBuckets),
		cfg.Server.Logging.Level,
		cfg.Server.Logging.Compress,
		cfg.Server.Logging.Access.Filename,
		cfg.Server.Logging.Access.Format,
		cfg.Server.Logging.Access.Custom,
		cfg.Server.Logging.Access.Rotate,
		cfg.Server.Logging.Access.Keep,
		cfg.Server.Logging.Access.LogHealthChecks,
		cfg.Server.Logging.Server.Filename,
		cfg.Server.Logging.Server.Format,
		cfg.Server.Logging.Server.Custom,
		cfg.Server.Logging.Server.Rotate,
		cfg.Server.Logging.Server.Keep,
		cfg.Server.Logging.Error.Filename,
		cfg.Server.Logging.Error.Format,
		cfg.Server.Logging.Error.Custom,
		cfg.Server.Logging.Error.Rotate,
		cfg.Server.Logging.Error.Keep,
		cfg.Server.Logging.Audit.Enabled,
		cfg.Server.Logging.Audit.Filename,
		cfg.Server.Logging.Audit.Format,
		cfg.Server.Logging.Audit.Rotate,
		cfg.Server.Logging.Audit.Keep,
		cfg.Server.Logging.Security.Filename,
		cfg.Server.Logging.Security.Format,
		cfg.Server.Logging.Security.Custom,
		cfg.Server.Logging.Security.Rotate,
		cfg.Server.Logging.Security.Keep,
		cfg.Server.Logging.Debug.Enabled,
		cfg.Server.Logging.Debug.Filename,
		cfg.Server.Logging.Debug.Format,
		cfg.Server.Logging.Debug.Custom,
		cfg.Server.Logging.Debug.Rotate,
		cfg.Server.Logging.Debug.Keep,
		cfg.Server.Logging.Syslog.Enabled,
		cfg.Server.Logging.Syslog.ForwardDebug,
		cfg.Server.Logging.Syslog.Address,
		cfg.Server.Logging.Syslog.Transport,
		cfg.Server.Logging.Syslog.AppName,
		cfg.Server.Logging.Syslog.Facility.String(),
		cfg.Server.Logging.Syslog.TLSVerifyPeer,
		cfg.Server.Logging.Syslog.TLSCAFile,
		cfg.Server.Logging.Syslog.TLSClientCertFile,
		cfg.Server.Logging.Syslog.TLSClientKeyFile,
		formatAllowlist(cfg.Server.Security.Allowlist),
		formatBlockedIPs(cfg.Server.Security.BlockedIPs),
		cfg.Server.Security.EncryptionKey,
		cfg.Server.Security.Reports.RetentionDays,
		cfg.Server.Security.AbuseDetection.RequestFlood.Multiplier,
		cfg.Server.Security.AbuseDetection.RequestFlood.BlockDuration,
		cfg.Server.Security.AbuseDetection.AutoBlockIP,
		cfg.Server.Security.AbuseDetection.AutoAlert,
		cfg.Server.Backup.EncryptionPassword,
		cfg.Server.Backup.Retention.MaxBackups,
		cfg.Server.Backup.Retention.KeepWeekly,
		cfg.Server.Backup.Retention.KeepMonthly,
		cfg.Server.Backup.Retention.KeepYearly,
		cfg.Server.Backup.Retention.MaxTotalSize,
		cfg.Server.Notifications.WebUI.Position,
		cfg.Server.Notifications.WebUI.Duration,
		cfg.Server.Notifications.WebUI.WarningDuration,
		cfg.Server.Notifications.Email.Enabled,
		cfg.Server.Notifications.Email.SMTP.Host,
		cfg.Server.Notifications.Email.SMTP.Port,
		cfg.Server.Notifications.Email.SMTP.Username,
		cfg.Server.Notifications.Email.SMTP.Password,
		cfg.Server.Notifications.Email.SMTP.TLS,
		cfg.Server.Notifications.Email.From.Name,
		cfg.Server.Notifications.Email.From.Email,
		cfg.Server.Notifications.Email.ReplyTo,
		formatNotificationEvents(cfg.Server.Notifications.Email.Events),
		cfg.Server.Notifications.DiskLow.Enabled,
		cfg.Server.Notifications.DiskLow.ThresholdPercent,
		cfg.Server.Notifications.DiskLow.Repeat,
		cfg.Server.Notifications.DatabaseError.Enabled,
		cfg.Server.Notifications.DatabaseError.Failures,
		cfg.Server.Notifications.DatabaseError.Repeat,
		cfg.Server.I2P.Enabled,
		cfg.Server.Tor.Binary,
		cfg.Server.Tor.UseNetwork,
		cfg.Server.Tor.MaxCircuits,
		cfg.Server.Tor.CircuitTimeout,
		cfg.Server.Tor.BootstrapTimeout,
		cfg.Server.Tor.SafeLogging,
		cfg.Server.Tor.MaxStreamsPerCircuit,
		cfg.Server.Tor.CloseCircuitOnStreamLimit,
		cfg.Server.Tor.BandwidthRate,
		cfg.Server.Tor.BandwidthBurst,
		cfg.Server.Tor.MaxMonthlyBandwidth,
		cfg.Server.Tor.NumIntroPoints,
		cfg.Server.Tor.VirtualPort,
		formatServerPublicSettings(cfg.Server.Contact, cfg.Server.Pages.Contact, cfg.Server.Pages.Help, cfg.Server.Tracking, cfg.Server.Privacy),
		cfg.Web.Headers.HonorDNT,
		cfg.Web.Headers.ServerTimingInDebugOnly,
		cfg.Web.Reports.RateLimitPerMinute,
		cfg.Web.Reports.RateLimitPerIPBurst,
		cfg.Web.UI.Notifications.Enabled,
		cfg.Web.Announcements.Enabled,
		formatAnnouncementMessages(cfg.Web.Announcements.Messages),
		cfg.Web.LLMS.Enabled,
		cfg.Web.LLMS.IncludeEndpoints,
		cfg.Web.LLMS.IncludeSchemas,
		formatStringSlice(cfg.Web.LLMS.CustomSections),
		cfg.Web.APIContact,
		formatStringSlice(cfg.Web.Robots.Allow),
		formatStringSlice(cfg.Web.Robots.Deny),
		cfg.Web.Security.ReportURL,
		cfg.Web.Security.Contact,
		cfg.Web.Security.Expires,
		cfg.Web.Security.Policy,
		formatStringSlice(cfg.Web.Security.Keyservers),
		cfg.Web.Security.Admin,
		cfg.Data.CVE.APIKey,
		cfg.Data.Trivy.Enabled,
		cfg.Data.Trivy.Source,
	)
	runtimeYAML, err := yaml.Marshal(cfg)
	if err == nil {
		content = mergeConfigYAML([]byte(content), runtimeYAML)
	}
	return nodeConfigYAML(content, includeBranding)
}

func mergeConfigYAML(base, overlay []byte) string {
	var baseDocument, overlayDocument yaml.Node
	if yaml.Unmarshal(base, &baseDocument) != nil || yaml.Unmarshal(overlay, &overlayDocument) != nil || len(baseDocument.Content) == 0 || len(overlayDocument.Content) == 0 {
		return string(base)
	}
	mergeMappingOverride(baseDocument.Content[0], overlayDocument.Content[0])
	var output strings.Builder
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if encoder.Encode(&baseDocument) != nil || encoder.Close() != nil {
		return string(base)
	}
	return output.String()
}

func mergeMappingOverride(target, overlay *yaml.Node) {
	if target == nil || overlay == nil || target.Kind != yaml.MappingNode || overlay.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(overlay.Content); index += 2 {
		key, value := overlay.Content[index], overlay.Content[index+1]
		var targetValue *yaml.Node
		for existing := 0; existing+1 < len(target.Content); existing += 2 {
			if target.Content[existing].Value == key.Value {
				targetValue = target.Content[existing+1]
				if targetValue.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
					mergeMappingOverride(targetValue, value)
				} else {
					value.HeadComment = targetValue.HeadComment
					value.LineComment = targetValue.LineComment
					value.FootComment = targetValue.FootComment
					target.Content[existing+1] = value
				}
				break
			}
		}
		if targetValue == nil {
			target.Content = append(target.Content, key, value)
		}
	}
}

func canonicalizeRuntimeConfigNode(root *yaml.Node, sources ...string) {
	if root == nil || root.Kind != yaml.MappingNode {
		return
	}
	server := mappingValue(root, "server")
	if server == nil || server.Kind != yaml.MappingNode {
		canonicalizeSchedulerNode(root, sources...)
		return
	}
	for index := 0; index+1 < len(server.Content); index += 2 {
		key, value := server.Content[index], server.Content[index+1]
		if key.Kind != yaml.ScalarNode || (processConfigKeys[key.Value] && key.Value != "pidfile") {
			continue
		}
		canonical := runtimeConfigSections[key.Value]
		if canonical == "" {
			canonical = key.Value
		}
		if key.Value == "pidfile" {
			key.Value = "pid"
			continue
		}
		switch key.Value {
		case "cors", "csrf":
			web := ensureMappingValue(root, "web")
			moveMappingValue(web, key.Value, value)
		case "database":
			renameMappingKey(value, "type", "driver")
			moveMappingValue(root, canonical, value)
		case "rate_limit", "limits":
			limit := ensureMappingValue(root, "limit")
			mergeMappingMissing(limit, value)
		default:
			if key.Value == "logs" {
				renameMappingKey(value, "filename", "file")
				renameMappingKey(value, "format", "type")
			}
			moveMappingValue(root, canonical, value)
		}
		server.Content = append(server.Content[:index], server.Content[index+2:]...)
		index -= 2
	}
	canonicalizeSchedulerNode(root, sources...)
}

func normalizeSchedulerNodeToRuntime(root *yaml.Node) {
	schedulerNode := mappingValue(root, "scheduler")
	if schedulerNode == nil || schedulerNode.Kind != yaml.MappingNode {
		return
	}
	tasks := ensureMappingValue(schedulerNode, "tasks")
	for index := 0; index+1 < len(schedulerNode.Content); index += 2 {
		key, value := schedulerNode.Content[index], schedulerNode.Content[index+1]
		if key.Value == "enabled" || key.Value == "timezone" || key.Value == "catch_up_window" || key.Value == "tasks" || value.Kind != yaml.MappingNode {
			continue
		}
		if existing := mappingValue(tasks, key.Value); existing != nil {
			mergeMappingOverride(existing, value)
		} else {
			appendMappingPair(tasks, key, value)
		}
		schedulerNode.Content = append(schedulerNode.Content[:index], schedulerNode.Content[index+2:]...)
		index -= 2
	}
}

func canonicalizeSchedulerNode(root *yaml.Node, sources ...string) {
	migrateLegacyLogRotationCompress(root)
	schedulerNode := mappingValue(root, "scheduler")
	if schedulerNode == nil || schedulerNode.Kind != yaml.MappingNode {
		return
	}
	removeMappingValue(schedulerNode, "enabled")
	tasks := mappingValue(schedulerNode, "tasks")
	if tasks == nil || tasks.Kind != yaml.MappingNode {
		tasks = nil
	} else {
		for index := 0; index+1 < len(tasks.Content); index += 2 {
			moveMappingValue(schedulerNode, tasks.Content[index].Value, tasks.Content[index+1])
		}
		removeMappingValue(schedulerNode, "tasks")
	}
	knownTasks := yamlFieldNames(reflect.TypeOf(SchedulerTasks{}))
	defaultTasks := defaultSchedulerTaskNodes()
	source := "configuration"
	if len(sources) > 0 && sources[0] != "" {
		source = sources[0]
	}
	for index := 0; index+1 < len(schedulerNode.Content); index += 2 {
		key, task := schedulerNode.Content[index], schedulerNode.Content[index+1]
		if !knownTasks[key.Value] || task.Kind != yaml.MappingNode {
			continue
		}
		logNode := mappingValue(root, "log")
		preserveLegacyCompression := key.Value == "log_rotation" && logNode != nil && logNode.Kind != yaml.MappingNode
		defaultTask := defaultTasks[key.Value]
		isDefault := true
		for fieldIndex := 0; fieldIndex+1 < len(task.Content); {
			field, value := task.Content[fieldIndex], task.Content[fieldIndex+1]
			if !schedulerTaskConfigKeys[field.Value] {
				if preserveLegacyCompression && field.Value == "compress" {
					isDefault = false
					fieldIndex += 2
					continue
				}
				log.Printf("Warning: unknown scheduler task key %q in %s at line %d ignored", key.Value+"."+field.Value, source, field.Line)
				task.Content = append(task.Content[:fieldIndex], task.Content[fieldIndex+2:]...)
				continue
			}
			if yamlConfigValueFingerprint(value) != yamlConfigValueFingerprint(mappingValue(defaultTask, field.Value)) {
				isDefault = false
			}
			fieldIndex += 2
		}
		if isDefault {
			schedulerNode.Content = append(schedulerNode.Content[:index], schedulerNode.Content[index+2:]...)
			index -= 2
		}
	}
}

var schedulerTaskConfigKeys = map[string]bool{
	"enabled": true, "schedule": true, "retry_on_fail": true, "retry_delay": true, "timeout": true,
}

func defaultSchedulerTaskNodes() map[string]*yaml.Node {
	data, err := yaml.Marshal(DefaultApplicationConfig())
	if err != nil {
		return nil
	}
	var document yaml.Node
	if yaml.Unmarshal(data, &document) != nil || len(document.Content) == 0 {
		return nil
	}
	schedulerNode := yamlNodeAtPath(document.Content[0], []string{"server", "scheduler"})
	tasks := mappingValue(schedulerNode, "tasks")
	defaults := make(map[string]*yaml.Node)
	if tasks != nil && tasks.Kind == yaml.MappingNode {
		for index := 0; index+1 < len(tasks.Content); index += 2 {
			defaults[tasks.Content[index].Value] = tasks.Content[index+1]
		}
	}
	return defaults
}

func renameMappingKey(mapping *yaml.Node, oldName, newName string) {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		key := mapping.Content[index]
		if key.Value != oldName {
			continue
		}
		if mappingValue(mapping, newName) == nil {
			key.Value = newName
		} else {
			mapping.Content = append(mapping.Content[:index], mapping.Content[index+2:]...)
		}
		return
	}
}

func nodeConfigYAML(content string, includeBranding bool) string {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(content), &document); err != nil || len(document.Content) == 0 {
		return content
	}
	canonicalizeRuntimeConfigNode(document.Content[0])
	var body strings.Builder
	encoder := yaml.NewEncoder(&body)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return content
	}
	if err := encoder.Close(); err != nil {
		return content
	}
	_ = includeBranding
	header := "# Base configuration. Files in server.d/ override it, credentials are in secrets.yml; see docs/configuration.md.\n"
	return header + body.String()
}

func loadSecrets(path string, cfg *ApplicationConfig) (bool, error) {
	sourceData, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to read secrets file: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return false, fmt.Errorf("failed to secure secrets file: %w", err)
	}
	var sourceDocument yaml.Node
	if err := yaml.Unmarshal(sourceData, &sourceDocument); err != nil {
		return false, fmt.Errorf("failed to parse YAML: %w", err)
	}
	if len(sourceDocument.Content) > 0 {
		root := sourceDocument.Content[0]
		warnNonSecretSecretKeys(root, nil, path)
		migrateLegacyMetrics(root)
		if server := mappingValue(root, "server"); server != nil {
			migrateLegacyMetrics(server)
		}
	}
	data, err := yaml.Marshal(&sourceDocument)
	if err != nil {
		return false, fmt.Errorf("failed to encode migrated secrets file: %w", err)
	}
	data, err = normalizeConfigYAMLData(data)
	if err != nil {
		return false, fmt.Errorf("failed to normalize secrets file: %w", err)
	}
	var raw map[string]interface{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return false, fmt.Errorf("invalid or duplicate YAML keys: %w", err)
	}
	filtered := filterSecretValues(raw, "")
	if len(filtered) == 0 {
		return false, nil
	}
	filteredYAML, err := yaml.Marshal(filtered)
	if err != nil {
		return false, fmt.Errorf("failed to filter secrets file: %w", err)
	}
	if err := yaml.Unmarshal(filteredYAML, cfg); err != nil {
		return false, fmt.Errorf("failed to load secrets file: %w", err)
	}
	return true, nil
}

func warnNonSecretSecretKeys(node *yaml.Node, parent []string, source string) {
	if node == nil {
		return
	}
	if node.Kind == yaml.AliasNode {
		warnNonSecretSecretKeys(node.Alias, parent, source)
		return
	}
	if node.Kind != yaml.MappingNode {
		return
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		key, value := node.Content[index], node.Content[index+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			continue
		}
		path := append(append([]string(nil), parent...), key.Value)
		canonical := strings.Join(canonicalConfigPath(path), ".")
		if value.Kind == yaml.MappingNode && !isSecretConfigPath(canonical) {
			if len(value.Content) == 0 {
				log.Printf("Warning: non-secret key %q in %s at line %d ignored", strings.Join(path, "."), source, key.Line)
			} else {
				warnNonSecretSecretKeys(value, path, source)
			}
			continue
		}
		if isSecretConfigValue(canonical, value) {
			if !secretYAMLNodeTypeValid(canonical, value) {
				log.Printf("Warning: invalid value type for secret key %q in %s at line %d ignored", strings.Join(path, "."), source, key.Line)
			}
			continue
		}
		if !isSecretConfigPath(canonical) {
			log.Printf("Warning: non-secret key %q in %s at line %d ignored", strings.Join(path, "."), source, key.Line)
		}
	}
}

func saveSecrets(path string, cfg *ApplicationConfig) error {
	secrets := make(map[string]interface{})
	if data, err := os.ReadFile(path); err == nil {
		data, err = normalizeConfigYAMLData(data)
		if err != nil {
			return fmt.Errorf("%w: YAML normalization failed", errInvalidSecretsFile)
		}
		var document yaml.Node
		if err := yaml.Unmarshal(data, &document); err != nil {
			return fmt.Errorf("%w: YAML parse failed", errInvalidSecretsFile)
		}
		var existing map[string]interface{}
		if err := yaml.Unmarshal(data, &existing); err != nil {
			return fmt.Errorf("%w: invalid or duplicate YAML keys", errInvalidSecretsFile)
		}
		secrets = existing
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read existing secrets file: %w", err)
	}
	if len(cfg.Server.SSL.LetsEncrypt.DNSCredentials) > 0 {
		encrypted, err := secret.EncryptDNSCredentialsMap(cfg.Server.Security.EncryptionKey, cfg.Server.SSL.LetsEncrypt.DNSCredentials)
		if err != nil {
			return fmt.Errorf("encrypt DNS provider credentials: %w", err)
		}
		cfg.Server.SSL.LetsEncrypt.DNSCredentials = encrypted
	}
	mergeConfigValues(secrets, secretConfigValues(cfg))
	if len(secrets) == 0 {
		return nil
	}
	content, err := yaml.Marshal(secrets)
	if err != nil {
		return err
	}
	content, err = canonicalizeConfigYAMLData(content)
	if err != nil {
		return err
	}
	return writePrivateConfigFile(path, content)
}

func normalizeConfigYAMLData(data []byte) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if len(document.Content) > 0 {
		normalizeConfigNodeToRuntime(document.Content[0])
	}
	return yaml.Marshal(&document)
}

func canonicalizeConfigYAMLData(data []byte) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if len(document.Content) > 0 {
		canonicalizeRuntimeConfigNode(document.Content[0])
	}
	return yaml.Marshal(&document)
}

// SaveSecrets persists the server's secret-only configuration without
// rewriting server.yml or the ordinary configuration drop-ins.
func SaveSecrets(path string, cfg *ApplicationConfig) error {
	return saveSecrets(path, cfg)
}

// NewMetricsToken creates a generated token for one metrics service.
func NewMetricsToken() (string, error) {
	return randomBase62Token("mtr_")
}

func mergeConfigValues(destination, source map[string]interface{}) {
	for key, value := range source {
		if sourceMap, ok := value.(map[string]interface{}); ok {
			destinationMap, ok := destination[key].(map[string]interface{})
			if !ok {
				destinationMap = make(map[string]interface{})
				destination[key] = destinationMap
			}
			mergeConfigValues(destinationMap, sourceMap)
			continue
		}
		destination[key] = value
	}
}

func secretConfigValues(cfg *ApplicationConfig) map[string]interface{} {
	secrets := make(map[string]interface{})
	values := []struct {
		path  string
		value interface{}
	}{
		{"server.token", cfg.Server.Token},
		{"server.security.encryption_key", cfg.Server.Security.EncryptionKey},
		{"server.security.encryption_key_version", cfg.Server.Security.EncryptionKeyVersion},
		{"server.notifications.email.smtp.password", cfg.Server.Notifications.Email.SMTP.Password},
		{"server.cache.password", cfg.Server.Cache.Password},
		{"server.database.token", cfg.Server.Database.Token},
		{"server.pages.contact.captcha_secret_key", cfg.Server.Pages.Contact.CaptchaSecretKey},
		{"server.ssl.letsencrypt.dns_credentials", cfg.Server.SSL.LetsEncrypt.DNSCredentials},
		{"data.cve.api_key", cfg.Data.CVE.APIKey},
		{"server.backup.encryption_password", cfg.Server.Backup.EncryptionPassword},
		{"metrics.prometheus.token", cfg.Server.Metrics.Prometheus.Token},
		{"metrics.grafana.token", cfg.Server.Metrics.Grafana.Token},
		{"metrics.loki.token.pull", cfg.Server.Metrics.Loki.Token.Pull},
		{"metrics.loki.token.push", cfg.Server.Metrics.Loki.Token.Push},
		{"metrics.loki.username", cfg.Server.Metrics.Loki.Username},
		{"metrics.loki.password", cfg.Server.Metrics.Loki.Password},
	}
	for _, entry := range values {
		if valueIsSet(entry.value) {
			setDottedConfigPath(secrets, entry.path, entry.value)
		}
	}
	if hasCredentialURL(cfg.Server.Database.URL) {
		setDottedConfigPath(secrets, "server.database.url", cfg.Server.Database.URL)
	}
	if hasCredentialURL(cfg.Server.Cache.URL) {
		setDottedConfigPath(secrets, "server.cache.url", cfg.Server.Cache.URL)
	}
	for _, role := range []struct {
		name string
		cfg  ContactRoleConfig
	}{
		{"admin", cfg.Server.Contact.Admin},
		{"security", cfg.Server.Contact.Security},
		{"abuse", cfg.Server.Contact.Abuse},
		{"general", cfg.Server.Contact.General},
	} {
		for name, value := range role.cfg.Webhooks {
			if strings.TrimSpace(value) != "" {
				setDottedConfigPath(secrets, "server.contact."+role.name+".webhooks."+name, value)
			}
		}
	}
	return secrets
}

func overlaySecretConfigValues(target, source *ApplicationConfig) error {
	if target == nil || source == nil {
		return nil
	}
	values := secretConfigValues(source)
	if len(values) == 0 {
		return nil
	}
	encoded, err := yaml.Marshal(values)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(encoded, target)
}

func clearSecretConfigValues(cfg *ApplicationConfig) error {
	if cfg == nil {
		return nil
	}
	cfg.Server.SSL.LetsEncrypt.DNSCredentials = nil
	values := secretConfigValues(cfg)
	clearConfigMapLeaves(values)
	if len(values) == 0 {
		return nil
	}
	encoded, err := yaml.Marshal(values)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(encoded, cfg)
}

func clearConfigMapLeaves(values map[string]interface{}) {
	for key, value := range values {
		if nested, ok := value.(map[string]interface{}); ok {
			clearConfigMapLeaves(nested)
			continue
		}
		values[key] = nil
	}
}

func setDottedConfigPath(root map[string]interface{}, dotted string, value interface{}) {
	parts := strings.Split(dotted, ".")
	current := root
	for _, part := range parts[:len(parts)-1] {
		child, ok := current[part].(map[string]interface{})
		if !ok {
			child = make(map[string]interface{})
			current[part] = child
		}
		current = child
	}
	current[parts[len(parts)-1]] = value
}

func filterSecretValues(value interface{}, prefix string) map[string]interface{} {
	input, ok := value.(map[string]interface{})
	if !ok {
		return nil
	}
	filtered := make(map[string]interface{})
	for key, child := range input {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		if isDNSCredentialsSecretPath(path) {
			credentialMap, ok := child.(map[string]interface{})
			if ok && dnsCredentialMapTypeValid(credentialMap) {
				filtered[key] = credentialMap
			}
			continue
		}
		if nested, ok := child.(map[string]interface{}); ok {
			if result := filterSecretValues(nested, path); len(result) > 0 {
				filtered[key] = result
			}
			continue
		}
		if secretPathAllowed(path) && secretConfigValueTypeValid(path, child) {
			filtered[key] = child
		}
	}
	return filtered
}

func isDNSCredentialsSecretPath(path string) bool {
	canonical := strings.Join(canonicalConfigPath(strings.Split(path, ".")), ".")
	return canonical == "ssl.letsencrypt.dns_credentials"
}

func dnsCredentialMapTypeValid(credentials map[string]interface{}) bool {
	for name, value := range credentials {
		if name == "" {
			return false
		}
		if _, ok := value.(string); !ok {
			return false
		}
	}
	return true
}

func secretPathAllowed(path string) bool {
	if strings.HasPrefix(path, "server.metrics.") {
		path = strings.TrimPrefix(path, "server.")
	}
	switch path {
	case "server.token",
		"server.security.encryption_key",
		"server.security.encryption_key_version",
		"server.notifications.email.smtp.password",
		"server.cache.password", "server.cache.url",
		"server.database.token", "server.database.url",
		"server.pages.contact.captcha_secret_key",
		"server.ssl.letsencrypt.dns_credentials",
		"data.cve.api_key",
		"server.backup.encryption_password",
		"metrics.prometheus.token",
		"metrics.grafana.token",
		"metrics.loki.token.pull",
		"metrics.loki.token.push",
		"metrics.loki.username",
		"metrics.loki.password":
		return true
	}
	return strings.HasPrefix(path, "server.contact.admin.webhooks.") ||
		strings.HasPrefix(path, "server.contact.security.webhooks.") ||
		strings.HasPrefix(path, "server.contact.abuse.webhooks.") ||
		strings.HasPrefix(path, "server.contact.general.webhooks.")
}

func secretYAMLNodeTypeValid(path string, value *yaml.Node) bool {
	if isDNSCredentialsSecretPath(path) {
		if value == nil || value.Kind != yaml.MappingNode {
			return false
		}
		for index := 0; index+1 < len(value.Content); index += 2 {
			key, credential := value.Content[index], value.Content[index+1]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || key.Value == "" || credential.Kind != yaml.ScalarNode || credential.Tag != "!!str" {
				return false
			}
		}
		return true
	}
	if value == nil || value.Kind != yaml.ScalarNode {
		return false
	}
	canonical := strings.Join(canonicalConfigPath(strings.Split(path, ".")), ".")
	if canonical == "security.encryption_key_version" {
		return value.Tag == "!!int"
	}
	return value.Tag == "!!str" || value.Tag == "!!null"
}

func secretConfigValueTypeValid(path string, value interface{}) bool {
	canonical := strings.Join(canonicalConfigPath(strings.Split(path, ".")), ".")
	if canonical == "security.encryption_key_version" {
		switch value.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return true
		default:
			return false
		}
	}
	_, valid := value.(string)
	return valid || value == nil
}

func valueIsSet(value interface{}) bool {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed) != ""
	case int:
		return typed != 0
	default:
		return value != nil
	}
}

func hasCredentialURL(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return false
	}
	if parsed.User != nil {
		return true
	}
	for key, values := range parsed.Query() {
		key = strings.ToLower(key)
		switch key {
		case "authtoken", "token", "password", "secret", "api_key", "apikey":
			for _, credential := range values {
				if credential != "" {
					return true
				}
			}
		}
	}
	return false
}

func writePrivateConfigFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

// formatFloatSlice formats a float64 slice (e.g. histogram buckets) for YAML
// output, trimming trailing zeros so whole numbers render as "100" rather
// than "100.000000".
func formatFloatSlice(s []float64) string {
	if len(s) == 0 {
		return "[]"
	}
	result := "["
	for i, v := range s {
		if i > 0 {
			result += ", "
		}
		result += strconv.FormatFloat(v, 'g', -1, 64)
	}
	result += "]"
	return result
}

func formatServerPublicSettings(cfg ContactConfig, page ContactPageConfig, help HelpPagesConfig, tracking TrackingConfig, privacy PrivacyConfig) string {
	var out strings.Builder
	out.WriteString("  contact:\n")
	roles := []struct {
		name string
		cfg  ContactRoleConfig
	}{
		{"admin", cfg.Admin},
		{"security", cfg.Security},
		{"abuse", cfg.Abuse},
		{"general", cfg.General},
	}
	for _, role := range roles {
		fmt.Fprintf(&out, "    %s:\n      email: %s\n      webhooks:\n", role.name, strconv.Quote(role.cfg.Email))
		keys := []string{"telegram", "discord", "slack", "mattermost", "pushover", "gotify", "generic"}
		seen := make(map[string]struct{}, len(keys)+len(role.cfg.Webhooks))
		for _, key := range keys {
			fmt.Fprintf(&out, "        %s: %s\n", key, strconv.Quote(role.cfg.Webhooks[key]))
			seen[key] = struct{}{}
		}
		extra := make([]string, 0, len(role.cfg.Webhooks))
		for key := range role.cfg.Webhooks {
			if strings.HasSuffix(key, "_secret") {
				continue
			}
			if _, ok := seen[key]; !ok {
				extra = append(extra, key)
			}
		}
		sort.Strings(extra)
		for _, key := range extra {
			fmt.Fprintf(&out, "        %s: %s\n", strconv.Quote(key), strconv.Quote(role.cfg.Webhooks[key]))
		}
	}
	fmt.Fprintf(&out, "    dpo:\n      name: %s\n      email: %s\n", strconv.Quote(cfg.DPO.Name), strconv.Quote(cfg.DPO.Email))
	fmt.Fprintf(&out, "  pages:\n    contact:\n      enabled: %t\n      captcha: %s\n      captcha_site_key: %s\n      captcha_secret_key: %s\n      success_message: %s\n",
		page.Enabled, strconv.Quote(page.Captcha), strconv.Quote(page.CaptchaSiteKey), strconv.Quote(page.CaptchaSecretKey), strconv.Quote(page.SuccessMessage))
	antispam := page.Antispam
	fmt.Fprintf(&out, "      antispam:\n        honeypot: %t\n        min_fill_seconds: %d\n        max_age_seconds: %d\n        per_ip: %d\n        per_email: %d\n        global: %d\n        window: %s\n        max_links: %d\n        reject_markup: %t\n        blocked_words: %s\n        blocked_email_domains: %s\n        strikes: %d\n        ban_hours: %d\n        review_min_seconds: %d\n        review_max_seconds: %d\n        duplicate_window_hours: %d\n",
		antispam.Honeypot, antispam.MinFillSeconds, antispam.MaxAgeSeconds, antispam.PerIP,
		antispam.PerEmail, antispam.Global, strconv.Quote(antispam.Window), antispam.MaxLinks,
		antispam.RejectMarkup, formatStringSlice(antispam.BlockedWords), formatStringSlice(antispam.BlockedEmailDomains),
		antispam.Strikes, antispam.BanHours, antispam.ReviewMinSeconds, antispam.ReviewMaxSeconds, antispam.DuplicateWindowHours)
	fmt.Fprintf(&out, "    help:\n      content: %s\n      mcp: %s\n", strconv.Quote(help.Content), strconv.Quote(help.MCP))
	fmt.Fprintf(&out, "  tracking:\n    type: %s\n    id: %s\n    url: %s\n",
		strconv.Quote(tracking.Type), strconv.Quote(tracking.ID), strconv.Quote(tracking.URL))
	fmt.Fprintf(&out, "  privacy:\n    data:\n      sold: %t\n      stored_on_server: %t\n", privacy.Data.Sold, privacy.Data.StoredOnServer)
	if len(privacy.Data.Sharing) == 0 {
		out.WriteString("      sharing: []\n")
	} else {
		out.WriteString("      sharing:\n")
	}
	for _, condition := range privacy.Data.Sharing {
		fmt.Fprintf(&out, "        - condition: %s\n          when: %s\n          data: %s\n", strconv.Quote(condition.Condition), strconv.Quote(condition.When), strconv.Quote(condition.Data))
	}
	fmt.Fprintf(&out, "    retention:\n      period: %s\n      export_available: %t\n      deletion_available: %t\n",
		strconv.Quote(privacy.Retention.Period), privacy.Retention.ExportAvailable, privacy.Retention.DeletionAvailable)
	consent := privacy.Consent
	fmt.Fprintf(&out, "    consent:\n      show_until_acknowledged: %t\n      message: %s\n      message_if_sold: %s\n      policy:\n        text: %s\n        url: %s\n        version: %s\n      buttons:\n        decline: %s\n        accept: %s\n      position: %s\n      show_preferences: %t\n      preferences_text: %s\n",
		consent.ShowUntilAcknowledged,
		strconv.Quote(consent.Message), strconv.Quote(consent.MessageIfSold),
		strconv.Quote(consent.Policy.Text), strconv.Quote(consent.Policy.URL), strconv.Quote(consent.Policy.Version),
		strconv.Quote(consent.Buttons.Decline), strconv.Quote(consent.Buttons.Accept),
		strconv.Quote(consent.Position), consent.ShowPreferences, strconv.Quote(consent.PreferencesText))
	fmt.Fprintf(&out, "    cookies:\n      essential:\n        enabled: %t\n        description: %s\n      preferences:\n        enabled: %t\n        description: %s\n      analytics:\n        enabled: %t\n        description: %s\n        description_suffix_not_sold: %s\n        description_suffix_sold: %s\n",
		privacy.Cookies.Essential.Enabled, strconv.Quote(privacy.Cookies.Essential.Description),
		privacy.Cookies.Preferences.Enabled, strconv.Quote(privacy.Cookies.Preferences.Description),
		privacy.Cookies.Analytics.Enabled, strconv.Quote(privacy.Cookies.Analytics.Description),
		strconv.Quote(privacy.Cookies.Analytics.DescriptionSuffixNotSold), strconv.Quote(privacy.Cookies.Analytics.DescriptionSuffixSold))
	out.WriteString("    third_party:\n")
	if len(privacy.ThirdParty.Services) == 0 {
		out.WriteString("      services: []\n")
	} else {
		out.WriteString("      services:\n")
	}
	for _, service := range privacy.ThirdParty.Services {
		fmt.Fprintf(&out, "        - name: %s\n          purpose: %s\n          data_sent: %s\n          policy_url: %s\n",
			strconv.Quote(service.Name), strconv.Quote(service.Purpose), strconv.Quote(service.DataSent), strconv.Quote(service.PolicyURL))
	}
	fmt.Fprintf(&out, "    content:\n      data_collection: %s\n      data_usage: %s\n      data_usage_if_sold: %s\n      data_security: %s\n",
		strconv.Quote(privacy.Content.DataCollection), strconv.Quote(privacy.Content.DataUsage),
		strconv.Quote(privacy.Content.DataUsageIfSold), strconv.Quote(privacy.Content.DataSecurity))
	return strings.TrimSuffix(out.String(), "\n")
}

// formatStringSlice formats a string slice for YAML output
func formatStringSlice(s []string) string {
	if len(s) == 0 {
		return "[]"
	}
	result := "["
	for i, v := range s {
		if i > 0 {
			result += ", "
		}
		result += fmt.Sprintf("\"%s\"", v)
	}
	result += "]"
	return result
}

// formatAllowlist renders server.security.allowlist as a YAML block sequence
func formatAllowlist(entries []AllowlistEntry) string {
	if len(entries) == 0 {
		return "[]"
	}
	var b strings.Builder
	for _, e := range entries {
		_, _ = fmt.Fprintf(&b, "\n      - cidr: %q\n        description: %q", e.CIDR, e.Description)
	}
	return b.String()
}

// formatBlockedIPs renders server.security.blocked_ips as a YAML block sequence
func formatBlockedIPs(entries []BlockedIPEntry) string {
	if len(entries) == 0 {
		return "[]"
	}
	var b strings.Builder
	for _, e := range entries {
		_, _ = fmt.Fprintf(&b, "\n      - cidr: %q\n        reason: %q", e.CIDR, e.Reason)
	}
	return b.String()
}

// formatAnnouncementMessages renders web.announcements.messages as a YAML
// block sequence, per AI.md PART 16 "Announcement Structure".
func formatAnnouncementMessages(messages []AnnouncementMessage) string {
	if len(messages) == 0 {
		return "[]"
	}
	var b strings.Builder
	for _, m := range messages {
		_, _ = fmt.Fprintf(&b,
			"\n      - id: %q\n        type: %q\n        title: %q\n        message: %q\n        start: %q\n        end: %q\n        dismissible: %t",
			m.ID, m.Type, m.Title, m.Message, m.Start, m.End, m.Dismissible)
	}
	return b.String()
}

// formatNotificationEvents renders server.notifications.email.events as a
// YAML block mapping in the fixed key order defined by
// notificationEventOrder, since Go map iteration order is non-deterministic.
func formatNotificationEvents(events map[string]bool) string {
	var b strings.Builder
	for _, key := range notificationEventOrder {
		_, _ = fmt.Fprintf(&b, "\n        %s: %t", key, events[key])
	}
	return b.String()
}

// formatCountryPresets renders server.geoip.presets as a YAML block mapping of
// preset name to an inline list of ISO 3166-1 alpha-2 codes, per AI.md PART 19
// "Country Blocking Presets". Keys are sorted so the file is stable.
func formatCountryPresets(presets map[string][]string) string {
	if len(presets) == 0 {
		return "{}"
	}
	names := make([]string, 0, len(presets))
	for name := range presets {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		_, _ = fmt.Fprintf(&b, "\n      %s: %s", name, formatStringSlice(presets[name]))
	}
	return b.String()
}

// ReloadApplicationConfig reloads configuration from file
func ReloadApplicationConfig() error {
	if configPath == "" {
		return fmt.Errorf("no config path set")
	}
	_, err := LoadApplicationConfig(configPath)
	return err
}

// GetConfiguredServerPort returns the configured port or empty string
func GetConfiguredServerPort() string {
	cfg := GetApplicationConfig()
	return cfg.Server.Port
}

// SetConfiguredServerPort updates the port in configuration
func SetConfiguredServerPort(port string) error {
	mu.Lock()
	defer mu.Unlock()
	if current == nil {
		current = DefaultApplicationConfig()
	}
	current.Server.Port = port
	if configPath != "" {
		return saveConfig(current, configPath)
	}
	return nil
}

// SetUpdateBranch updates the canonical update channel in configuration.
func SetUpdateBranch(branch string) error {
	mu.Lock()
	defer mu.Unlock()
	normalized, ok := NormalizeUpdateBranch(branch)
	if !ok {
		return fmt.Errorf("invalid update branch %q (expected stable, beta, or devel)", branch)
	}
	if current == nil {
		current = DefaultApplicationConfig()
	}
	current.Server.Update.Branch = normalized
	if configPath != "" {
		return saveConfig(current, configPath)
	}
	return nil
}

// SetLastNotifiedVersion persists the newest update version the update_check
// scheduled task has already notified about, so the WARN log + email fire
// once per version rather than on every scheduler run (PART 22).
func SetLastNotifiedVersion(version string) error {
	mu.Lock()
	defer mu.Unlock()
	if current == nil {
		current = DefaultApplicationConfig()
	}
	current.Server.Update.LastNotifiedVersion = version
	if configPath != "" {
		return saveConfig(current, configPath)
	}
	return nil
}

// SetSSLLastExpiryWarningDays persists the smallest expiry-countdown
// threshold (30/14/7/3/1) already warned about for the current certificate,
// so the daily ssl_renewal task's expiry check fires each threshold once
// (PART 17). Pass 0 to clear the state after a successful renewal.
func SetSSLLastExpiryWarningDays(days int) error {
	mu.Lock()
	defer mu.Unlock()
	if current == nil {
		current = DefaultApplicationConfig()
	}
	current.Server.SSL.LastExpiryWarningDays = days
	if configPath != "" {
		return saveConfig(current, configPath)
	}
	return nil
}

// GetTheme returns the current theme
func GetConfiguredWebTheme() string {
	cfg := GetApplicationConfig()
	return cfg.Web.UI.Theme
}

// GetCORS returns the configured CORS allowed origins, defaulting to "*"
func GetConfiguredCORSOrigins() []string {
	cfg := GetApplicationConfig()
	if len(cfg.Server.CORS.AllowedOrigins) == 0 {
		return []string{"*"}
	}
	return cfg.Server.CORS.AllowedOrigins
}
