package server

import (
	"bytes"
	"encoding/json"
	"expvar"
	"fmt"
	"net/http"
	"net/http/pprof"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	cachepkg "github.com/apimgr/airports/src/cache"
	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/config"
	"github.com/go-chi/chi/v5"
)

// registerDebugRoutes registers debug endpoints (--debug/DEBUG=true only).
func (s *Server) registerDebugRoutes(r chi.Router) {
	if s.config == nil {
		return
	}
	if s.routeRegistry == nil {
		s.routeRegistry = &routeRegistry{router: r}
	}

	debugConfig := s.config.Server.Debug
	runtime.SetBlockProfileRate(debugConfig.BlockProfileRate)
	runtime.SetMutexProfileFraction(debugConfig.MutexProfileFraction)
	register := func(path string, handler http.Handler) {
		protected := s.requireOperatorToken(handler)
		s.routeRegistry.Add(Route{
			Method: http.MethodGet, Path: "/debug" + path, Auth: "operator",
			Internal: true, DebugOnly: true, Handler: protected.ServeHTTP,
		})
	}
	if debugConfig.Pprof {
		register("/pprof", http.HandlerFunc(s.handleDebugPprofIndex))
		register("/pprof/cmdline", http.HandlerFunc(s.handleDebugPprofCmdline))
		register("/pprof/profile", http.HandlerFunc(pprof.Profile))
		register("/pprof/symbol", http.HandlerFunc(pprof.Symbol))
		register("/pprof/trace", http.HandlerFunc(pprof.Trace))
		for _, name := range []string{"heap", "goroutine", "allocs", "block", "mutex", "threadcreate"} {
			register("/pprof/"+name, pprof.Handler(name))
		}
	}
	if debugConfig.RuntimeEndpoints {
		register("/vars", http.HandlerFunc(s.handleDebugVars))
	}
	for _, endpoint := range []struct {
		path    string
		handler http.HandlerFunc
	}{
		{path: "/components", handler: s.handleDebugComponents},
		{path: "/config", handler: s.handleDebugConfig},
		{path: "/routes", handler: s.handleDebugRoutes},
		{path: "/cache", handler: s.handleDebugCache},
		{path: "/db", handler: s.handleDebugDB},
		{path: "/scheduler", handler: s.handleDebugScheduler},
		{path: "/memory", handler: s.handleDebugMemory},
		{path: "/goroutines", handler: s.handleDebugGoroutines},
		{path: "/error500", handler: s.handleDebugError500},
	} {
		register(endpoint.path, endpoint.handler)
	}
}

func (s *Server) handleDebugComponents(w http.ResponseWriter, r *http.Request) {
	lang := i18n.FromContext(r.Context())
	theme := r.URL.Query().Get("theme")
	if theme != "light" && theme != "auto" {
		theme = "dark"
	}
	direction := r.URL.Query().Get("dir")
	if direction != "rtl" {
		direction = "ltr"
	}
	stats := map[string]interface{}{}
	usAirportCount := 0
	if s.airports != nil {
		stats = s.airports.Stats()
		usAirportCount = s.airports.GetCountries()["US"]
	}
	s.renderTemplate(w, r, "debug_components", map[string]interface{}{
		"Title":          i18n.TranslateText(lang, "debug_gallery.title"),
		"Theme":          theme,
		"ThemeClass":     "theme-" + theme,
		"Lang":           lang,
		"Dir":            direction,
		"Buttons":        localizeDebugGalleryControls(lang, debugGalleryButtons()),
		"Inputs":         localizeDebugGalleryControls(lang, debugGalleryInputs()),
		"Selects":        localizeDebugGalleryControls(lang, debugGallerySelects()),
		"Textareas":      localizeDebugGalleryControls(lang, debugGalleryTextareas()),
		"Toggles":        localizeDebugGalleryControls(lang, debugGalleryToggles()),
		"Tiles":          localizeDebugGalleryControls(lang, debugGalleryTiles()),
		"Badges":         localizeDebugGalleryControls(lang, debugGalleryBadges()),
		"APIBase":        s.APIBasePath(),
		"AirportCount":   stats["total_airports"],
		"USAirportCount": usAirportCount,
	})
}

