package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/common/urlvars"
)

func TestRenderTemplateNegotiatesFrontendFormat(t *testing.T) {
	tests := []struct {
		name        string
		userAgent   string
		accept      string
		contentType string
		contains    string
		omits       string
	}{
		{name: "browser", userAgent: "Mozilla/5.0", accept: "text/html", contentType: "text/html", contains: "<!doctype html"},
		{name: "first party CLI", userAgent: "airports-cli/1.0", contentType: "application/json", contains: `"name": "Airports API"`, omits: "CSRFToken"},
		{name: "HTTP tool", userAgent: "curl/8.0", contentType: "text/plain", contains: "Airport"},
		{name: "text browser", userAgent: "Lynx/2.9", contentType: "text/html", contains: "Airport"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestServer(t)
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("User-Agent", tt.userAgent)
			if tt.accept != "" {
				r.Header.Set("Accept", tt.accept)
			}
			w := httptest.NewRecorder()
			s.renderTemplate(w, r, "home", map[string]interface{}{"Title": "Airport"})
			if got := w.Header().Get("Content-Type"); !strings.Contains(got, tt.contentType) {
				t.Fatalf("Content-Type = %q, want to contain %q", got, tt.contentType)
			}
			if !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(tt.contains)) {
				t.Fatalf("response missing %q: %s", tt.contains, w.Body.String())
			}
			if tt.omits != "" && strings.Contains(w.Body.String(), tt.omits) {
				t.Fatalf("response unexpectedly contains %q", tt.omits)
			}
			if tt.name == "text browser" && strings.Contains(w.Body.String(), "<script") {
				t.Fatalf("no-JS response contains script: %s", w.Body.String())
			}
		})
	}
}

func TestTokenPreferencesJSONNegotiationReturnsNotAcceptable(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	s.Router().ServeHTTP(response, request)
	if response.Code != http.StatusNotAcceptable || !strings.Contains(response.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("token preferences JSON request status/content-type = %d/%q, want 406 JSON", response.Code, response.Header().Get("Content-Type"))
	}
}

func TestRenderTemplatePrefixesURLsForBaseURL(t *testing.T) {
	s := newTestServer(t)
	r := httptest.NewRequest("GET", "/server/help", nil)
	r.RemoteAddr = "198.51.100.10:443"
	r.Header.Set("User-Agent", "Mozilla/5.0")
	r.Header.Set("Accept", "text/html")
	s.config.Server.BaseURL = "/myproject"
	var response *httptest.ResponseRecorder
	handler := TrustedBaseURLMiddleware(s.config.Server.BaseURL)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response = httptest.NewRecorder()
		s.renderTemplate(response, r, "home", map[string]interface{}{"Title": "Airport"})
	}))
	handler.ServeHTTP(httptest.NewRecorder(), r)
	body := response.Body.String()
	for _, want := range []string{
		`data-api-base="/myproject/api/v1"`,
		`href="/myproject/static/css/common.css?v=`,
		`href="/myproject/airports/search"`,
		`href="/myproject/stats"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("base URL rendered page missing %q", want)
		}
	}
}

func TestGeneratedResourcesHonorBaseURL(t *testing.T) {
	s := newTestServer(t)
	s.config.Server.BaseURL = "/myproject"
	s.urlResolver = urlvars.NewURLResolverManager(urlvars.URLResolverOptions{BaseURL: RequestBaseURL})
	publicIPv4, publicIPv6 := urlvars.DiscoveredPublicIP(false), urlvars.DiscoveredPublicIP(true)
	urlvars.SetDiscoveredPublicIPs("", "")
	t.Cleanup(func() { urlvars.SetDiscoveredPublicIPs(publicIPv4, publicIPv6) })
	tests := []struct {
		name    string
		handler http.HandlerFunc
		want    []string
	}{
		{name: "manifest", handler: s.handleManifest, want: []string{`"start_url": "/myproject/"`, `"scope": "/myproject/"`, `"src": "/myproject/static/icons/icon-192.png"`}},
		{name: "service worker", handler: s.handleServiceWorker, want: []string{`const BASE_URL = "/myproject";`, `BASE_URL + '/static/css/common.css?v=`, `offlineFallbackResponse`, `CACHE_TTL_MS = 7 * 24 * 60 * 60 * 1000`}},
		{name: "API discovery", handler: s.handleAPIInfo, want: []string{`/myproject/api/v1/airports`, `/myproject/api/autodiscover`, `/myproject/server/docs/swagger`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest("GET", "/", nil)
			request.RemoteAddr = "198.51.100.10:443"
			response := httptest.NewRecorder()
			handler := TrustedBaseURLMiddleware(s.config.Server.BaseURL)(tc.handler)
			handler.ServeHTTP(response, request)
			for _, want := range tc.want {
				if !strings.Contains(response.Body.String(), want) {
					t.Errorf("response missing %q", want)
				}
			}
		})
	}
	routes := []struct {
		path string
		want []string
	}{
		{path: "/server/docs/swagger", want: []string{`data-spec-url="/myproject/api/v1/server/swagger"`, `href="/myproject/static/css/common.css?v=`, `href="/myproject/server/docs/graphql"`}},
		{path: "/server/docs/graphql", want: []string{`data-endpoint-url="/myproject/api/v1/server/graphql"`, `data-script-sources="/myproject/static/vendor/graphiql/react.production.min.js?v=`, `/myproject/static/vendor/graphiql/react-dom.production.min.js?v=`, `/myproject/static/vendor/graphiql/graphiql.min.js?v=`, `/myproject/static/js/docs-graphql.js?v=`, `src="/myproject/static/js/app.js?v=`, `href="/myproject/server/docs/swagger"`}},
		{path: "/api/swagger"},
	}
	for _, tc := range routes {
		t.Run(tc.path, func(t *testing.T) {
			request := httptest.NewRequest("GET", tc.path, nil)
			request.Host = "localhost"
			request.RemoteAddr = "10.0.0.5:443"
			request.Header.Set("User-Agent", "Mozilla/5.0")
			request.Header.Set("Accept", "text/html")
			request.Header.Set("X-Forwarded-Prefix", "/myproject")
			response := httptest.NewRecorder()
			s.Router().ServeHTTP(response, request)
			for _, want := range tc.want {
				if !strings.Contains(response.Body.String(), want) {
					marker := strings.Index(response.Body.String(), `data-script-sources=`)
					if marker >= 0 {
						end := strings.Index(response.Body.String()[marker:], ">")
						if end >= 0 {
							t.Errorf("response missing %q; script loader element: %s", want, response.Body.String()[marker:marker+end])
							continue
						}
					}
					t.Errorf("response missing %q", want)
				}
			}
			if tc.path == "/api/swagger" {
				var spec map[string]interface{}
				if err := json.Unmarshal(response.Body.Bytes(), &spec); err != nil {
					t.Fatalf("decode OpenAPI response: %v", err)
				}
				if _, exists := spec["servers"]; exists {
					t.Errorf("OpenAPI response included servers without a resolved origin")
				}
			}
		})
	}
}
