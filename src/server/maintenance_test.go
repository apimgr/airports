package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apimgr/airports/src/config"
	dbpkg "github.com/apimgr/airports/src/db"
)

func TestMaintenanceWriteGateRejectsMutations(t *testing.T) {
	SetHealthRuntimeState(HealthRuntimeState{
		Maintenance: &MaintenanceHealthInfo{
			Reason:      "database_connection",
			Message:     "sensitive caller text must be replaced",
			SelfHealing: SelfHealingHealthStatus{Enabled: true, Attempts: 2},
		},
	})
	t.Cleanup(func() { SetHealthRuntimeState(HealthRuntimeState{}) })

	cfg := config.DefaultApplicationConfig()
	cfg.Server.Maintenance.SelfHealing.RetryInterval = "45s"
	s := &Server{config: cfg, db: mirrorGateTestState{status: dbpkg.MirrorStatusDegraded}}
	nextCalled := false
	handler := s.maintenanceWriteGate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		nextCalled = true
	}))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/airports", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if nextCalled {
		t.Fatal("maintenance write gate passed a POST request to the next handler")
	}
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	for header, want := range map[string]string{
		"Retry-After":          "45",
		"X-Maintenance-Mode":   "true",
		"X-Maintenance-Reason": "database_connection",
		"Content-Type":         "application/json",
	} {
		if got := response.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	var body ErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if body.OK || body.Error != "MAINTENANCE" || body.Message != "Server is in maintenance mode due to: Database connection failed" {
		t.Errorf("body = %+v, want canonical maintenance error", body)
	}
	details, ok := body.Details.(map[string]interface{})
	if !ok {
		t.Fatalf("details type = %T, want map", body.Details)
	}
	if details["reason"] != "database_connection" || details["self_healing"] != true {
		t.Errorf("details = %#v, want reason and self-healing", details)
	}
}

func TestMaintenanceWriteGateAllowsReadOnlyMethods(t *testing.T) {
	SetHealthRuntimeState(HealthRuntimeState{
		Maintenance: &MaintenanceHealthInfo{Reason: "database_connection"},
	})
	t.Cleanup(func() { SetHealthRuntimeState(HealthRuntimeState{}) })

	s := &Server{config: config.DefaultApplicationConfig()}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		t.Run(method, func(t *testing.T) {
			nextCalled := false
			handler := s.maintenanceWriteGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalled = true
				w.WriteHeader(http.StatusNoContent)
			}))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(method, "/server/healthz", nil))
			if !nextCalled || response.Code != http.StatusNoContent {
				t.Errorf("method %s was blocked: called=%t status=%d", method, nextCalled, response.Code)
			}
		})
	}
}

func TestMaintenanceWriteGatePassesWhenInactive(t *testing.T) {
	SetHealthRuntimeState(HealthRuntimeState{})
	t.Cleanup(func() { SetHealthRuntimeState(HealthRuntimeState{}) })
	called := false
	handler := (&Server{}).maintenanceWriteGate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPatch, "/api/v1/airports", nil))
	if !called {
		t.Fatal("inactive maintenance gate blocked a PATCH request")
	}
}

func TestMaintenanceWriteGateServesWritesFromDegradedMirror(t *testing.T) {
	SetHealthRuntimeState(HealthRuntimeState{})
	t.Cleanup(func() { SetHealthRuntimeState(HealthRuntimeState{}) })
	s := &Server{db: mirrorGateTestState{status: dbpkg.MirrorStatusDegraded}}
	called := false
	handler := s.maintenanceWriteGate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/airports", nil))
	if !called || response.Code != http.StatusNoContent {
		t.Fatalf("degraded mirror blocked write: called=%t status=%d", called, response.Code)
	}
}

func TestMaintenanceWriteGateBlocksWritesDuringMirrorSync(t *testing.T) {
	SetHealthRuntimeState(HealthRuntimeState{})
	t.Cleanup(func() { SetHealthRuntimeState(HealthRuntimeState{}) })
	s := &Server{db: mirrorGateTestState{status: dbpkg.MirrorStatusSyncing, available: true}}
	called := false
	handler := s.maintenanceWriteGate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/airports", nil))
	if called || response.Code != http.StatusServiceUnavailable {
		t.Fatalf("syncing mirror write result: called=%t status=%d", called, response.Code)
	}
	if response.Header().Get("Retry-After") != "5" || response.Header().Get("X-Maintenance-Reason") != "database_sync" {
		t.Fatalf("syncing mirror headers = %#v", response.Header())
	}
	var body ErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode maintenance response: %v", err)
	}
	details, ok := body.Details.(map[string]interface{})
	if !ok || details["reason"] != "database_sync" {
		t.Fatalf("syncing mirror details = %#v", body.Details)
	}
}

func TestMaintenanceRetryAfter(t *testing.T) {
	for input, want := range map[string]string{
		"30s":    "30",
		"1500ms": "2",
		"1h":     "3600",
		"0s":     "30",
		"bad":    "30",
	} {
		if got := maintenanceRetryAfter(input); got != want {
			t.Errorf("maintenanceRetryAfter(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestStartupCacheReadPaths(t *testing.T) {
	for path, want := range map[string]bool{
		"/":                              true,
		"/airports/KJFK":                 true,
		"/api/v1/airports/KJFK":          true,
		"/api/v1/server/healthz":         true,
		"/server/docs/swagger/theme.css": true,
		"/server/preferences":            false,
		"/server/security/report":        false,
		"/api/v1/server/auth/check":      false,
		"/api/v1/server/graphql":         true,
		"/api/v1/server/admin/users":     false,
		"/api/v1/unknown/resource":       false,
	} {
		if got := isStartupCacheReadPath(path); got != want {
			t.Errorf("isStartupCacheReadPath(%q) = %t, want %t", path, got, want)
		}
	}
}

type remoteAvailabilityTestState bool

func (state remoteAvailabilityTestState) RemoteAvailable() bool {
	return bool(state)
}

type mirrorGateTestState struct {
	dbpkg.Handle
	status    dbpkg.MirrorStatus
	available bool
}

func (state mirrorGateTestState) MirrorStatus() dbpkg.MirrorStatus {
	return state.status
}

func (state mirrorGateTestState) RemoteAvailable() bool {
	return state.available
}

func TestRemoteDatabaseAvailability(t *testing.T) {
	if !remoteDatabaseUnavailable(remoteAvailabilityTestState(false)) {
		t.Fatal("unavailable remote database was reported available")
	}
	if remoteDatabaseUnavailable(remoteAvailabilityTestState(true)) {
		t.Fatal("available remote database was reported unavailable")
	}
	if remoteDatabaseUnavailable(nil) {
		t.Fatal("database without remote availability state was reported unavailable")
	}
}
