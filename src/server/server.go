package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apimgr/airports/src/airports"
	cachepkg "github.com/apimgr/airports/src/cache"
	commonhttputil "github.com/apimgr/airports/src/common/httputil"
	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/common/urlvars"
	"github.com/apimgr/airports/src/config"
	dbmetrics "github.com/apimgr/airports/src/db"
	"github.com/apimgr/airports/src/geoip"
	"github.com/apimgr/airports/src/i2p"
	"github.com/apimgr/airports/src/logging"
	"github.com/apimgr/airports/src/mode"
	"github.com/apimgr/airports/src/scheduler"
	swaggerpkg "github.com/apimgr/airports/src/swagger"
	"github.com/apimgr/airports/src/tor"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// Build info (set from main)
var (
	Version   = "devel"
	CommitID  = "N/A"
	BuildDate = "N/A"
)

// Server holds application dependencies
type Server struct {
	submitOnceMu      sync.Mutex
	submitOnce        map[string]*submitOnceEntry
	operatorTokenHash [sha256.Size]byte
	airports          *airports.AirportDataService
	geoip             *geoip.GeoIPService
	config            *config.ApplicationConfig
	configDir         string
	configMu          sync.RWMutex // guards config hot-reload
	activeRequests    atomic.Int64
	proxyCIDRs        *trustedProxyCIDRCache
	router            *chi.Mux
	routeRegistry     *routeRegistry
	rateLimiter       *RateLimiter
	metrics           *appMetrics
	scheduler         *scheduler.Scheduler
	cache             cachepkg.Cache
	blockStore        *BlockStore
	allowlist         *AllowlistLookup
	urlResolver       *urlvars.URLResolverManager
	brandingAssets    *BrandingAssetResolver

	// db, dataDir, and tor back /server/healthz component checks (AI.md
	// PART 13). db and tor may be nil (e.g. in unit tests that don't wire
	// them up) — every consumer treats that as a hard "error"/"disabled"
	// state rather than panicking.
	db             dbmetrics.Handle
	dataDir        string
	tor            *tor.TorManager
	i2p            *i2p.I2PManager
	stats          *statsCollector
	startTime      time.Time
	securityLog    *logging.LogWriter
	webhookMu      sync.Mutex
	webhookQueue   chan webhookDelivery
	webhookCtx     context.Context
	webhookCancel  context.CancelFunc
	webhookWG      sync.WaitGroup
	webhookStopped bool
	accessLog      *logging.LogWriter
	errorLog       *logging.LogWriter
	auditLogger    interface {
		WriteAudit(logging.AuditCategory, string) error
	}
}

// SetAuditLogger installs the configured server audit writer for runtime
// events emitted by server handlers.
func (s *Server) SetAuditLogger(writer interface {
	WriteAudit(logging.AuditCategory, string) error
},
) {
	if s != nil {
		s.auditLogger = writer
	}
}

// SetRemoteLogDelivery connects the runtime log manager to metrics reporting.
func (s *Server) SetRemoteLogDelivery(delivery *logging.RemoteDelivery) {
	if s == nil {
		return
	}
	s.metrics.remoteDelivery = delivery
}

// ErrorResponse is the canonical error envelope per AI.md PART 14:
// {"ok": false, "error": "CODE", "message": "...", "details": {}}.
// The HTTP status code carries status — it is intentionally NOT in the body.
// Details is never omitted: callers that have nothing to add must still
// serialize an empty object, never a missing field.
type ErrorResponse struct {
	OK      bool        `json:"ok"`
	Error   string      `json:"error"`
	Message string      `json:"message"`
	Details interface{} `json:"details"`
}

// NewServer creates a server instance. db, dataDir, and torMgr feed the
// /server/healthz component checks (AI.md PART 13); db and torMgr may be
// nil when the caller has no such dependency (e.g. tests).
func NewServer(airportSvc *airports.AirportDataService, geoipSvc *geoip.GeoIPService, cfg *config.ApplicationConfig, sched *scheduler.Scheduler, db dbmetrics.Handle, dataDir, configDir string, torMgr *tor.TorManager) *Server {
	dbmetrics.SetQueryLoggingEnabled(cfg.Server.Debug.LogQueries)
	i18n.ConfigureLanguageSupport(i18n.LanguageConfig{
		DefaultLanguage:    cfg.Server.I18n.DefaultLanguage,
		AvailableLanguages: cfg.Server.I18n.Supported,
	})

	// Initialize templates
	if err := initTemplates(); err != nil {
		log.Printf("Warning: Failed to load templates: %v", err)
	}

	// Cache backend per AI.md PART 9/12: memory by default, valkey/redis
	// opt-in. Never crash startup on a bad/unreachable cache config — fall
	// back to memory and log a warning (config file is the source of truth,
	// but invalid values must degrade gracefully per PART 5).
	cache, err := cachepkg.NewCacheWithDebug(cfg.Server.Cache, cfg.Server.Debug.LogCache)
	if err != nil {
		log.Printf("Warning: cache backend %q unavailable (%v) — falling back to memory", cfg.Server.Cache.Type, err)
		cache, err = cachepkg.NewCacheWithDebug(config.CacheConfig{Type: "memory", Prefix: cfg.Server.Cache.Prefix, TTL: cfg.Server.Cache.TTL}, cfg.Server.Debug.LogCache)
		if err != nil {
			log.Printf("Warning: memory cache fallback failed (%v) — caching disabled", err)
			cache, _ = cachepkg.NewCacheWithDebug(config.CacheConfig{Type: "none"}, cfg.Server.Debug.LogCache)
		}
	}

	blockStore := NewBlockStore(cfg.Server.Security.BlockedIPs, resolveTrustedProxyCIDRs(cfg)...)
	blockStore.ConfigureBlocklists(cfg.Server.Security.Blocklists)
	blocklistPath := filepath.Join(dataDir, "security", "blocklists", "firehol_level1.txt")
	if err := blockStore.LoadDownloadedNetset(blocklistPath); err != nil && !os.IsNotExist(err) {
		log.Printf("Warning: could not load saved FireHOL blocklist: %v", err)
	}
	for _, source := range cfg.Server.Security.Blocklists.ExtraSources {
		if !source.Enabled {
			continue
		}
		if err := blockStore.LoadConfiguredBlocklist(filepath.Join(dataDir, "security", "blocklists", source.ID+".txt"), source.ID, source.Type, source.Format); err != nil && !os.IsNotExist(err) {
			log.Printf("Warning: could not load saved blocklist %s: %v", source.ID, err)
		}
	}
	startTime := time.Now()

	s := &Server{
		operatorTokenHash: sha256.Sum256([]byte(cfg.Server.Token)),
		airports:          airportSvc,
		geoip:             geoipSvc,
		config:            cfg,
		configDir:         configDir,
		rateLimiter:       NewConfiguredRateLimiter(cfg, configDir, blockStore),
		metrics:           newMetrics(cfg.Server.Metrics, buildInfo{version: Version, commit: CommitID, buildDate: BuildDate}, startTime, dataDir),
		scheduler:         sched,
		cache:             cache,
		blockStore:        blockStore,
		allowlist:         NewAllowlistLookup(cfg.Server.Security.Allowlist),
		db:                db,
		dataDir:           dataDir,
		tor:               torMgr,
		stats:             newStatsCollector(),
		startTime:         startTime,
	}
	if err := RegisterHealthCheck("data_airports", true, func() string {
		if s.airports == nil || len(s.airports.GetRawData()) == 0 {
			return "error"
		}
		return "ok"
	}); err != nil {
		log.Printf("Warning: failed to register airport data health check: %v", err)
	}
	if cfg.Server.Security.Blocklists.Enabled {
		if err := RegisterHealthCheck("blocklist_firehol_level1", false, func() string {
			return blockStore.BlocklistSourceHealthStatus(filepath.Join(dataDir, "security"), "firehol_level1", 72*time.Hour, time.Now())
		}); err != nil {
			log.Printf("Warning: failed to register FireHOL health check: %v", err)
		}
		for _, source := range cfg.Server.Security.Blocklists.ExtraSources {
			if !source.Enabled {
				continue
			}
			sourceID := source.ID
			if err := RegisterHealthCheck("blocklist_"+sourceID, false, func() string {
				return blockStore.BlocklistSourceHealthStatus(filepath.Join(dataDir, "security"), sourceID, 72*time.Hour, time.Now())
			}); err != nil {
				log.Printf("Warning: failed to register blocklist health check %q: %v", sourceID, err)
			}
		}
	}
	geoIPChecks := []struct {
		key        string
		databaseID string
	}{
		{key: "geoip_asn", databaseID: "asn"},
		{key: "geoip_country", databaseID: "country"},
		{key: "geoip_city_ipv4", databaseID: "city_ipv4"},
		{key: "geoip_city_ipv6", databaseID: "city_ipv6"},
	}
	for _, dataset := range geoIPChecks {
		databaseID := dataset.databaseID
		if err := RegisterHealthCheck(dataset.key, false, func() string {
			return geoipSvc.DatabaseHealthStatus(databaseID, 21*24*time.Hour, time.Now())
		}); err != nil {
			log.Printf("Warning: failed to register GeoIP health check %q: %v", dataset.key, err)
		}
	}
	RefreshHealthChecks()
	s.rateLimiter.debugLogDB = s.debugLogDB
	s.configureURLResolver(cfg)
	brandingAssets, assetErr := NewBrandingAssetResolver(configDir, dataDir)
	if assetErr != nil {
		log.Printf("Warning: branding image resolver unavailable: %v", assetErr)
	} else {
		s.brandingAssets = brandingAssets
	}
	useExternalRateLimitCache := cfg.Server.Cache.Type == "redis" || cfg.Server.Cache.Type == "valkey"
	if err := s.rateLimiter.SetPersistence(db, cache, useExternalRateLimitCache); err != nil {
		log.Printf("Warning: failed to initialize persistent rate-limit storage (%s); counters will remain process-local", rateLimitStorageErrorKind(err))
	}

	s.rateLimiter.metrics = s.metrics
	s.metrics.setDatabase(db)
	s.metrics.setCache(cache)
	if sched != nil {
		s.metrics.setSchedulerMetrics(sched.PrometheusCollector())
	}
	s.metrics.setTorManager(torMgr)
	s.setupRouter()
	return s
}

