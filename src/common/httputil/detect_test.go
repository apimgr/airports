package httputil

import (
	"net/http/httptest"
	"testing"
)

func TestClientDetection(t *testing.T) {
	tests := []struct {
		name               string
		userAgent          string
		wantCLI            bool
		wantText           bool
		wantHTTP           bool
		wantNonInteractive bool
	}{
		{name: "our client", userAgent: "airports-cli/1.0", wantCLI: true},
		{name: "text browser", userAgent: "Lynx/2.9", wantText: true},
		{name: "curl", userAgent: "curl/8.0", wantHTTP: true, wantNonInteractive: true},
		{name: "empty user agent", wantHTTP: false, wantNonInteractive: false},
		{name: "regular browser", userAgent: "Mozilla/5.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "https://example.test/", nil)
			r.Header.Set("User-Agent", tt.userAgent)
			if IsOurCLIClient(r) != tt.wantCLI || IsTextBrowser(r) != tt.wantText ||
				IsHTTPTool(r) != tt.wantHTTP || IsNonInteractiveClient(r) != tt.wantNonInteractive {
				t.Fatalf("unexpected classification for %q", tt.userAgent)
			}
		})
	}
}

func TestResponseFormatDetection(t *testing.T) {
	tests := []struct {
		name         string
		path         string
		userAgent    string
		accept       string
		frontendWant string
		apiWant      string
	}{
		{name: "browser", path: "/", userAgent: "Mozilla/5.0", accept: "text/html", frontendWant: "html", apiWant: "json"},
		{name: "our CLI", path: "/", userAgent: "airports-cli/1.0", frontendWant: "json", apiWant: "json"},
		{name: "text browser", path: "/", userAgent: "Lynx/2.9", frontendWant: "nojs", apiWant: "json"},
		{name: "curl", path: "/", userAgent: "curl/8.0", frontendWant: "text", apiWant: "text"},
		{name: "empty agent defaults to browser", path: "/", frontendWant: "html", apiWant: "json"},
		{name: "plain text accept", path: "/", userAgent: "Mozilla/5.0", accept: "text/plain", frontendWant: "text", apiWant: "text"},
		{name: "JSON accept overrides curl detection", path: "/items", userAgent: "curl/8.0", accept: "application/json", frontendWant: "json", apiWant: "json"},
		{name: "JSON accept overrides browser detection", path: "/items", userAgent: "Mozilla/5.0", accept: "application/json", frontendWant: "json", apiWant: "json"},
		{name: "JSON accept takes priority over HTML", path: "/items", userAgent: "Mozilla/5.0", accept: "text/html, application/json", frontendWant: "json", apiWant: "json"},
		{name: "API txt suffix overrides JSON accept", path: "/api/v1/page.txt", userAgent: "Mozilla/5.0", accept: "application/json", frontendWant: "json", apiWant: "text"},
		{name: "unsupported media range is absent", path: "/", userAgent: "Mozilla/5.0", accept: "application/jsonp", frontendWant: "html", apiWant: "json"},
		{name: "zero quality is absent", path: "/", userAgent: "curl/8.0", accept: "application/json;q=0", frontendWant: "text", apiWant: "text"},
		{name: "invalid quality is absent", path: "/", userAgent: "curl/8.0", accept: "application/json;q=1.5", frontendWant: "text", apiWant: "text"},
		{name: "parsed media parameters preserve JSON", path: "/", userAgent: "curl/8.0", accept: `application/json; profile="https://example.test/schema;v=1"; q=0.5`, frontendWant: "json", apiWant: "json"},
		{name: "JSON outranks plain text", path: "/api/v1/page", userAgent: "Mozilla/5.0", accept: "text/plain, application/json", frontendWant: "json", apiWant: "json"},
		{name: "text browser HTML accept keeps no-JS variant", path: "/", userAgent: "Lynx/2.9", accept: "text/html", frontendWant: "nojs", apiWant: "json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "https://example.test"+tt.path, nil)
			r.Header.Set("User-Agent", tt.userAgent)
			if tt.accept != "" {
				r.Header.Set("Accept", tt.accept)
			}
			if got := GetFrontendResponseFormat(r); got != tt.frontendWant {
				t.Errorf("frontend format = %q, want %q", got, tt.frontendWant)
			}
			if got := GetAPIResponseFormat(r); got != tt.apiWant {
				t.Errorf("API format = %q, want %q", got, tt.apiWant)
			}
		})
	}
}
