package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestAirportContentRestrictionsFilterPublicResponses(t *testing.T) {
	s := newTestServer(t)
	s.config.Server.GeoIP.ContentRestrictions = map[string][]string{
		"US": {"airport:01a21a4d-4000-76ad-8874-ae2b0b8d0b9d"},
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/airports?limit=25", nil)
	deniedIDs := map[string]struct{}{"airport:01a21a4d-4000-76ad-8874-ae2b0b8d0b9d": {}}
	request = request.WithContext(context.WithValue(request.Context(), contentRestrictionKey{}, deniedIDs))
	response := httptest.NewRecorder()
	s.handleGetAirports(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", response.Code)
	}
	if strings.Contains(response.Body.String(), "John F Kennedy Intl") || !strings.Contains(response.Body.String(), "Los Angeles Intl") {
		t.Fatalf("airport list did not filter the restricted airport: %s", response.Body.String())
	}
	var body struct {
		Pagination struct {
			Total int `json:"total"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if body.Pagination.Total != 2 {
		t.Errorf("filtered total = %d, want 2", body.Pagination.Total)
	}

	detailRequest := httptest.NewRequest(http.MethodGet, "/api/v1/airports/KJFK", nil)
	detailRequest = detailRequest.WithContext(context.WithValue(detailRequest.Context(), contentRestrictionKey{}, deniedIDs))
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("ident", "KJFK")
	detailRequest = detailRequest.WithContext(context.WithValue(detailRequest.Context(), chi.RouteCtxKey, routeContext))
	detail := httptest.NewRecorder()
	s.handleGetAirportByIdent(detail, detailRequest)
	if detail.Code != http.StatusNotFound {
		t.Errorf("restricted detail status = %d, want 404", detail.Code)
	}

	exportRequest := httptest.NewRequest(http.MethodGet, "/api/v1/airports.json", nil)
	exportRequest = exportRequest.WithContext(context.WithValue(exportRequest.Context(), contentRestrictionKey{}, deniedIDs))
	export := httptest.NewRecorder()
	s.handleGetAirportsJSON(export, exportRequest)
	if strings.Contains(export.Body.String(), "John F Kennedy Intl") || strings.Contains(export.Body.String(), "source_id") {
		t.Errorf("JSON export contains restricted or source-only data: %s", export.Body.String())
	}
}