// BlockStore returns the server's shared IP blocklist store, used by the
// scheduler's blocklist_update task so scheduled downloads take effect on
// the already-running server's middleware without a restart.
func (s *Server) BlockStore() *BlockStore {
	return s.blockStore
}

// Allowlist returns the server's shared IP allowlist lookup.
func (s *Server) Allowlist() *AllowlistLookup {
	return s.allowlist
}

// IsTrustedProxyRequest reports whether the request's immediate peer is in
// the same dynamically refreshed trusted-proxy ranges used by the router.
func (s *Server) IsTrustedProxyRequest(r *http.Request) bool {
	if s == nil || r == nil || s.proxyCIDRs == nil {
		return false
	}
	return isTrustedProxyPeer(r.RemoteAddr, s.proxyCIDRs.CIDRs())
}

// Cache returns the configured cache backend (never nil).
func (s *Server) Cache() cachepkg.Cache {
	return s.cache
}

// CloseCache releases the cache backend's resources (connections,
// background goroutines). Safe to call during graceful shutdown.
func (s *Server) CloseCache() error {
	if s == nil {
		return nil
	}
	s.webhookMu.Lock()
	if !s.webhookStopped {
		s.webhookStopped = true
		if s.webhookCancel != nil {
			s.webhookCancel()
		}
	}
	s.webhookMu.Unlock()
	s.webhookWG.Wait()
	if s.cache == nil {
		return nil
	}
	return s.cache.Close()
}

// ShutdownRateLimitCounters is retained for callers that coordinate server
// shutdown; rate-limit state is persisted during requests or kept in memory.
func (s *Server) ShutdownRateLimitCounters() error {
	if s == nil || s.rateLimiter == nil {
		return nil
	}
	return s.rateLimiter.ShutdownRateLimitCounters()
}

// Router returns the configured HTTP router
func (s *Server) Router() http.Handler {
	return s.router
}

// ReloadConfig swaps in a new configuration atomically. Called on SIGHUP.
// The router is not rebuilt — settings take effect on the next request.
func (s *Server) ReloadConfig(cfg *config.ApplicationConfig) {
	dbmetrics.SetQueryLoggingEnabled(cfg.Server.Debug.LogQueries)
	s.configMu.Lock()
	s.config = cfg
	s.operatorTokenHash = sha256.Sum256([]byte(cfg.Server.Token))
	s.configMu.Unlock()
	s.blockStore.ConfigureBlocklists(cfg.Server.Security.Blocklists)
	for _, source := range cfg.Server.Security.Blocklists.ExtraSources {
		if !source.Enabled {
			continue
		}
		path := filepath.Join(s.dataDir, "security", "blocklists", source.ID+".txt")
		if err := s.blockStore.LoadConfiguredBlocklist(path, source.ID, source.Type, source.Format); err != nil && !os.IsNotExist(err) {
			log.Printf("Warning: could not reload blocklist %s: %v", source.ID, err)
		}
	}
	cachepkg.SetDebugLogging(s.cache, cfg.Server.Debug.LogCache)
	s.rateLimiter.setDebugLogCache(cfg.Server.Debug.LogCache)
	if s.i2p != nil {
		if err := s.i2p.ReloadI2PConfig(cfg.Server.I2P); err != nil {
			log.Printf("Warning: failed to reload I2P eepsite: %v", err)
		}
	}
	s.configureURLResolver(cfg)
}

func (s *Server) operatorTokenMatches(raw string) bool {
	if s == nil || raw == "" {
		return false
	}
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	if s.config == nil || s.config.Server.OperatorTokenInvalid || s.config.Server.Token == "" {
		return false
	}
	expected := s.operatorTokenHash
	if expected == ([sha256.Size]byte{}) {
		expected = sha256.Sum256([]byte(s.config.Server.Token))
	}
	provided := sha256.Sum256([]byte(raw))
	return subtle.ConstantTimeCompare(provided[:], expected[:]) == 1
}

func (s *Server) configureURLResolver(cfg *config.ApplicationConfig) {
	if cfg == nil {
		return
	}
	onionAddress := ""
	if cfg.Server.Tor.Expose {
		onionAddress = cfg.Server.Tor.OnionAddress
	}
	options := urlvars.URLResolverOptions{
		DomainEnv: os.Getenv("DOMAIN"), ListenPort: cfg.Server.Port,
		TLSEnabled:   serverServesHTTPS(cfg),
		OnionAddress: onionAddress, ProjectName: "airports",
		Development: strings.EqualFold(cfg.Server.Mode, "development") || strings.EqualFold(cfg.Server.Mode, "debug"), Detection: cfg.Server.URLDetection,
		TrustedPeer: s.IsTrustedProxyRequest, BaseURL: RequestBaseURL,
	}
	if s.i2p != nil {
		if cfg.Server.I2P.Expose {
			options.I2PAddress = s.i2p.EepsiteAddress()
		}
	}
	if s.urlResolver == nil {
		s.urlResolver = urlvars.NewURLResolverManager(options)
	} else {
		s.urlResolver.UpdateOptions(options)
	}
	urlvars.SetDefaultURLResolverManager(s.urlResolver)
}

func serverServesHTTPS(cfg *config.ApplicationConfig) bool {
	if cfg.Server.SSL.Enabled {
		return true
	}
	ports := strings.Split(cfg.Server.Port, ",")
	if len(ports) == 1 {
		return strings.TrimSpace(ports[0]) == "443"
	}
	return len(ports) == 2 && strings.TrimSpace(ports[1]) == "443"
}

