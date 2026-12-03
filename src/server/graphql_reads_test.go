package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGraphQLPublicReadUnwrapsRESTEnvelope(t *testing.T) {
	service := &Server{}
	reader := service.graphqlPublicRead("/server/about", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/server/about" {
			t.Errorf("request = %s %s, want GET /server/about", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"data":{"privacy_url":"/server/privacy"}}`))
	}))
	request := httptest.NewRequest(http.MethodPost, "/api/graphql", nil)
	result := reader(request, nil)
	if result.Status != http.StatusOK || result.Code != "" {
		t.Fatalf("result = %+v, want a successful read", result)
	}
	data, ok := result.Data.(map[string]interface{})
	if !ok || data["privacy_url"] != "/server/privacy" {
		t.Fatalf("data = %#v, want the unwrapped payload", result.Data)
	}
}

func TestGraphQLHealthReadUsesNamedChecksAndStats(t *testing.T) {
	service := &Server{}
	reader := service.graphqlPublicRead("/api/v1/server/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"healthy","checks":{"database":"ok","cache":"ok"},"stats":{"requests_total":12,"active_connections":2}}`))
	}))
	result := reader(httptest.NewRequest(http.MethodPost, "/api/graphql", nil), nil)
	data := result.Data.(map[string]interface{})
	checks := data["checks"].([]map[string]interface{})
	stats := data["stats"].([]map[string]interface{})
	if len(checks) != 2 || len(stats) != 2 {
		t.Fatalf("checks/stats = %#v / %#v, want two named entries each", checks, stats)
	}
	check := checks[0]
	if check["name"] != "cache" || check["status"] != "ok" {
		t.Fatalf("first check = %#v, want sorted cache entry", check)
	}
	stat := stats[1]
	if stat["name"] != "requests_total" || stat["value"] != float64(12) {
		t.Fatalf("second stat = %#v, want requests_total=12", stat)
	}
}

func TestGraphQLHealthReadReturnsUnhealthyPayload(t *testing.T) {
	service := &Server{}
	reader := service.graphqlPublicRead("/api/v1/server/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"unhealthy","checks":{"database":"error"},"stats":{"requests_total":4}}`))
	}))
	result := reader(httptest.NewRequest(http.MethodPost, "/api/graphql", nil), nil)
	if result.Status != http.StatusOK || result.Code != "" {
		t.Fatalf("result = %+v, want successful GraphQL health data despite REST health status", result)
	}
	data := result.Data.(map[string]interface{})
	if data["status"] != "unhealthy" || len(data["checks"].([]map[string]interface{})) != 1 {
		t.Fatalf("health data = %#v, want unhealthy status and diagnostic check", data)
	}
}
