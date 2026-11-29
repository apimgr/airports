package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServerReportsAcceptBrowserMediaTypesWithoutEcho(t *testing.T) {
	server := newTestServer(t)
	server.setupRouter()
	for _, test := range []struct {
		path        string
		contentType string
		body        string
	}{
		{path: "/api/v1/server/reports/csp", contentType: "application/csp-report", body: `{"csp-report":{"blocked-uri":"https://example.test/"}}`},
		{path: "/api/v1/server/reports/nel", contentType: "application/reports+json; charset=utf-8", body: `[{"type":"network-error","body":{"type":"tcp.failed"}}]`},
		{path: "/api/v1/server/reports/default", contentType: "application/reports+json", body: `[{"type":"deprecation","body":{"id":"example"}}]`},
		{path: "/api/v1/server/reports/default", contentType: "application/reports+json", body: `[{"type":"csp-violation","body":{"blockedURL":"https://cdn.example.test/script.js","effectiveDirective":"script-src"}}]`},
	} {
		request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
		request.Header.Set("Content-Type", test.contentType)
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, request)
		if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
			t.Errorf("POST report to %s with %q returned status=%d body=%q", test.path, test.contentType, response.Code, response.Body.String())
		}
	}
}

func TestReportSummaryDiscardsMalformedShapes(t *testing.T) {
	for _, test := range []struct {
		name    string
		payload string
	}{
		{name: "invalid JSON", payload: `{`},
		{name: "CSP object without csp-report", payload: `{}`},
		{name: "empty CSP report", payload: `{"csp-report":[]}`},
		{name: "report missing type", payload: `[{"body":{"id":"example"}}]`},
		{name: "report missing body", payload: `[{"type":"deprecation"}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			route := "default"
			if strings.Contains(test.name, "CSP") {
				route = "csp"
			}
			if summary := summarizeReports(route, []byte(test.payload)); summary != (reportSummary{}) {
				t.Fatalf("summarizeReports(%q) = %+v, want empty summary", test.payload, summary)
			}
		})
	}
}

func TestModernCSPReportSummaryAndFields(t *testing.T) {
	payload := []byte(`[{"type":"csp-violation","body":{"blockedURL":"https://cdn.example.test/script.js","effectiveDirective":"script-src"}}]`)
	if summary := summarizeReports("default", payload); summary != (reportSummary{cspCount: 1}) {
		t.Fatalf("summarizeReports() = %+v, want one CSP report", summary)
	}
	blocked, directive := cspReportFields(payload)
	if blocked != "https://cdn.example.test" || directive != "script-src" {
		t.Fatalf("cspReportFields() = (%q, %q)", blocked, directive)
	}
}

func TestServerReportRequiresRouteSpecificMediaType(t *testing.T) {
	server := newTestServer(t)
	server.setupRouter()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/reports/nel", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/csp-report")
	response := httptest.NewRecorder()
	server.router.ServeHTTP(response, request)
	if response.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("NEL with CSP media type returned status=%d, want %d", response.Code, http.StatusUnsupportedMediaType)
	}
}

func TestServerReportRejectsUnsupportedContentType(t *testing.T) {
	server := newTestServer(t)
	server.setupRouter()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/reports/default", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "text/plain")
	response := httptest.NewRecorder()
	server.router.ServeHTTP(response, request)
	if response.Code != http.StatusUnsupportedMediaType || response.Body.Len() != 0 {
		t.Fatalf("unsupported report content type returned status=%d body=%q", response.Code, response.Body.String())
	}
}

func TestServerReportSilentlyDiscardsOversizedBody(t *testing.T) {
	server := newTestServer(t)
	server.setupRouter()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/reports/default", strings.NewReader(`{"data":"too large"}`))
	request.Header.Set("Content-Type", "application/reports+json")
	request.Body = http.MaxBytesReader(httptest.NewRecorder(), request.Body, 4)
	response := httptest.NewRecorder()
	server.router.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
		t.Fatalf("oversized report returned status=%d body=%q, want empty 204", response.Code, response.Body.String())
	}
}

func TestCSPReportFieldsRedactURLDetails(t *testing.T) {
	blocked, directive := cspReportFields([]byte(`{"csp-report":{"blocked-uri":"https://user:password@cdn.example.test/a?access_token=secret&x=1#fragment","violated-directive":"script-src"}}`))
	if blocked != "https://cdn.example.test" || directive != "script-src" {
		t.Fatalf("cspReportFields() = (%q, %q)", blocked, directive)
	}
}

func TestSanitizeReportURLHidesNonHTTPPathsAndPayloads(t *testing.T) {
	for _, input := range []string{"file:///etc/passwd", "data:text/plain,secret", "/private/path", "https://example.test/private?secret=value#fragment", "https://[fd00::1]/private"} {
		if got := sanitizeReportURL(input); strings.Contains(got, "/etc/passwd") || strings.Contains(got, "secret") || strings.Contains(got, "private") || strings.Contains(got, "fragment") {
			t.Errorf("sanitizeReportURL(%q) = %q, leaked private URL detail", input, got)
		}
	}
}