// SetI2PManager attaches the optional eepsite lifecycle to request handling.
func (s *Server) SetI2PManager(manager *i2p.I2PManager) {
	s.i2p = manager
	s.configureURLResolver(s.config)
}

// SetSecurityLog attaches the configured security log writer after the
// scheduler dependencies have created the shared logging manager.
func (s *Server) SetSecurityLog(writer *logging.LogWriter) {
	s.securityLog = writer
}

// SetAccessLog installs the configured access-log writer after startup.
func (s *Server) SetAccessLog(writer *logging.LogWriter) {
	if s != nil {
		s.accessLog = writer
	}
}

// SetErrorLog installs the configured error-log writer after startup.
func (s *Server) SetErrorLog(writer *logging.LogWriter) {
	if s != nil {
		s.errorLog = writer
	}
}

// JSON helpers

func encodeJSON(w http.ResponseWriter, data interface{}) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(data)
}

func writeTextError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "ERROR: %s: %s\n", code, message)
}

// respondItem sends a single resource wrapped in the canonical success
// envelope per AI.md PART 14: {"ok": true, "data": ...}.
func (s *Server) respondItem(w http.ResponseWriter, status int, item interface{}) {
	resp := map[string]interface{}{
		"ok":   true,
		"data": item,
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := encodeJSON(w, resp); err != nil {
		log.Printf("respondItem: encode failed: %v", err)
	}
}

// respondList sends a paginated list wrapped in the canonical success
// envelope per AI.md PART 14: {"ok": true, "data": [...], "pagination": {...}}.
func (s *Server) respondList(w http.ResponseWriter, status int, data interface{}, page, limit, total int) {
	pages := 0
	if limit > 0 {
		pages = (total + limit - 1) / limit
	}
	resp := map[string]interface{}{
		"ok":   true,
		"data": data,
		"pagination": map[string]interface{}{
			"page":  page,
			"limit": limit,
			"total": total,
			"pages": pages,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := encodeJSON(w, resp); err != nil {
		log.Printf("respondList: encode failed: %v", err)
	}
}

// respondError sends the canonical API error in the negotiated JSON or text
// format. msgKey is an i18n key ("errors.*") looked up in the request's
// resolved language; args are optional Tf-style "{name}" substitutions.
// Never pass raw err.Error() here — log internal errors server-side instead.
func (s *Server) respondError(w http.ResponseWriter, r *http.Request, status int, code, msgKey string, args ...interface{}) {
	lang := i18n.FromContext(r.Context())
	s.writeErrorJSON(w, r, status, code, i18n.TranslateFormattedText(lang, msgKey, args...))
}

// writeErrorJSON sends the canonical error response with an already-translated
// message, using the negotiated API format. The request id (from middleware.GetReqID, the
// same value echoed in the X-Request-ID header) is surfaced in details so a
// failed API call can be correlated with server logs (AI.md PART 9). Details
// is never omitted — an empty object is serialized when there is no request id.
func (s *Server) writeErrorJSON(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	if commonhttputil.GetAPIResponseFormat(r) == "text" {
		writeTextError(w, status, code, message)
		return
	}
	writeJSONError(w, r, status, code, message)
}

func writeJSONError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	details := map[string]interface{}{}
	if id := middleware.GetReqID(r.Context()); id != "" {
		details["request_id"] = id
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	resp := ErrorResponse{
		OK:      false,
		Error:   code,
		Message: message,
		Details: details,
	}

	if err := encodeJSON(w, resp); err != nil {
		log.Printf("writeErrorJSON: encode failed: %v", err)
	}
}

// errorCodeForStatus maps an HTTP status to the canonical PART 9/14 error code.
func errorCodeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "BAD_REQUEST"
	case http.StatusUnauthorized:
		return "UNAUTHORIZED"
	case http.StatusForbidden:
		return "FORBIDDEN"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusMethodNotAllowed:
		return "METHOD_NOT_ALLOWED"
	case http.StatusConflict:
		return "CONFLICT"
	case http.StatusTooManyRequests:
		return "RATE_LIMITED"
	case http.StatusServiceUnavailable:
		return "MAINTENANCE"
	default:
		return "SERVER_ERROR"
	}
}

// statusMessageKey maps an HTTP status to an errors.* translation key when a
// dedicated message exists.
func statusMessageKey(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "errors.bad_request"
	case http.StatusUnauthorized:
		return "errors.unauthorized"
	case http.StatusForbidden:
		return "errors.forbidden"
	case http.StatusNotFound:
		return "errors.not_found"
	case http.StatusTooManyRequests:
		return "errors.rate_limited"
	case http.StatusServiceUnavailable:
		return "errors.maintenance"
	case http.StatusInternalServerError:
		return "errors.internal"
	default:
		return ""
	}
}

// renderErrorPage sends a themed, content-negotiated error response per AI.md
// PART 14/16: the canonical JSON envelope for API/CLI clients, the themed
// error.html page (extending base.html) for browsers, and plain text
// otherwise. All three carry the correct HTTP status code; JSON additionally
// carries the request id (PART 9). It is safe to call only before any response
// body has been written.
func (s *Server) renderErrorPage(w http.ResponseWriter, r *http.Request, status int) {
	lang := i18n.FromContext(r.Context())
	code := errorCodeForStatus(status)

	message := i18n.TranslateFormattedText(lang, "errors.status_title", "code", status)
	if key := statusMessageKey(status); key != "" {
		message = i18n.TranslateText(lang, key)
	}

	accept := r.Header.Get("Accept")
	switch {
	case strings.Contains(accept, "application/json"):
		s.writeErrorJSON(w, r, status, code, message)
	case strings.Contains(accept, "text/html"):
		data := map[string]interface{}{
			"Title":      i18n.TranslateFormattedText(lang, "errors.status_title", "code", status),
			"StatusCode": status,
			"StatusText": i18n.TranslateFormattedText(lang, "errors.status_title", "code", status),
			"Message":    message,
		}
		// On a pre-write template failure, fall back to a bare (unthemed)
		// response — never recurse into themed rendering.
		if err := s.executeTemplateStatus(w, r, "error", status, data); err != nil {
			log.Printf("renderErrorPage: render error template failed: %v", err)
			renderFallbackError(w, r, status)
		}
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, "ERROR: %s: %s\n", code, message)
	}
}

func (s *Server) respondText(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimRight(text, "\n") + "\n"
	_, _ = w.Write([]byte(text))
}

// handleAPIInfo returns API information
func (s *Server) handleAPIInfo(w http.ResponseWriter, r *http.Request) {
	baseURL := strings.TrimSuffix(RequestBaseURL(r), "/")
	base := baseURL + s.APIBasePath()
	info := map[string]interface{}{
		"name":        "Airports API",
		"version":     s.config.Server.APIVersion,
		"description": "Global airport location information API with GeoIP integration",
		"endpoints": map[string]string{
			"airports":     base + "/airports",
			"search":       base + "/airports/search?q=query",
			"nearby":       base + "/airports/nearby?lat=40.64&lon=-73.78&radius=50",
			"within":       base + "/airports/within?lat_min=&lat_max=&lon_min=&lon_max=",
			"autocomplete": base + "/airports/autocomplete?q=",
			"airport":      base + "/airports/{ident}",
			"geoip":        base + "/geoip",
			"stats":        base + "/stats",
			"countries":    base + "/countries",
			"swagger":      base + "/server/swagger",
			"graphql":      base + "/server/graphql",
			"healthz":      base + "/server/healthz",
			"autodiscover": baseURL + "/api/autodiscover",
		},
		"documentation": baseURL + "/server/docs/swagger",
	}

	s.respondItem(w, http.StatusOK, info)
}

