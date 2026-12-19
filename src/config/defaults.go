package config

import (
	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/i2p"
	paths "github.com/apimgr/airports/src/paths"
	"github.com/apimgr/airports/src/tor"
)

// DefaultApplicationConfig returns the default configuration
func DefaultApplicationConfig() *ApplicationConfig {
	cfg := &ApplicationConfig{
		Server: ServerSettings{
			Port:    "", // Will be set to random 64xxx port
			FQDN:    "",
			Address: "[::]",
			Mode:    "production",
			Debug: DebugConfig{
				Pprof: true, LogQueries: true, LogCache: true,
				MaxBodyLogSize: "10KB", BlockProfileRate: 1,
				MutexProfileFraction: 1, RuntimeEndpoints: true,
			},
			Lang:         "auto",
			APIVersion:   "v1",
			BaseURL:      "/",
			URLDetection: URLDetectionConfig{Learning: true, MinSamples: 3, SampleWindow: "5m", LogChanges: true, LiveReload: true},
			I18n: I18nConfig{
				DefaultLanguage: "en",
				Supported:       i18n.RegisteredLanguageCodes(),
			},
			Update: UpdateConfig{
				Branch:      "stable",
				AutoInstall: false,
				DeferDays:   0,
			},
			Healthz: HealthzConfig{
				Root: HealthzRootConfig{Enabled: false},
			},
			Branding: BrandingConfig{
				Title:       "airports",
				Tagline:     "",
				Description: "",
			},
			SEO: SEOConfig{
				Keywords:       []string{},
				TitleSeparator: " - ",
				OpenGraph:      SEOOpenGraphConfig{Enabled: true, Type: "website"},
				Twitter:        SEOTwitterConfig{Enabled: true, Card: "summary_large_image"},
				Sitemap:        SEOSitemapConfig{MaxURLs: 50000},
				Feed:           SEOFeedConfig{MaxItems: 50},
			},
			User:      "",
			Group:     "",
			PIDFile:   true,
			Daemonize: false,
			SSL: SSLConfig{
				Enabled:    false,
				Cert:       "",
				Key:        "",
				MinVersion: "TLS1.2",
				LetsEncrypt: LetsEncryptConfig{
					Enabled:   false,
					Challenge: "http-01",
					Staging:   false,
				},
			},
			Scheduler: SchedulerConfig{
				Enabled:       true,
				Timezone:      "America/New_York",
				CatchUpWindow: "1h",
				Tasks: SchedulerTasks{
					SSLRenewal:        SSLRenewalConfig{Enabled: true, Schedule: "0 3 * * *"},
					GeoIPUpdate:       TaskConfig{Enabled: true, Schedule: "0 3 * * 0", RetryOnFail: true, RetryDelay: "1h"},
					PublicIPRefresh:   TaskConfig{Enabled: true, Schedule: "@every 12h"},
					BlocklistUpdate:   TaskConfig{Enabled: true, Schedule: "0 4 * * *", RetryOnFail: true, RetryDelay: "1h"},
					CVEUpdate:         TaskConfig{Enabled: true, Schedule: "0 5 * * *", RetryOnFail: true, RetryDelay: "5m"},
					UpdateCheck:       TaskConfig{Enabled: true, Schedule: "0 6 * * *"},
					DiskCheck:         TaskConfig{Enabled: true, Schedule: "@every 5m"},
					DatabaseCheck:     TaskConfig{Enabled: true, Schedule: "@every 1m"},
					TokenCleanup:      TaskConfig{Enabled: true, Schedule: "@every 15m"},
					LogRotation:       TaskConfig{Enabled: true, Schedule: "0 0 * * *"},
					Backup:            BackupTaskConfig{Enabled: true, Schedule: "0 2 * * *"},
					BackupHourly:      TaskConfig{Enabled: false, Schedule: "@hourly"},
					HealthCheck:       TaskConfig{Enabled: true, Schedule: "@every 5m"},
					TorHealth:         TaskConfig{Enabled: true, Schedule: "@every 10m", RetryOnFail: true, RetryDelay: "1m"},
					CookieKeyRotation: TaskConfig{Enabled: true, Schedule: "20 3 * * *"},
					KeyserverRetry:    TaskConfig{Enabled: true, Schedule: "@every 15m"},
					SecurityCleanup:   TaskConfig{Enabled: true, Schedule: "30 3 * * *"},
					IPBlockCleanup:    TaskConfig{Enabled: true, Schedule: "@every 1m"},
					HealthProbe:       TaskConfig{Enabled: true, Schedule: "@every 30s"},
					I2PHealth:         TaskConfig{Enabled: true, Schedule: "@every 10m"},
				},
			},
			RateLimit: RateLimitConfig{
				Read:         RateLimitBucket{Requests: 120, Window: 60},
				Write:        RateLimitBucket{Requests: 10, Window: 60},
				Health:       RateLimitBucket{Requests: 120, Window: 60},
				Strict:       RateLimitBucket{Requests: 10, Window: 900},
				AuthFailures: RateLimitBucket{Requests: 5, Window: 900},
				GlobalBurst:  240,
			},
			Database: DatabaseConfig{
				Driver: "sqlite",
				URL:    "",
				Cache: DatabaseCacheConfig{
					Path:         "",
					SyncInterval: "30s",
					MaxAge:       "1h",
				},
				Pool: DatabasePoolConfig{
					MaxOpen:     25,
					MaxIdle:     5,
					MaxLifetime: "5m",
					MaxIdleTime: "1m",
				},
			},
			CORS:           CORSConfig{AllowedOrigins: []string{"*"}},
			TrustedProxies: TrustedProxiesConfig{Additional: []string{}},
			Limits: LimitsConfig{
				MaxBodySize:  "10MB",
				ReadTimeout:  "30s",
				WriteTimeout: "30s",
				IdleTimeout:  "120s",
			},
			Restore: RestoreConfig{
				MaxArchiveSize:  "1G",
				MaxExpandedSize: "4G",
				MaxFiles:        10000,
				MaxFileSize:     "512M",
				MaxRatio:        100,
			},
			Compression: CompressionConfig{
				Enabled: true,
				Level:   5,
				Types:   append([]string(nil), defaultCompressionTypes...),
			},
			CSRF: CSRFConfig{
				Enabled:     true,
				TokenLength: 32,
				CookieName:  "csrf_token",
				HeaderName:  "X-CSRF-Token",
				Secure:      "auto",
				// GraphQL is a JSON API surface (own CORS/GraphiQL-origin model),
				// not a browser form — exempt by default so the playground's
				// fetch() calls keep working without a hidden csrf_token field.
				ExemptPaths: []string{"/api/graphql", "/server/graphql"},
			},
			Session: SessionConfig{
				CookieName: "session",
				MaxAge:     "0s",
				Secure:     "auto",
				HTTPOnly:   true,
				SameSite:   "lax",
			},
			Tokens: OwnerTokensConfig{
				MaxLinked:     25,
				CookieMaxAge:  "1y",
				IdlePurgeDays: 0,
			},
			Maintenance: MaintenanceConfig{
				SelfHealing: SelfHealingConfig{RetryInterval: "30s", MaxAttempts: 0},
				Cleanup:     CleanupConfig{DiskThreshold: 90, LogRetentionDays: 7, BackupKeepCount: 5},
				Notify:      MaintenanceNotify{OnEnter: true, OnExit: true},
			},
			GeoIP: GeoIPConfig{
				AllowCountries:      []string{},
				DenyCountries:       []string{},
				UnknownBehavior:     "allow",
				TorBehavior:         "allow",
				Presets:             map[string][]string{},
				ContentRestrictions: map[string][]string{},
			},
			Metrics: MetricsConfig{
				Enabled:         true,
				IncludeSystem:   true,
				Root:            MetricsRootConfig{Enabled: true},
				IncludeRuntime:  true,
				DurationBuckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
				SizeBuckets:     []float64{100, 1000, 10000, 100000, 1000000, 10000000},
			},
			Logging: LoggingConfig{
				Level:    "warn",
				Compress: false,
				Syslog:   LogSyslogConfig{Transport: "udp", AppName: "airports", Facility: 1, TLSVerifyPeer: true},
				Access: LogAccessConfig{
					LogFileConfig: LogFileConfig{
						Filename: "access.log",
						Format:   "apache",
						Custom:   "",
						Rotate:   "monthly",
						Keep:     "none",
					},
					LogHealthChecks: false,
				},
				Server: LogFileConfig{
					Filename: "server.log",
					Format:   "text",
					Custom:   "",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Error: LogFileConfig{
					Filename: "error.log",
					Format:   "text",
					Custom:   "",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				App: LogFileConfig{
					Filename: "app.log",
					Format:   "logfmt",
					Custom:   "",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Auth: LogFileConfig{
					Filename: "auth.log",
					Format:   "syslog",
					Custom:   "",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Audit: LogAuditConfig{
					LogFileConfig: LogFileConfig{
						Filename: "audit.log",
						Format:   "json",
						Custom:   "",
						Rotate:   "daily",
						Keep:     "none",
					},
					Enabled: true,
					Events: LogAuditEventsConfig{
						Configuration: true,
						Security:      true,
						Backup:        true,
						Server:        true,
					},
				},
				Security: LogFileConfig{
					Filename: "security.log",
					Format:   "fail2ban",
					Custom:   "",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Debug: LogDebugConfig{
					LogFileConfig: LogFileConfig{
						Filename: "debug.log",
						Format:   "text",
						Custom:   "",
						Rotate:   "weekly,50MB",
						Keep:     "none",
					},
					Enabled: false,
				},
			},
			Privacy: PrivacyConfig{
				Data: DataPolicy{
					Sold:           false,
					StoredOnServer: true,
					Sharing: []SharingCondition{
						{Condition: "analytics", When: "Tracking configured (server.tracking.type set) AND user consents", Data: "Anonymized: page views, browser type, country"},
						{Condition: "email", When: "SMTP configured for sending emails", Data: "Email address, message content"},
						{Condition: "user_initiated", When: "User explicitly shares content (social buttons, exports)", Data: "Whatever user chooses to share"},
					},
				},
				Retention: RetentionPolicy{
					Period:            "Airports does not maintain user accounts or user profiles. Rate-limit records are retained for their configured window and expired records are removed. Request logs follow the configured log rotation and retention settings. Analytics retention is controlled by the configured analytics provider.",
					ExportAvailable:   false,
					DeletionAvailable: false,
				},
				Consent: ConsentConfig{
					Message:               "In accordance with the EU GDPR law this message is being displayed. We use cookies for essential site functionality and, with your consent, for preferences and analytics. Your data is stored on our servers and is never sold.",
					MessageIfSold:         "In accordance with the EU GDPR law this message is being displayed. We use cookies for essential site functionality and, with your consent, for preferences and analytics. Your data may be shared with or sold to third parties as described in our Privacy Policy.",
					ShowUntilAcknowledged: true,
					Position:              "bottom",
					ShowPreferences:       true,
					PreferencesText:       "Manage Preferences",
					Policy: struct {
						Text    string `yaml:"text"`
						URL     string `yaml:"url"`
						Version string `yaml:"version"`
					}{Text: "Privacy Policy", URL: "/server/privacy", Version: "1"},
					Buttons: struct {
						Decline string `yaml:"decline"`
						Accept  string `yaml:"accept"`
					}{Decline: "Decline", Accept: "I Agree"},
				},
				Cookies: CookieCategories{
					Essential:   CookieCategory{Enabled: true, Description: "Required for the site to function. Includes security tokens (CSRF) and site preferences. These cookies are strictly necessary and cannot be disabled."},
					Preferences: CookieCategory{Enabled: true, Description: "Remember your settings such as theme (dark/light), language, and UI preferences. Disabling will reset to defaults on each visit."},
					Analytics: AnalyticsCookie{
						CookieCategory:           CookieCategory{Enabled: true, Description: "Help us understand how visitors use our site to improve the experience."},
						DescriptionSuffixNotSold: "Analytics data is anonymized and never sold.",
						DescriptionSuffixSold:    "Analytics data may be shared with third parties.",
					},
				},
				ThirdParty: ThirdPartyConfig{Services: []ThirdPartyService{}},
				Content: PrivacyContent{
					DataCollection: `**We process only the information needed to provide and protect the service:**

**Operational information:**
- Client IP addresses are used for rate limiting, abuse prevention, and security. Rate-limit storage uses hashed IP identifiers.
- Request details may be recorded in logs when request logging is configured; log retention follows the configured rotation and retention policy.
- GeoIP lookup may use the client IP to select nearby airports. The lookup result is not logged or stored.

**Optional analytics (only when configured and allowed by consent):**
- Page views and browser information may be sent to the configured analytics provider.

**We do not maintain user accounts, user profiles, API keys, or a user-data store.**`,
					DataUsage: `**Information processed by Airports is used to:**

- **Provide airport data:** Serve search, geographic queries, and airport information.
- **Protect the service:** Apply rate limits and detect abuse using hashed client-IP identifiers.
- **Operate the service:** Use request logs only when logging is configured and retain them according to configured policy.
- **Improve the experience:** Send analytics only when a provider is configured and consent permits it.

Airports has no user accounts or user profiles, so it does not provide account data export or account deletion controls.`,
					DataUsageIfSold: `**Information processed by Airports is used to:**

- **Provide airport data:** Serve search, geographic queries, and airport information.
- **Protect the service:** Apply rate limits and detect abuse using hashed client-IP identifiers.
- **Operate the service:** Use request logs only when logging is configured and retain them according to configured policy.
- **Improve the experience:** Send analytics only when a provider is configured and consent permits it.


When the configured sold-data option is enabled, the operator may share or sell data as described in the configured sharing conditions. You can opt out using the control below.`,
					DataSecurity: `**How we protect your data:**

- Rate-limit storage uses hashed client-IP identifiers.
- Request log retention and rotation are controlled by server configuration.
- HTTPS/TLS is used when enabled by the server operator.`,
				},
				Contact: LegacyContactConfig{
					General: "",
					Abuse:   "",
				},
			},
			Contact: ContactConfig{
				Admin:    ContactRoleConfig{Email: "admin@{fqdn}"},
				Security: ContactRoleConfig{Email: "security@{fqdn}"},
				Abuse:    ContactRoleConfig{},
				General:  ContactRoleConfig{},
			},
			Pages: ServerPagesConfig{
				Contact: ContactPageConfig{
					Enabled: true,
					Captcha: "simple",
					Antispam: ContactAntispamConfig{
						Honeypot:             true,
						MinFillSeconds:       3,
						MaxAgeSeconds:        43200,
						PerIP:                5,
						PerEmail:             3,
						Global:               60,
						Window:               "1h",
						MaxLinks:             10,
						RejectMarkup:         true,
						Strikes:              3,
						BanHours:             24,
						ReviewMinSeconds:     2,
						ReviewMaxSeconds:     900,
						DuplicateWindowHours: 24,
					},
					SuccessMessage: "Thank you for your message. We'll respond soon.",
				},
				Help: HelpPagesConfig{
					Content: "Connect an MCP client to use the read-only airport tools. Use `searchAirports` to find airports by name, city, country, or code; `nearbyAirports` and `airportsWithin` for geographic searches; `getAirport` for an airport record; `listCountries` for country data; and `airportStats` for dataset totals. Example prompts: find airports near my coordinates, search for airports serving London, or compare details for KJFK and KLGA. The tools expose the same embedded public dataset as the REST API; no flight tracking or live operational data is available.",
					MCP:     "Read-only tools use the embedded OurAirports dataset; results include airport records and geographic/search results, not live flights or operational status. Use `getAirport` with an ICAO/IATA code such as KJFK for one record; `searchAirports` for names, cities, countries, or codes; `listAirports` for paginated records (limit defaults to 50 and is capped at 1000); `nearbyAirports` with latitude/longitude and an optional radius in miles; `airportsWithin` with min/max latitude and longitude; and `autocompleteAirports` for partial names or codes. `airportStats` summarizes the dataset, while `getAirportsJson`, `getAirportsCsv`, and `getAirportsGeojson` export it in the named format. Coordinates are WGS84 decimal degrees. Example prompts: find airports within 25 miles of 40.64, -73.78; compare KJFK and KLGA; find airports serving London; or export the airport list as CSV. The server exposes MCP tools only; it provides no MCP resources or prompts.",
				},
			},
			Tracking: TrackingConfig{Type: "", ID: "", URL: ""},
			Cache: CacheConfig{
				Type:     "memory",
				Host:     "localhost",
				Port:     6379,
				DB:       0,
				PoolSize: 10,
				MinIdle:  2,
				Timeout:  "5s",
				Prefix:   "airports:",
				TTL:      "1h",
			},
			Security: SecurityConfig{
				Allowlist:  []AllowlistEntry{},
				BlockedIPs: []BlockedIPEntry{},
				Blocklists: BlocklistsConfig{Enabled: true, AutoUpdate: true, Action: "reject", LogBlocked: true, ExtraSources: []BlocklistSourceConfig{}},
				Reports:    SecurityReportsConfig{RetentionDays: 365},
				AbuseDetection: AbuseDetectionConfig{
					RequestFlood: RequestFloodConfig{
						Multiplier:    10,
						BlockDuration: "1h",
					},
					AutoBlockIP: true,
					AutoAlert:   true,
				},
			},
			Backup: BackupConfig{
				EncryptionPassword: "",
				Retention: BackupRetention{
					MaxBackups:   1,
					KeepWeekly:   0,
					KeepMonthly:  0,
					KeepYearly:   0,
					MaxTotalSize: "10%",
				},
			},
			Compliance: ComplianceConfig{
				GDPRAllowedRegions: []string{},
				FedRAMPImpactLevel: "",
			},
			Tor: tor.DefaultTorConfig(),
			I2P: func() i2p.I2PConfig {
				cfg := i2p.DefaultI2PConfig()
				cfg.Enabled = paths.IsRunningInContainer()
				return cfg
			}(),
			Notifications: ServerNotificationsConfig{
				WebUI: NotifyWebUIConfig{
					Position:        "top-right",
					Duration:        3,
					WarningDuration: 5,
				},
				Email: NotifyEmailConfig{
					Enabled: false,
					SMTP: NotifySMTPConfig{
						Host:     "",
						Port:     587,
						Username: "",
						Password: "",
						TLS:      "auto",
					},
					From: NotifyFromConfig{
						Name:  "",
						Email: "",
					},
					ReplyTo: "",
					Events: map[string]bool{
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
					},
				},
				DiskLow:       DiskLowConfig{Enabled: true, ThresholdPercent: 85, Repeat: "24h"},
				DatabaseError: DatabaseErrorConfig{Enabled: true, Failures: 3, Repeat: "24h"},
			},
		},
		Data: DataConfig{CVE: CVEConfig{}, Trivy: TrivyConfig{Enabled: false, Source: "ghcr.io/aquasecurity/trivy-db:2"}},
		Web: WebConfig{
			Headers: WebHeadersConfig{ServerTimingInDebugOnly: true},
			Reports: WebReportsConfig{RateLimitPerMinute: 60, RateLimitPerIPBurst: 10},
			UI: WebUIConfig{
				Theme:   "dark",
				Accent:  "",
				Logo:    "",
				Favicon: "",
				Notifications: NotificationsConfig{
					Enabled: true,
				},
			},
			Announcements: AnnouncementsConfig{
				Enabled:  true,
				Messages: []AnnouncementMessage{},
			},
			LLMS: WebLLMSConfig{
				Enabled:          true,
				IncludeEndpoints: true,
				CustomSections:   []string{},
			},
			Robots: WebRobotsConfig{
				Allow: []string{"/", "/api"},
				Deny:  []string{"/admin", "/debug"},
			},
			Security: WebSecurityConfig{
				Admin:      "",
				ReportURL:  "https://github.com/apimgr/airports/security/advisories/new",
				Contact:    "security@{fqdn}",
				Expires:    "{1year}",
				Policy:     "",
				Keyservers: []string{},
			},
		},
	}
	cfg.Server.Pages.Help.MCP = cfg.Server.Pages.Help.Content
	for _, timeout := range []*string{
		&cfg.Server.Scheduler.Tasks.SSLRenewal.Timeout,
		&cfg.Server.Scheduler.Tasks.GeoIPUpdate.Timeout,
		&cfg.Server.Scheduler.Tasks.PublicIPRefresh.Timeout,
		&cfg.Server.Scheduler.Tasks.BlocklistUpdate.Timeout,
		&cfg.Server.Scheduler.Tasks.CVEUpdate.Timeout,
		&cfg.Server.Scheduler.Tasks.UpdateCheck.Timeout,
		&cfg.Server.Scheduler.Tasks.DiskCheck.Timeout,
		&cfg.Server.Scheduler.Tasks.DatabaseCheck.Timeout,
		&cfg.Server.Scheduler.Tasks.TokenCleanup.Timeout,
		&cfg.Server.Scheduler.Tasks.LogRotation.Timeout,
		&cfg.Server.Scheduler.Tasks.Backup.Timeout,
		&cfg.Server.Scheduler.Tasks.BackupHourly.Timeout,
		&cfg.Server.Scheduler.Tasks.HealthCheck.Timeout,
		&cfg.Server.Scheduler.Tasks.TorHealth.Timeout,
		&cfg.Server.Scheduler.Tasks.CookieKeyRotation.Timeout,
		&cfg.Server.Scheduler.Tasks.KeyserverRetry.Timeout,
		&cfg.Server.Scheduler.Tasks.SecurityCleanup.Timeout,
		&cfg.Server.Scheduler.Tasks.IPBlockCleanup.Timeout,
		&cfg.Server.Scheduler.Tasks.HealthProbe.Timeout,
		&cfg.Server.Scheduler.Tasks.I2PHealth.Timeout,
	} {
		*timeout = "1h"
	}
	return cfg
}

// Load loads configuration from a YAML file
// Auto-migrates from .yaml to .yml extension per BASE.md
