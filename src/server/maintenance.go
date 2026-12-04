package server

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	dbpkg "github.com/apimgr/airports/src/db"
	"github.com/go-chi/chi/v5/middleware"
)

const defaultMaintenanceRetryAfter = 30

// StartupMaintenanceHandler keeps the translated health page and its assets
// available while database open/schema recovery is running. Every other route
// is closed with the canonical maintenance error response.
func StartupMaintenanceHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isReadOnlyMethod(r.Method) && (isMaintenanceHealthPath(r.URL.Path) || strings.HasPrefix(r.URL.Path, "/static/") || hasReadReplica(s) && isStartupCacheReadPath(r.URL.Path)) {
			s.Router().ServeHTTP(w, r)
			return
		}
		state := currentHealthRuntimeState()
		reason := "database_connection"
		message := "Database connection failed"
		if state.Maintenance != nil {
			reason = state.Maintenance.Reason
			message = state.Maintenance.Message
		}
		w.Header().Set("Retry-After", maintenanceRetryAfter(s.maintenanceRetryInterval()))
		w.Header().Set("X-Maintenance-Mode", "true")
		w.Header().Set("X-Maintenance-Reason", reason)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		response := ErrorResponse{OK: false, Error: "MAINTENANCE", Message: "Server is in maintenance mode due to: " + message, Details: map[string]interface{}{"reason": reason, "self_healing": true}}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			log.Printf("startup maintenance response encode failed: %v", err)
		}
	})
}

func hasReadReplica(s *Server) bool {
	cacheState, ok := s.db.(interface{ CacheReady() bool })
	return ok && cacheState.CacheReady()
}

func remoteDatabaseUnavailable(database interface{}) bool {
	state, ok := database.(interface{ RemoteAvailable() bool })
	return ok && !state.RemoteAvailable()
}

func isStartupCacheReadPath(path string) bool {
	switch path {
	case "/", "/airports", "/airports/search", "/airports/nearby", "/stats", "/geoip",
		"/server/about", "/server/help", "/server/privacy", "/server/terms",
		"/server/docs/swagger", "/server/docs/graphql", "/server/docs/swagger/theme.css", "/server/docs/graphql/theme.css":
		return true
	}
	if strings.HasPrefix(path, "/airports/") {
		return true
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 || parts[0] != "api" || parts[1] == "" {
		return false
	}
	resource := strings.Join(parts[2:], "/")
	return resource == "airports" || strings.HasPrefix(resource, "airports/") ||
		resource == "stats" || strings.HasPrefix(resource, "stats.") ||
		resource == "geoip" || strings.HasPrefix(resource, "geoip/") || strings.HasPrefix(resource, "geoip.") ||
		resource == "server/swagger" || resource == "server/graphql" || resource == "server/healthz" || resource == "server/help"
}

func isMaintenanceHealthPath(path string) bool {
	return path == "/healthz" || path == "/server/healthz" ||
		path == "/api/healthz" || strings.HasSuffix(path, "/server/healthz") || strings.HasSuffix(path, "/server/healthz.txt")
}

// maintenanceWriteGate allows safe HTTP methods through and rejects all
// other methods while the process is in maintenance state.
func (s *Server) maintenanceWriteGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorStatus, hasMirrorStatus := databaseMirrorStatus(s.db)
		state := currentHealthRuntimeState()
		if state.Maintenance == nil && hasMirrorStatus && (mirrorStatus == dbpkg.MirrorStatusDegraded || mirrorStatus == dbpkg.MirrorStatusReplaying) {
			next.ServeHTTP(w, r)
			return
		}
		if state.Maintenance == nil && hasMirrorStatus && mirrorStatus == dbpkg.MirrorStatusSyncing && isReadOnlyMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		remoteUnavailable := remoteDatabaseUnavailable(s.db)
		if remoteUnavailable && isReadOnlyMethod(r.Method) && (isMaintenanceHealthPath(r.URL.Path) || strings.HasPrefix(r.URL.Path, "/static/") || hasReadReplica(s) && isStartupCacheReadPath(r.URL.Path)) {
			next.ServeHTTP(w, r)
			return
		}
		if isReadOnlyMethod(r.Method) && !remoteUnavailable {
			next.ServeHTTP(w, r)
			return
		}

		maintenance := state.Maintenance
		if maintenance == nil && hasMirrorStatus && mirrorStatus == dbpkg.MirrorStatusSyncing {
			maintenance = &MaintenanceHealthInfo{
				Reason:      "database_sync",
				Message:     "Database synchronization is in progress",
				SelfHealing: SelfHealingHealthStatus{Enabled: false},
			}
		} else if maintenance == nil && remoteUnavailable {
			maintenance = &MaintenanceHealthInfo{
				Reason:      "database_connection",
				Message:     "Database connection failed",
				SelfHealing: SelfHealingHealthStatus{Enabled: true},
			}
		}
		if maintenance == nil {
			next.ServeHTTP(w, r)
			return
		}

		retryAfter := maintenanceRetryAfter(s.maintenanceRetryInterval())
		if maintenance.Reason == "database_sync" {
			retryAfter = "5"
		}
		w.Header().Set("Retry-After", retryAfter)
		w.Header().Set("X-Maintenance-Mode", "true")
		w.Header().Set("X-Maintenance-Reason", maintenance.Reason)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)

		details := map[string]interface{}{
			"reason":       maintenance.Reason,
			"self_healing": maintenance.SelfHealing.Enabled,
		}
		if requestID := middleware.GetReqID(r.Context()); requestID != "" {
			details["request_id"] = requestID
		}
		response := ErrorResponse{
			OK:      false,
			Error:   "MAINTENANCE",
			Message: "Server is in maintenance mode due to: " + maintenance.Message,
			Details: details,
		}
		if err := encodeJSON(w, response); err != nil {
			log.Printf("maintenanceWriteGate: encode error response: %v", err)
		}
	})
}

func databaseMirrorStatus(database interface{}) (dbpkg.MirrorStatus, bool) {
	status, ok := database.(interface{ MirrorStatus() dbpkg.MirrorStatus })
	if ok {
		return status.MirrorStatus(), true
	}
	return "", false
}

func isReadOnlyMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func (s *Server) maintenanceRetryInterval() string {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	if s.config == nil {
		return ""
	}
	return s.config.Server.Maintenance.SelfHealing.RetryInterval
}

func maintenanceRetryAfter(retryInterval string) string {
	duration, err := time.ParseDuration(strings.TrimSpace(retryInterval))
	if err != nil || duration <= 0 {
		return strconv.Itoa(defaultMaintenanceRetryAfter)
	}
	seconds := int(duration.Round(time.Second).Seconds())
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}