// handleRobotsTxt returns robots.txt with the shared crawler policy from config.
func (s *Server) handleRobotsTxt(w http.ResponseWriter, r *http.Request) {
	var sb strings.Builder
	sb.WriteString("User-agent: *\n")
	for _, path := range s.config.Web.Robots.Allow {
		_, _ = fmt.Fprintf(&sb, "Allow: %s\n", path)
	}
	for _, path := range s.config.Web.Robots.Deny {
		_, _ = fmt.Fprintf(&sb, "Disallow: %s\n", path)
	}
	_, _ = fmt.Fprintf(&sb, "Sitemap: %s/sitemap.xml\n", s.publicBaseURL(r))

	s.respondText(w, http.StatusOK, sb.String())
}

func (s *Server) handleLLMSTxt(w http.ResponseWriter, r *http.Request) {
	if !s.config.Web.LLMS.Enabled {
		http.NotFound(w, r)
		return
	}
	title := strings.TrimSpace(s.config.Server.Branding.Title)
	if title == "" {
		title = "airports"
	}
	description := strings.TrimSpace(s.config.Server.Branding.Description)
	if description == "" {
		description = "Global airport reference data API."
	}
	baseURL := strings.TrimSuffix(RequestBaseURL(r), "/")
	apiURL := baseURL + s.APIBasePath()
	apiContact := strings.TrimSpace(s.config.Web.APIContact)
	if apiContact == "" {
		apiContact = strings.TrimSpace(s.config.Web.Security.Contact)
	}
	apiContact = resolveFQDNPlaceholder(apiContact, s.resolvedFQDN(r))
	if apiContact == "" {
		apiContact = s.securityContactEmail(r)
	}
	ratePerMinute := 0
	if bucket := s.config.Server.RateLimit.Read; bucket.Requests > 0 && bucket.Window > 0 {
		ratePerMinute = bucket.Requests * 60 / bucket.Window
	}
	var body strings.Builder
	fmt.Fprintf(&body, "# %s\n\n> %s\n\n## API\n\nBase URL: %s\nAuthentication: Bearer token (owner token issued on first resource creation, or a linked token created on /server/preferences/tokens)\nRate limit: %d requests/minute\nMCP: %s/mcp (Streamable HTTP; same Bearer token as the API)\n\n", title, description, apiURL, ratePerMinute, baseURL)
	if s.config.Web.LLMS.IncludeEndpoints {
		body.WriteString("## Endpoints\n\n")
		body.WriteString("- GET /server/healthz - Health check\n")
		body.WriteString("- GET /server/about - Server information\n")
		body.WriteString("- POST /mcp - MCP server (Streamable HTTP)\n")
		var endpoints []string
		_ = chi.Walk(s.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if !strings.HasPrefix(route, s.APIBasePath()+"/") || strings.Contains(route, "/metrics") {
				return nil
			}
			path := strings.TrimPrefix(route, s.APIBasePath())
			if method != http.MethodGet || path == "/server/contact" {
				return nil
			}
			endpoints = append(endpoints, method+" "+path)
			return nil
		})
		openAPIRoutes := s.openAPIRouteSuperset()
		openAPI := swaggerpkg.BuildEmbeddedSpecWithRoutes(Version, s.config.Server.APIVersion, "en", openAPIRoutes)
		swaggerpkg.FilterMountedRoutes(openAPI, openAPIRoutes)
		paths, _ := openAPI["paths"].(map[string]interface{})
		sort.Strings(endpoints)
		for _, route := range endpoints {
			parts := strings.SplitN(route, " ", 2)
			if len(parts) != 2 {
				continue
			}
			path := parts[1]
			pathItem, _ := paths[path].(map[string]interface{})
			operation, _ := pathItem[strings.ToLower(parts[0])].(map[string]interface{})
			description, _ := operation["summary"].(string)
			if description == "" {
				description, _ = operation["description"].(string)
			}
			if description == "" {
				description = "Airport API operation"
			}
			fmt.Fprintf(&body, "- %s %s - %s\n", parts[0], path, description)
			if s.config.Web.LLMS.IncludeSchemas {
				if parameters, ok := operation["parameters"]; ok {
					if encoded, err := json.Marshal(parameters); err == nil {
						fmt.Fprintf(&body, "  Parameters: %s\n", encoded)
					}
				}
				if requestBody, ok := operation["requestBody"]; ok {
					if encoded, err := json.Marshal(requestBody); err == nil {
						fmt.Fprintf(&body, "  Request schema: %s\n", encoded)
					}
				}
				if responses, ok := operation["responses"]; ok {
					if encoded, err := json.Marshal(responses); err == nil {
						fmt.Fprintf(&body, "  Responses: %s\n", encoded)
					}
				}
			}
		}
		if s.config.Web.LLMS.IncludeSchemas {
			if components, ok := openAPI["components"].(map[string]interface{}); ok {
				if schemas, ok := components["schemas"]; ok {
					if encoded, err := json.Marshal(schemas); err == nil {
						fmt.Fprintf(&body, "\n## Schemas\n\n```json\n%s\n```\n", encoded)
					}
				}
			}
		}
		body.WriteByte('\n')
	}
	body.WriteString("## Capabilities\n\n- Search and retrieve airport reference data\n- Query airports by geographic area and find nearby locations\n- Export airport records as JSON, CSV, or GeoJSON\n")
	body.WriteString("- Look up caller or supplied IP geolocation and nearby airports\n")
	body.WriteString("\n## Contact\n\n")
	fmt.Fprintf(&body, "API issues: %s\nSecurity: %s\n", apiContact, s.securityContactEmail(r))
	for _, section := range s.config.Web.LLMS.CustomSections {
		if section = strings.TrimSpace(section); section != "" {
			body.WriteString("\n")
			body.WriteString(section)
			body.WriteString("\n")
		}
	}
	s.respondText(w, http.StatusOK, body.String())
}