type debugGalleryControl struct {
	ID            string
	SizeClass     string
	SizeLabel     string
	State         string
	StateLabel    string
	Disabled      bool
	Busy          bool
	Invalid       bool
	ReadOnly      bool
	Checked       bool
	Indeterminate bool
}

func localizeDebugGalleryControls(lang string, controls []debugGalleryControl) []debugGalleryControl {
	for i := range controls {
		size := strings.ToLower(strings.ReplaceAll(controls[i].SizeLabel, " ", "_"))
		state := strings.ReplaceAll(controls[i].State, "-", "_")
		controls[i].SizeLabel = i18n.TranslateText(lang, "debug_gallery.size."+size)
		controls[i].StateLabel = i18n.TranslateText(lang, "debug_gallery.state."+state)
	}
	return controls
}

func debugGallerySizes(component string) []struct{ Class, Label string } {
	sizes := []struct{ Class, Label string }{{Class: "", Label: "Medium"}}
	sizes = append(sizes, struct{ Class, Label string }{Class: "sm", Label: "Small"})
	sizes = append(sizes, struct{ Class, Label string }{Class: "lg", Label: "Large"})
	if component != "input" && component != "toggle" && component != "badge" {
		sizes = append(sizes, struct{ Class, Label string }{Class: "xl", Label: "Extra large"})
	}
	return sizes
}

func debugGalleryButtons() []debugGalleryControl {
	return debugGalleryControls("btn", []string{"default", "hover", "active", "focus", "disabled", "loading"})
}

func debugGalleryInputs() []debugGalleryControl {
	return debugGalleryControls("input", []string{"default", "hover", "focus", "invalid", "disabled", "read-only"})
}

func debugGallerySelects() []debugGalleryControl {
	return debugGalleryControls("select", []string{"default", "hover", "focus", "invalid", "disabled"})
}

func debugGalleryTextareas() []debugGalleryControl {
	return debugGalleryControls("textarea", []string{"default", "hover", "focus", "invalid", "disabled", "read-only"})
}

func debugGalleryToggles() []debugGalleryControl {
	return debugGalleryControls("toggle", []string{"off", "on", "focus", "off-disabled", "on-disabled"})
}

func debugGalleryTiles() []debugGalleryControl {
	return debugGalleryControls("tile", []string{"default", "hover", "selected", "focus", "disabled"})
}

func debugGalleryBadges() []debugGalleryControl {
	var controls []debugGalleryControl
	for _, variant := range []string{"ok", "warning", "error", "info", "neutral"} {
		for _, size := range []struct{ Class, Label string }{{Class: "", Label: "Medium"}, {Class: "sm", Label: "Small"}, {Class: "lg", Label: "Large"}} {
			controls = append(controls, debugGalleryControl{ID: "badge-" + variant + "-" + strings.ToLower(size.Label), SizeClass: size.Class, SizeLabel: size.Label, State: variant, Checked: true})
		}
	}
	return controls
}

func debugGalleryControls(component string, states []string) []debugGalleryControl {
	var controls []debugGalleryControl
	for _, size := range debugGallerySizes(component) {
		for _, state := range states {
			control := debugGalleryControl{
				ID:        component + "-" + strings.ToLower(strings.ReplaceAll(size.Label+"-"+state, " ", "-")),
				SizeClass: size.Class,
				SizeLabel: size.Label,
				State:     state,
			}
			switch state {
			case "disabled", "off-disabled":
				control.Disabled = true
			case "loading":
				control.Busy = true
			case "invalid":
				control.Invalid = true
			case "read-only":
				control.ReadOnly = true
			case "on", "on-disabled", "selected":
				control.Checked = true
			}
			controls = append(controls, control)
		}
	}
	return controls
}