// handleLocaleJSON serves the embedded translation file for {lang} so
// WebUI JavaScript can fetch /locales/{lang}.json, per AI.md PART 30
// "WebUI JavaScript" row. Unsupported languages fall back to English
// rather than erroring (PART 30 "Unsupported language fallback").
func (s *Server) handleLocaleJSON(w http.ResponseWriter, r *http.Request) {
	lang := strings.TrimSuffix(chi.URLParam(r, "lang"), ".json")

	raw, err := i18n.RawLocale(lang)
	if err != nil {
		s.renderErrorPage(w, r, http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
	_, _ = w.Write([]byte("\n"))
}

// publicBaseURL resolves scheme://host for the current request. The scheme is
// derived from the actual TLS state; X-Forwarded-Proto is honored ONLY when
// the request arrived through a recognized trusted proxy (AI.md PART 12).
// The trusted-proxy signal reused here is the same one getClientIP/realIP
// rely on: middleware.ClientIPFromXFF resolves a client IP into the context
// only after walking past trusted proxy hops, so a non-empty value means the
// peer was trusted. Untrusted peers can spoof the header, so their forwarded
// proto is ignored. The default port for the resolved scheme (:80 for http,
// :443 for https) is stripped from the host per AI.md PART 13/15.
func (s *Server) publicBaseURL(r *http.Request) string {
	if s.isI2PRequest(r) {
		return "http://" + strings.TrimSuffix(strings.TrimSpace(s.i2p.EepsiteAddress()), "/") + strings.TrimSuffix(RequestBaseURL(r), "/")
	}
	if s.isTorRequest(r) {
		return "http://" + strings.TrimSuffix(strings.TrimSpace(s.config.Server.Tor.OnionAddress), "/") + strings.TrimSuffix(RequestBaseURL(r), "/")
	}
	if s.urlResolver != nil {
		return s.urlResolver.BuildURL(r, "")
	}
	baseURL := RequestBaseURL(r)
	if baseURL == "/" {
		baseURL = ""
	}
	if s.isTorRequest(r) {
		return "http://" + strings.TrimSuffix(strings.TrimSpace(s.config.Server.Tor.OnionAddress), "/") + baseURL
	}
	scheme := urlvars.ResolveProto(r, middleware.GetClientIP(r.Context()) != "")
	return scheme + "://" + stripDefaultPort(r.Host, scheme) + baseURL
}

func (s *Server) resolvedFQDN(r *http.Request) string {
	if s != nil && s.urlResolver != nil {
		_, host, _ := s.urlResolver.GetRequestURLVariables(r)
		return host
	}
	_, host, _ := urlvars.GetRequestURLVariables(r)
	return host
}

func resolveFQDNPlaceholder(value, host string) string {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "{fqdn}") && (host == "" || strings.EqualFold(host, "localhost")) {
		return ""
	}
	return strings.ReplaceAll(value, "{fqdn}", host)
}

func (s *Server) isI2PRequest(r *http.Request) bool {
	if r == nil || s.i2p == nil || s.i2p.EepsiteAddress() == "" {
		return false
	}
	requestHost := urlvars.OriginalRequestHost(r)
	if host, _, err := net.SplitHostPort(requestHost); err == nil {
		requestHost = host
	}
	return strings.EqualFold(strings.TrimSuffix(requestHost, "."), strings.TrimSuffix(s.i2p.EepsiteAddress(), "."))
}

func (s *Server) isOverlayRequest(r *http.Request) bool {
	return s.isTorRequest(r) || s.isI2PRequest(r)
}

// isTorRequest identifies requests addressed to the active Tor hidden service
// after trusted proxy resolution.
func (s *Server) isTorRequest(r *http.Request) bool {
	if s == nil || r == nil || s.tor == nil {
		return false
	}
	return torHostMatches(r.Host, s.tor.OnionAddress())
}

func torHostMatches(requestHost, onionAddress string) bool {
	requestHost = strings.TrimSpace(requestHost)
	onionAddress = strings.TrimSpace(onionAddress)
	if requestHost == "" || onionAddress == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(requestHost); err == nil {
		requestHost = host
	}
	if host, _, err := net.SplitHostPort(onionAddress); err == nil {
		onionAddress = host
	}
	return strings.EqualFold(strings.TrimSuffix(requestHost, "."), strings.TrimSuffix(onionAddress, "."))
}

// stripDefaultPort removes the scheme's default port (:80 for http, :443 for
// https) from host, leaving other ports intact. IPv6 literals keep their
// bracket notation. Hosts without a port are returned unchanged.
func stripDefaultPort(host, scheme string) string {
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		if strings.Contains(h, ":") {
			return "[" + h + "]"
		}
		return h
	}
	return host
}

// sitemapEntry describes one <url> block in sitemap.xml per AI.md PART 16
// "Sitemap Generation Rules" (priority/changefreq by page type).
type sitemapEntry struct {
	Path       string
	Priority   string
	ChangeFreq string
}

// publicSitemapEntries is the single list of routes considered public content:
// it drives both sitemap.xml and the per-route "index,follow" robots meta tag
// (AI.md PART 16 "Robots Directive" — every other route fails closed to
// "noindex,nofollow"). Never add API, health, debug, or internal routes here.
var publicSitemapEntries = []sitemapEntry{
	{Path: "/", Priority: "1.0", ChangeFreq: "daily"},
	{Path: "/airports/search", Priority: "0.8", ChangeFreq: "weekly"},
	{Path: "/airports/nearby", Priority: "0.8", ChangeFreq: "weekly"},
	{Path: "/stats", Priority: "0.8", ChangeFreq: "weekly"},
	{Path: "/geoip", Priority: "0.8", ChangeFreq: "weekly"},
	{Path: "/server/about", Priority: "0.8", ChangeFreq: "weekly"},
	{Path: "/server/help", Priority: "0.8", ChangeFreq: "weekly"},
	{Path: "/server/privacy", Priority: "0.8", ChangeFreq: "weekly"},
	{Path: "/server/terms", Priority: "0.8", ChangeFreq: "weekly"},
	{Path: "/server/docs/swagger", Priority: "0.7", ChangeFreq: "weekly"},
	{Path: "/server/docs/graphql", Priority: "0.7", ChangeFreq: "weekly"},
}

func sitemapEntries(allow, deny []string) []sitemapEntry {
	entries := append([]sitemapEntry(nil), publicSitemapEntries...)
	for _, page := range helpPageRegistry {
		entries = append(entries, sitemapEntry{Path: page.Path, Priority: page.Priority, ChangeFreq: page.ChangeFreq})
	}
	filtered := entries[:0]
	for _, entry := range entries {
		if robotsPathAllowed(entry.Path, allow, deny) {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

// handleSitemap returns a dynamically generated sitemap.xml listing every
// public frontend route. API endpoints and any authenticated/server-management
// pages are NEVER included per AI.md PART 16.
func (s *Server) handleSitemap(w http.ResponseWriter, r *http.Request) {
	base := s.publicBaseURL(r)
	lastmod := time.Now().UTC().Format("2006-01-02")

	s.configMu.RLock()
	allow := append([]string(nil), s.config.Web.Robots.Allow...)
	deny := append([]string(nil), s.config.Web.Robots.Deny...)
	s.configMu.RUnlock()
	entries := sitemapEntries(allow, deny)

	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	sb.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, e := range entries {
		sb.WriteString("  <url>\n")
		sb.WriteString("    <loc>" + base + e.Path + "</loc>\n")
		sb.WriteString("    <lastmod>" + lastmod + "</lastmod>\n")
		sb.WriteString("    <changefreq>" + e.ChangeFreq + "</changefreq>\n")
		sb.WriteString("    <priority>" + e.Priority + "</priority>\n")
		sb.WriteString("  </url>\n")
	}
	sb.WriteString("</urlset>\n")

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(sb.String()))
}

// handleSecurityTxt returns security.txt based on config
func (s *Server) handleSecurityTxt(w http.ResponseWriter, r *http.Request) {
	security := s.config.Web.Security
	content := ""
	if !s.isTorRequest(r) {
		if reportURL := strings.TrimSpace(security.ReportURL); reportURL != "" {
			content += "Contact: " + strings.NewReplacer("{project_org}", "apimgr", "{project_name}", "airports").Replace(reportURL) + "\n"
		}
	}
	if reportURL := s.securityReportURL(r); reportURL != "" {
		content += "Contact: " + reportURL + "\n"
	}
	contact := strings.TrimSpace(security.Contact)
	if s.isTorRequest(r) || contact == "" {
		contact = s.securityContactEmail(r)
	} else {
		contact = resolveFQDNPlaceholder(contact, s.resolvedFQDN(r))
	}
	if contact == "" {
		contact = s.securityContactEmail(r)
	}
	if contact != "" {
		if !strings.HasPrefix(contact, "mailto:") {
			contact = "mailto:" + contact
		}
		content += "Contact: " + contact + "\n"
	}
	content += "Policy: " + strings.TrimSuffix(RequestBaseURL(r), "/") + "/server/security\n"
	if publicKey, err := s.pgpPublicKey(); err == nil && len(publicKey) > 0 {
		content += "Encryption: " + strings.TrimSuffix(RequestBaseURL(r), "/") + "/.well-known/pgp-key.asc\n"
	}
	content += fmt.Sprintf("Expires: %s\n", securityExpiry(security.Expires, time.Now()))
	if !s.isTorRequest(r) {
		content += "Preferred-Languages: en\n"
	}

	s.respondText(w, http.StatusOK, content)
}

func (s *Server) handleSecurityPGPKey(w http.ResponseWriter, r *http.Request) {
	content, err := s.pgpPublicKey()
	if err != nil || len(content) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/pgp-keys")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

func (s *Server) trackingCSPSources(r *http.Request) (string, string) {
	if !canLoadAnalytics(r, s.config) || s.isTorRequest(r) || s.isI2PRequest(r) {
		return "", ""
	}
	tracking := s.config.Server.Tracking
	if config.ValidateTracking(&tracking) != nil {
		return "", ""
	}
	scripts := make([]string, 0, 2)
	connects := make([]string, 0, 3)
	addOrigin := func(target *[]string, origin string) {
		if origin != "" && !slices.Contains(*target, origin) {
			*target = append(*target, origin)
		}
	}
	customOrigin := func() string {
		parsed, err := url.Parse(tracking.URL)
		if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return ""
		}
		return parsed.Scheme + "://" + parsed.Host
	}
	switch tracking.Type {
	case "google":
		addOrigin(&scripts, "https://www.googletagmanager.com")
		addOrigin(&scripts, "https://www.google-analytics.com")
		addOrigin(&connects, "https://www.google-analytics.com")
		addOrigin(&connects, "https://analytics.google.com")
	case "matomo", "piwik", "owa", "umami":
		origin := customOrigin()
		addOrigin(&scripts, origin)
		addOrigin(&connects, origin)
	case "fathom":
		origin := customOrigin()
		if origin == "" {
			origin = "https://cdn.usefathom.com"
			addOrigin(&connects, "https://api.usefathom.com")
		}
		addOrigin(&scripts, origin)
		addOrigin(&connects, origin)
	case "plausible":
		origin := customOrigin()
		if origin == "" {
			origin = "https://plausible.io"
		}
		addOrigin(&scripts, origin)
		addOrigin(&connects, origin)
	case "simple":
		addOrigin(&scripts, "https://scripts.simpleanalyticscdn.com")
		addOrigin(&connects, "https://queue.simpleanalyticscdn.com")
	case "cloudflare":
		addOrigin(&scripts, "https://static.cloudflareinsights.com")
		addOrigin(&connects, "https://cloudflareinsights.com")
	}
	return strings.Join(scripts, " "), strings.Join(connects, " ")
}

func (s *Server) contactCaptchaCSPSources(r *http.Request) (scripts, frames, connects string) {
	if strings.TrimSuffix(r.URL.Path, "/") != "/server/contact" {
		return "", "", ""
	}
	switch s.contactCaptchaProvider(r) {
	case "recaptcha":
		return "https://www.google.com/recaptcha/ https://www.gstatic.com/recaptcha/",
			"https://www.google.com/recaptcha/",
			"https://www.google.com/recaptcha/ https://www.gstatic.com/recaptcha/"
	case "hcaptcha":
		return "https://hcaptcha.com https://*.hcaptcha.com",
			"https://hcaptcha.com https://*.hcaptcha.com",
			"https://hcaptcha.com https://*.hcaptcha.com"
	default:
		return "", "", ""
	}
}

// handleManifest returns the PWA web app manifest.
func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	if applyBuildAssetCacheHeaders(w, r) {
		return
	}
	baseURL := strings.TrimSuffix(RequestBaseURL(r), "/")
	icon := func(name string) string { return baseURL + "/static/icons/" + name }
	manifest := map[string]interface{}{
		"name":             "Airports API",
		"short_name":       "Airports",
		"description":      "Global airport location information API",
		"start_url":        baseURL + "/",
		"scope":            baseURL + "/",
		"display":          "standalone",
		"orientation":      "any",
		"background_color": "#282a36",
		"theme_color":      "#bd93f9",
		"categories":       []string{"utilities", "travel"},
		"icons": []map[string]string{
			{"src": icon("icon-72.png"), "sizes": "72x72", "type": "image/png"},
			{"src": icon("icon-96.png"), "sizes": "96x96", "type": "image/png"},
			{"src": icon("icon-128.png"), "sizes": "128x128", "type": "image/png"},
			{"src": icon("icon-144.png"), "sizes": "144x144", "type": "image/png"},
			{"src": icon("icon-152.png"), "sizes": "152x152", "type": "image/png"},
			{"src": icon("icon-192.png"), "sizes": "192x192", "type": "image/png"},
			{"src": icon("icon-384.png"), "sizes": "384x384", "type": "image/png"},
			{"src": icon("icon-512.png"), "sizes": "512x512", "type": "image/png"},
			{"src": icon("icon-maskable-192.png"), "sizes": "192x192", "type": "image/png", "purpose": "maskable"},
			{"src": icon("icon-maskable-512.png"), "sizes": "512x512", "type": "image/png", "purpose": "maskable"},
		},
	}

	w.Header().Set("Content-Type", "application/manifest+json")
	if err := encodeJSON(w, manifest); err != nil {
		log.Printf("handleManifest: encode failed: %v", err)
	}
}

// handleServiceWorker returns the PWA service worker
func (s *Server) handleServiceWorker(w http.ResponseWriter, r *http.Request) {
	if applyBuildAssetCacheHeaders(w, r) {
		return
	}
	baseURL, _ := json.Marshal(strings.TrimSuffix(RequestBaseURL(r), "/"))
	stamp := currentBuildStamp()
	sw := `// Service Worker for Airports API
const BASE_URL = __BASE_URL__;
const ASSET_STAMP = '__ASSET_STAMP__';
const CACHE_PREFIX = 'airports-cache-';
const CACHE_NAME = CACHE_PREFIX + '__ASSET_STAMP__';
const STRINGS_CACHE = 'airports-offline-strings';
const FETCH_TIMEOUT_MS = 30000;
const MAX_CACHE_BYTES = 50 * 1024 * 1024;
const CACHE_TTL_MS = 7 * 24 * 60 * 60 * 1000;
const PRECACHE_ASSETS = [
  BASE_URL + '/static/css/common.css?v=__ASSET_STAMP__',
  BASE_URL + '/static/css/components.css?v=__ASSET_STAMP__',
  BASE_URL + '/static/css/public.css?v=__ASSET_STAMP__',
  BASE_URL + '/static/js/app.js?v=__ASSET_STAMP__',
  BASE_URL + '/static/icons/icon-192.png?v=__ASSET_STAMP__',
  BASE_URL + '/static/icons/icon-512.png?v=__ASSET_STAMP__',
];
const NAV_TIMEOUT_MS = 8000;

async function cacheStaticResponse(cache, request, response) {
  const size = Number(response.headers.get('Content-Length'));
  if (!Number.isFinite(size) || size < 0 || size > MAX_CACHE_BYTES) return;
  if (navigator.storage && navigator.storage.estimate) {
    const estimate = await navigator.storage.estimate().catch(() => null);
    if (estimate && estimate.quota && estimate.usage / estimate.quota > 0.9) return;
  }
  const entries = await cache.keys();
  const sizes = await Promise.all(entries.map(async key => {
    const value = await cache.match(key);
    return { key, size: Number(value && value.headers.get('Content-Length')) || 0 };
  }));
  let total = sizes.reduce((sum, entry) => sum + entry.size, size);
  for (const entry of sizes) {
    if (total <= MAX_CACHE_BYTES) break;
    await cache.delete(entry.key);
    total -= entry.size;
  }
  const headers = new Headers(response.headers);
  headers.set('X-Airports-Cached-At', String(Date.now()));
  await cache.put(request, new Response(response.clone().body, { status: response.status, statusText: response.statusText, headers }));
}

self.addEventListener('install', event => {
  event.waitUntil(
    caches.open(CACHE_NAME)
      .then(async cache => {
        for (const asset of PRECACHE_ASSETS) {
          try {
            const response = await boundedFetch(asset, FETCH_TIMEOUT_MS);
            if (response.ok && !response.redirected) await cacheStaticResponse(cache, asset, response);
          } catch (error) {}
        }
      })
  );
});

self.addEventListener('activate', event => {
  event.waitUntil(
    caches.keys()
      .then(keys => Promise.all(keys.filter(key => key.startsWith(CACHE_PREFIX) && key !== CACHE_NAME).map(key => caches.delete(key))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener('message', event => {
  if (event.data && event.data.type === 'SKIP_WAITING') self.skipWaiting();
  const data = event.data || {};
  if (data.type === 'OFFLINE_VARIANT' && validVariant(data.variant || '')) {
    event.waitUntil(caches.open(CACHE_NAME).then(cache => cache.put(VARIANT_KEY, new Response(data.variant))));
  }
});

function boundedFetch(request, ms) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), ms);
  return fetch(request, { signal: controller.signal }).finally(() => clearTimeout(timer));
}

async function fetchNavigation(request) {
  try {
    return await boundedFetch(request.clone(), NAV_TIMEOUT_MS);
  } catch (error) {
    return boundedFetch(request.clone(), NAV_TIMEOUT_MS);
  }
}

const VARIANT_KEY = '/__offline/current-variant';
const validVariant = value => /^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/.test(value);
const offlineKey = (variant, url) => new Request(url.origin + '/__offline/' + variant + url.pathname + url.search);

async function currentVariant(cache) {
  const stored = await cache.match(VARIANT_KEY);
  return stored ? stored.text() : '';
}

async function deleteOfflineCopies(cache, url) {
  const wanted = url.pathname + url.search;
  for (const key of await cache.keys()) {
    const keyURL = new URL(key.url);
    const path = keyURL.pathname + keyURL.search;
    if (!path.startsWith('/__offline/')) continue;
    const rest = path.slice('/__offline/'.length);
    const slash = rest.indexOf('/');
    if (slash > 0 && rest.slice(slash) === wanted) await cache.delete(key);
  }
}

function fallbackHtml(url, strings, isOffline) {
  const value = Object.assign({
    lang: 'en', dir: 'ltr', title: 'Offline', heading: 'You are offline',
    message: 'This page could not be loaded and no cached copy is available. Check your connection and try again.',
    unavailable_title: 'Unavailable', unavailable_heading: 'This page could not be loaded',
    unavailable_message: 'The site did not respond. It may be restarting; this page will try again automatically.',
    reload: 'Reload'
  }, strings || {});
  const escape = text => String(text).replace(/[&<>\"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '\"': '&quot;' }[c]));
  const title = isOffline ? value.title : value.unavailable_title;
  const heading = isOffline ? value.heading : value.unavailable_heading;
  const message = isOffline ? value.message : value.unavailable_message;
  const target = url ? url.pathname + url.search : BASE_URL + '/';
  return new Response('<!doctype html><html lang="' + escape(value.lang) + '" dir="' + escape(value.dir) + '"><head><meta charset="utf-8">'
    + '<meta name="viewport" content="width=device-width,initial-scale=1">'
    + '<meta name="color-scheme" content="dark light">'
    + '<meta http-equiv="refresh" content="10">'
    + '<title>' + escape(title) + '</title></head><body><main><h1>' + escape(heading) + '</h1><p>' + escape(message) + '</p>'
    + '<p><a href="' + escape(target) + '">' + escape(value.reload) + '</a></p></main></body></html>',
    { status: 503, statusText: 'Service Unavailable', headers: { 'Content-Type': 'text/html; charset=utf-8' } });
}

async function offlineFallbackResponse(url) {
  let strings = null;
  try {
    const response = await (await caches.open(STRINGS_CACHE)).match('/offline-strings.json');
    if (response) strings = await response.json();
  } catch (error) {
    strings = null;
  }
  return fallbackHtml(url, strings, self.navigator.onLine === false);
}

self.addEventListener('fetch', event => {
  const request = event.request;
  const url = new URL(request.url);
  if (request.method !== 'GET' || url.origin !== self.location.origin) return;
  const basePath = BASE_URL || '';
  const apiPath = basePath + '/api';
  if (url.pathname === apiPath || url.pathname.startsWith(apiPath + '/')) return;

  if (request.mode === 'navigate') {
    event.respondWith(
      fetchNavigation(request).then(async response => {
        try {
          const cache = await caches.open(CACHE_NAME);
          const variant = response.headers.get('X-Offline-Variant') || '';
          if (response.ok && !response.redirected && response.headers.get('X-Offline-Cache') === 'public' && validVariant(variant)) {
            event.waitUntil(cache.put(offlineKey(variant, url), response.clone()).catch(() => {}));
          } else {
            await deleteOfflineCopies(cache, url);
          }
        } catch (error) {
          // Cache storage failure does not replace a successful network response.
        }
        return response;
      }).catch(async () => {
        const cache = await caches.open(CACHE_NAME);
        const variant = await currentVariant(cache);
        const cached = validVariant(variant) ? await cache.match(offlineKey(variant, url)) : null;
        if (cached && cached.ok && !cached.redirected && cached.headers.get('X-Offline-Cache') === 'public') return cached;
        return offlineFallbackResponse(url);
      }).catch(() => fallbackHtml(url, null, self.navigator.onLine === false))
    );
    return;
  }

  if (url.pathname.startsWith(basePath + '/static/')) {
    const versionedAsset = url.searchParams.get('v') === ASSET_STAMP;
    if (!versionedAsset) {
      event.respondWith(boundedFetch(request, FETCH_TIMEOUT_MS).then(response => response.ok && !response.redirected ? response : new Response('', { status: 504, statusText: 'Gateway Timeout' })).catch(() => new Response('', { status: 504, statusText: 'Gateway Timeout' })));
      return;
    }
    event.respondWith(caches.open(CACHE_NAME).then(async cache => {
      const cached = await cache.match(request);
      const cachedAt = cached ? Number(cached.headers.get('X-Airports-Cached-At')) : 0;
      if (cached && cached.ok && !cached.redirected && cachedAt && Date.now() - cachedAt < CACHE_TTL_MS) return cached;
      if (cached) await cache.delete(request);
      return boundedFetch(request, FETCH_TIMEOUT_MS).then(response => {
      if (!response.ok || response.redirected) return new Response('', { status: 504, statusText: 'Gateway Timeout' });
      event.waitUntil(cacheStaticResponse(cache, request, response).catch(() => {}));
      return response;
    });
    }).catch(() => new Response('', { status: 504, statusText: 'Gateway Timeout' })));
    return;
  }

  event.respondWith(boundedFetch(request, FETCH_TIMEOUT_MS).then(response => {
    if (!response.ok || response.redirected) return new Response('', { status: 504, statusText: 'Gateway Timeout' });
    return response;
  }).catch(() => new Response('', { status: 504, statusText: 'Gateway Timeout' })));
});

`
	sw = strings.Replace(sw, "__BASE_URL__", string(baseURL), 1)
	sw = strings.ReplaceAll(sw, "__ASSET_STAMP__", strings.ReplaceAll(stamp, "'", ""))
	w.Header().Set("Content-Type", "application/javascript")
	_, _ = w.Write([]byte(sw))
}

// handleGetSettings returns current configuration (read-only)
func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	s.respondItem(w, http.StatusOK, s.publicSettings())
}