func (s *Server) handleDebugPprofIndex(w http.ResponseWriter, r *http.Request) {
	request := r.Clone(r.Context())
	urlCopy := *r.URL
	urlCopy.Path += "/"
	request.URL = &urlCopy
	pprof.Index(w, request)
}

// debugBinaryName returns only the executable name, never its command-line arguments.
func debugBinaryName() string {
	if executable, err := os.Executable(); err == nil {
		if name := filepath.Base(executable); name != "." && name != string(filepath.Separator) && name != "" {
			return name
		}
	}
	if len(os.Args) > 0 {
		if name := filepath.Base(os.Args[0]); name != "." && name != string(filepath.Separator) && name != "" {
			return name
		}
	}
	return "airports"
}

// handleDebugPprofCmdline preserves pprof's NUL-terminated response format while
// ensuring process arguments (which may contain credentials) are never exposed.
func (s *Server) handleDebugPprofCmdline(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = fmt.Fprint(w, debugBinaryName(), "\x00")
}

// handleDebugVars serves expvar's JSON document with its unsafe cmdline value
// replaced by the binary name before any bytes are sent to the client.
func (s *Server) handleDebugVars(w http.ResponseWriter, r *http.Request) {
	buffer := &debugResponseBuffer{header: make(http.Header)}
	request := r.Clone(r.Context())
	urlCopy := *r.URL
	urlCopy.RawQuery = ""
	request.URL = &urlCopy
	expvar.Handler().ServeHTTP(buffer, request)

	values := map[string]json.RawMessage{}
	if err := json.Unmarshal(buffer.body.Bytes(), &values); err != nil {
		http.Error(w, "Unable to encode runtime variables", http.StatusInternalServerError)
		return
	}
	cmdline, err := json.Marshal(debugBinaryName())
	if err != nil {
		http.Error(w, "Unable to encode runtime variables", http.StatusInternalServerError)
		return
	}
	values["cmdline"] = cmdline
	body, err := json.Marshal(values)
	if err != nil {
		http.Error(w, "Unable to encode runtime variables", http.StatusInternalServerError)
		return
	}
	for name, entries := range buffer.header {
		if strings.EqualFold(name, "Content-Length") {
			continue
		}
		for _, entry := range entries {
			w.Header().Add(name, entry)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	status := buffer.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

type debugResponseBuffer struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (b *debugResponseBuffer) Header() http.Header            { return b.header }
func (b *debugResponseBuffer) WriteHeader(status int)         { b.status = status }
func (b *debugResponseBuffer) Write(data []byte) (int, error) { return b.body.Write(data) }

// handleDebugError500 uses the themed renderer to provide a deterministic
// 500 response for the E2E error-page check.
func (s *Server) handleDebugError500(w http.ResponseWriter, r *http.Request) {
	s.renderErrorPage(w, r, http.StatusInternalServerError)
}

func (s *Server) requireOperatorToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := bearerCredential(r)
		if !s.operatorTokenMatches(provided) {
			if _, _, validOwner := s.validateOwnerToken(provided); validOwner {
				s.writeErrorJSON(w, r, http.StatusForbidden, "FORBIDDEN", "An operator Bearer token is required for debug endpoints.")
				return
			}
			s.writeErrorJSON(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "A valid operator Bearer token is required.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleDebugDB returns connection pool statistics without exposing the
// database connection string or filesystem path.
func (s *Server) handleDebugDB(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		s.respondItem(w, http.StatusOK, map[string]interface{}{
			"configured": false,
		})
		return
	}

	stats := s.db.Stats()
	s.respondItem(w, http.StatusOK, map[string]interface{}{
		"configured":           true,
		"open_connections":     stats.OpenConnections,
		"in_use":               stats.InUse,
		"idle":                 stats.Idle,
		"wait_count":           stats.WaitCount,
		"wait_duration_ms":     stats.WaitDuration.Milliseconds(),
		"max_open_connections": stats.MaxOpenConnections,
		"max_idle_closed":      stats.MaxIdleClosed,
		"max_idle_time_closed": stats.MaxIdleTimeClosed,
		"max_lifetime_closed":  stats.MaxLifetimeClosed,
	})
}

// handleDebugCache returns cache backend type, availability, and the exact
// usage statistics exposed by the configured backend.
func (s *Server) handleDebugCache(w http.ResponseWriter, r *http.Request) {
	if s.cache == nil {
		s.respondItem(w, http.StatusOK, map[string]interface{}{
			"configured": false,
			"status":     "error",
		})
		return
	}

	driver := ""
	if s.config != nil {
		driver = s.config.Server.Cache.Type
	}
	result := map[string]interface{}{
		"configured": true,
		"driver":     driver,
		"status":     s.checkCache(),
	}
	if provider, ok := s.cache.(cachepkg.MetricsProvider); ok {
		stats := provider.MetricsStats()
		result["statistics_available"] = stats.Enabled
		if stats.Enabled {
			result["hits"] = stats.Hits
			result["misses"] = stats.Misses
			if stats.HasEvictionCount {
				result["evictions"] = stats.Evictions
			}
			if stats.HasSize {
				result["items"] = stats.Items
				result["bytes"] = stats.Bytes
			}
		}
	}
	s.respondItem(w, http.StatusOK, result)
}

// handleDebugConfig returns the current configuration with sensitive
// values (DNS API keys, RFC2136 TSIG secrets) redacted.
func (s *Server) handleDebugConfig(w http.ResponseWriter, r *http.Request) {
	s.respondItem(w, http.StatusOK, config.GetSanitizedApplicationConfig())
}

// handleDebugRoutes returns all registered routes.
func (s *Server) handleDebugRoutes(w http.ResponseWriter, r *http.Request) {
	routes := []map[string]string{}

	walkFunc := func(method string, route string, handler http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		routes = append(routes, map[string]string{
			"method": method,
			"route":  route,
		})
		return nil
	}

	if err := chi.Walk(s.router, walkFunc); err != nil {
		s.respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "errors.route_walk_failed")
		return
	}

	s.respondItem(w, http.StatusOK, map[string]interface{}{
		"count":  len(routes),
		"routes": routes,
	})
}

// handleDebugMemory returns memory statistics.
func (s *Server) handleDebugMemory(w http.ResponseWriter, r *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	s.respondItem(w, http.StatusOK, map[string]interface{}{
		"alloc_mb":       m.Alloc / 1024 / 1024,
		"total_alloc_mb": m.TotalAlloc / 1024 / 1024,
		"sys_mb":         m.Sys / 1024 / 1024,
		"num_gc":         m.NumGC,
		"heap_objects":   m.HeapObjects,
		"goroutines":     runtime.NumGoroutine(),
	})
}

// handleDebugGoroutines returns goroutine count and stack traces.
func (s *Server) handleDebugGoroutines(w http.ResponseWriter, r *http.Request) {
	// 1MB buffer for stack traces
	buf := make([]byte, 1024*1024)
	// true = include all goroutines
	n := runtime.Stack(buf, true)

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf[:n])
}

// handleDebugScheduler returns scheduler task status.
func (s *Server) handleDebugScheduler(w http.ResponseWriter, r *http.Request) {
	if s.scheduler == nil {
		s.respondItem(w, http.StatusOK, map[string]interface{}{
			"configured": false,
			"tasks":      []interface{}{},
		})
		return
	}

	tasks := s.scheduler.List()
	s.respondItem(w, http.StatusOK, map[string]interface{}{
		"configured": true,
		"count":      len(tasks),
		"tasks":      tasks,
	})
}