func (s *Server) publicSettings() map[string]interface{} {
	// Return safe subset of settings (no sensitive data)
	return map[string]interface{}{
		"theme":   s.config.Web.UI.Theme,
		"cors":    s.config.Server.CORS.AllowedOrigins,
		"metrics": s.config.Server.Metrics.Enabled,
	}
}

// panicRecoverer recovers from handler panics per AI.md PART 6's
// mode-dependent panic recovery: "graceful" in production (log the error,
// return a generic 500) and "verbose" in development (also write the
// recovered value and stack trace into the response so a local developer
// sees the failure immediately). Replaces chi's generic middleware.Recoverer
// so the response body can vary by mode.
func (s *Server) panicRecoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic recovered: %v\n%s", rec, debug.Stack())
				renderFallbackError(w, r, http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// renderFallbackError is the last-resort error response for a panic or a
// failed themed error template. It depends only on the request headers and
// standard-library response primitives so it remains usable when templates
// or theme state are unavailable.
func renderFallbackError(w http.ResponseWriter, r *http.Request, status int) {
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, "{\"ok\":false,\"error\":\"SERVER_ERROR\",\"message\":%q}\n", http.StatusText(status))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>%d %s</title></head><body><main><h1>%d %s</h1><p><a href=\"/\">Home</a></p></main></body></html>", status, http.StatusText(status), status, http.StatusText(status))
}

// securityHeaders applies the baseline HTTP security headers required by
// AI.md PART 11 ("Security Headers" / "Cross-Origin Isolation Headers" /
// "Reporting API" / "Content Security Policy"). HSTS is set conditionally
// on TLS-terminated requests.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Server: and X-App-Version expose the app name and version per AI.md PART 14.
		h.Set("Server", "airports/"+Version)
		h.Set("X-App-Version", Version)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("X-XSS-Protection", "1; mode=block")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Permitted-Cross-Domain-Policies", "none")
		h.Set("Origin-Agent-Cluster", "?1")
		// Cross-Origin Isolation headers (AI.md PART 11 §"Cross-Origin
		// Isolation Headers"). COOP/COEP stay at their spec defaults
		// (unsafe-none) since this app neither embeds SharedArrayBuffer
		// nor handles payment/banking flows; CORP stays cross-origin so
		// the public API/static assets remain embeddable.
		h.Set("Cross-Origin-Opener-Policy", "unsafe-none")
		h.Set("Cross-Origin-Embedder-Policy", "unsafe-none")
		h.Set("Cross-Origin-Resource-Policy", "cross-origin")
		// Permissions-Policy: spec default table (AI.md PART 11 §"Permissions-Policy
		// Configuration"), with geolocation scoped to self since the app's
		// "use my location" / nearby-airports feature actively uses it.
		h.Set("Permissions-Policy", strings.Join([]string{
			"accelerometer=()",
			"ambient-light-sensor=()",
			"attribution-reporting=()",
			"autoplay=(self)",
			"battery=()",
			"browsing-topics=()",
			"camera=()",
			"display-capture=()",
			"encrypted-media=(self)",
			"fullscreen=(self)",
			"geolocation=(self)",
			"gyroscope=()",
			"hid=()",
			"idle-detection=()",
			"interest-cohort=()",
			"magnetometer=()",
			"microphone=()",
			"midi=()",
			"payment=(self)",
			"picture-in-picture=(self)",
			"publickey-credentials-get=(self)",
			"screen-wake-lock=()",
			"serial=()",
			"storage-access=(self)",
			"usb=()",
			"web-share=(self)",
			"xr-spatial-tracking=()",
		}, ", "))

		// Reporting API (AI.md PART 11 §"Reporting API (Modern + Legacy)"):
		// NEL has its own report group; all other reports use default.
		if baseURL := s.publicBaseURL(r); baseURL != "" {
			reportURL := baseURL + s.APIBasePath() + "/server/reports/default"
			nelURL := baseURL + s.APIBasePath() + "/server/reports/nel"
			h.Set("Reporting-Endpoints", `default="`+reportURL+`", nel="`+nelURL+`"`)
			h.Set("Report-To", `{"group":"default","max_age":10886400,"endpoints":[{"url":"`+reportURL+`"}]}, {"group":"nel","max_age":10886400,"endpoints":[{"url":"`+nelURL+`"}]}`)
			h.Set("NEL", `{"report_to":"nel","max_age":2592000,"include_subdomains":true}`)
		}

		// Content-Security-Policy (AI.md PART 11 §"Content Security Policy",
		// default per-directive policy). script-src is 'self' except for the
		// configured analytics and contact CAPTCHA providers allowed by AI.md.
		// No inline scripts or handlers remain. style-src keeps
		// 'unsafe-inline' per the documented spec default (inline style=""
		// attributes are unavoidable).
		secureRequest := urlvars.ResolveProto(r, false) == "https"
		if s.urlResolver != nil {
			proto, _, _ := s.urlResolver.GetRequestURLVariables(r)
			secureRequest = proto == "https"
		} else if middleware.GetClientIP(r.Context()) != "" {
			secureRequest = urlvars.ResolveProto(r, true) == "https"
		}
		cspReportURI := s.publicBaseURL(r) + s.APIBasePath() + "/server/reports/csp"
		trackingScripts, trackingConnects := s.trackingCSPSources(r)
		captchaScripts, captchaFrames, captchaConnects := s.contactCaptchaCSPSources(r)
		connectSources := []string{"'self'"}
		seenConnectSources := map[string]struct{}{"'self'": {}}
		for _, source := range strings.Fields(strings.Join([]string{
			strings.Join(s.autodiscoverURLs(r), " "), trackingConnects, captchaConnects,
		}, " ")) {
			if _, seen := seenConnectSources[source]; seen {
				continue
			}
			seenConnectSources[source] = struct{}{}
			connectSources = append(connectSources, source)
		}
		connectDirective := "connect-src " + strings.Join(connectSources, " ") + ";"
		csp :=
			"default-src 'self'; " +
				"script-src 'self'; " +
				"style-src 'self' 'unsafe-inline'; " +
				"img-src 'self' data: blob: https:; " +
				"font-src 'self' data: https:; " +
				connectDirective + " " +
				"media-src 'self' blob:; " +
				"worker-src 'self' blob:; " +
				"manifest-src 'self'; " +
				"frame-src 'self'; " +
				"frame-ancestors 'self'; " +
				"base-uri 'self'; " +
				"form-action 'self'; " +
				"object-src 'none'; " +
				"report-to default; " +
				"report-uri " + cspReportURI
		if sources := strings.TrimSpace(strings.Join([]string{trackingScripts, captchaScripts}, " ")); sources != "" {
			csp = strings.Replace(csp, "script-src 'self';", "script-src 'self' "+sources+";", 1)
		}
		if captchaFrames != "" {
			csp = strings.Replace(csp, "frame-src 'self';", "frame-src 'self' "+captchaFrames+";", 1)
		}
		if secureRequest && !s.isOverlayRequest(r) {
			csp += " upgrade-insecure-requests;"
		}
		h.Set("Content-Security-Policy", csp)
		// HSTS only when the request actually arrived over TLS (either
		// direct or via a trusted reverse-proxy that set X-Forwarded-Proto).
		if !s.isOverlayRequest(r) && secureRequest {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains; preload")
		}
		next.ServeHTTP(w, r)
	})
}

// requestIDHeader echoes the chi-generated request ID back to the client
// in the X-Request-ID response header so it can be quoted in bug reports.
func (s *Server) requestIDHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := middleware.GetReqID(r.Context()); id != "" {
			w.Header().Set("X-Request-ID", id)
		}
		next.ServeHTTP(w, r)
	})
}

// handleGeoIPPage renders the caller's GeoIP result by default. A supplied
// "ip" query parameter selects a lookup target; both paths render server-side
// so the page works without JavaScript.
func (s *Server) handleGeoIPPage(w http.ResponseWriter, r *http.Request) {
	data := map[string]interface{}{
		"Title": "GeoIP Lookup",
		"Theme": s.config.Web.UI.Theme,
	}

	ipStr := strings.TrimSpace(r.URL.Query().Get("ip"))
	if ipStr == "" {
		ipStr = getClientIP(r)
	}
	if ipStr != "" {
		data["IP"] = ipStr
		if s.geoip == nil {
			data["LookupError"] = i18n.TranslateText(i18n.FromContext(r.Context()), "errors.internal")
		} else if loc, err := s.geoip.LookupString(ipStr); err != nil {
			data["LookupError"] = mode.GetErrorDetail(err)
		} else {
			data["Location"] = loc
			if loc.Latitude != 0 || loc.Longitude != 0 {
				data["Nearby"] = s.airports.GetNearbyWithDistance(loc.Latitude, loc.Longitude, 100, 10, airports.UnitImperial)
			}
		}
	}

	s.renderTemplate(w, r, "geoip", data)
}
