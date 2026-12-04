package server

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/config"
)

// TestSecurityHeaders covers the securityHeaders middleware, including the
// HSTS conditional (present only over TLS or with X-Forwarded-Proto: https).
func TestSecurityHeaders(t *testing.T) {
	tests := []struct {
		name        string
		forwardedTo string
		useTLS      bool
		wantHSTS    bool
	}{
		{name: "plain http, no hsts", wantHSTS: false},
		{name: "forwarded https header sets hsts", forwardedTo: "https", wantHSTS: true},
		{name: "forwarded https case-insensitive", forwardedTo: "HTTPS", wantHSTS: true},
		{name: "forwarded http does not set hsts", forwardedTo: "http", wantHSTS: false},
		{name: "direct tls sets hsts", useTLS: true, wantHSTS: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestServer(t)

			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})

			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.forwardedTo != "" {
				r.Header.Set("X-Forwarded-Proto", tt.forwardedTo)
			}
			if tt.useTLS {
				r.TLS = &tls.ConnectionState{}
			}
			w := httptest.NewRecorder()

			trustedHeaders := TrustedClientIPFromHeaders(defaultTrustedProxyCIDRs...)
			if tt.forwardedTo != "" {
				r.RemoteAddr = "10.0.0.5:443"
				r.Header.Set("X-Forwarded-For", "203.0.113.5")
			}
			trustedHeaders(s.securityHeaders(next)).ServeHTTP(w, r)

			if !called {
				t.Fatal("next handler was not called")
			}

			hsts := w.Header().Get("Strict-Transport-Security")
			if tt.wantHSTS && hsts == "" {
				t.Error("expected Strict-Transport-Security header to be set, got none")
			}
			if !tt.wantHSTS && hsts != "" {
				t.Errorf("expected no Strict-Transport-Security header, got %q", hsts)
			}

			if w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want %q", w.Header().Get("X-Content-Type-Options"), "nosniff")
			}
			if w.Header().Get("X-Frame-Options") == "" {
				t.Error("expected X-Frame-Options header to be set")
			}
			if w.Header().Get("Content-Security-Policy") == "" {
				t.Error("expected Content-Security-Policy header to be set")
			}
		})
	}
}

func TestSecurityHeadersCSPProtocolAndDiscoveredOrigins(t *testing.T) {
	t.Setenv("DOMAIN", "configured.example.test")
	s := newTestServer(t)
	s.proxyCIDRs = newTrustedProxyCIDRCache(func() *config.ApplicationConfig { return s.config })
	s.configureURLResolver(s.config)
	for _, test := range []struct {
		name          string
		url           string
		remoteAddr    string
		forwardedFor  string
		forwardedTo   string
		forwardedHost string
		wantUpgrade   bool
		wantOrigin    string
		omitOrigin    string
	}{
		{name: "plain http", url: "http://airports.example.test/", wantOrigin: "http://configured.example.test", omitOrigin: "https://attacker.example.test"},
		{name: "direct https", url: "https://airports.example.test/", wantUpgrade: true, wantOrigin: "https://configured.example.test"},
		{name: "trusted proxy https", url: "http://airports.example.test/", remoteAddr: "10.0.0.5:443", forwardedFor: "203.0.113.5", forwardedTo: "https", forwardedHost: "proxy.example.test", wantUpgrade: true, wantOrigin: "https://configured.example.test"},
		{name: "untrusted forwarded host", url: "http://airports.example.test/", remoteAddr: "203.0.113.8:443", forwardedFor: "203.0.113.5", forwardedTo: "https", forwardedHost: "attacker.example.test", wantOrigin: "http://configured.example.test", omitOrigin: "https://attacker.example.test"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.url, nil)
			if test.remoteAddr != "" {
				request.RemoteAddr = test.remoteAddr
			}
			if test.forwardedFor != "" {
				request.Header.Set("X-Forwarded-For", test.forwardedFor)
			}
			if test.forwardedTo != "" {
				request.Header.Set("X-Forwarded-Proto", test.forwardedTo)
			}
			if test.forwardedHost != "" {
				request.Header.Set("X-Forwarded-Host", test.forwardedHost)
			}
			response := httptest.NewRecorder()
			handler := trustedClientIPFromCIDRSource(s.proxyCIDRs.CIDRs)(trustedBaseURLMiddlewareWithCIDRSource(s.config.Server.BaseURL, s.proxyCIDRs.CIDRs)(s.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))))
			handler.ServeHTTP(response, request)
			policy := response.Header().Get("Content-Security-Policy")
			if got := strings.Contains(policy, "upgrade-insecure-requests"); got != test.wantUpgrade {
				t.Errorf("upgrade-insecure-requests present = %t, want %t; CSP=%q", got, test.wantUpgrade, policy)
			}
			if !strings.Contains(policy, test.wantOrigin) {
				t.Errorf("CSP connect-src is missing %q: %q", test.wantOrigin, policy)
			}
			if test.omitOrigin != "" && strings.Contains(policy, test.omitOrigin) {
				t.Errorf("CSP connect-src contains untrusted origin %q: %q", test.omitOrigin, policy)
			}
		})
	}
}

func TestRedactSecurityReportTokenMiddleware(t *testing.T) {
	var gotPath, gotQuery, gotToken string
	handler := redactSecurityReportTokenMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotToken = securityStatusToken(r)
	}))
	request := httptest.NewRequest(http.MethodGet, "/server/security/report/sec_0123456789abcdef?token=secret-value&lang=en", nil)
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if gotPath != "/server/security/report/sec_0123456789abcdef" {
		t.Fatalf("path = %q", gotPath)
	}
	if strings.Contains(gotQuery, "secret-value") || strings.Contains(gotQuery, "token=") {
		t.Fatalf("access-log request URL retained token: %q", gotQuery)
	}
	if !strings.Contains(gotQuery, "lang=en") {
		t.Fatalf("non-sensitive query was removed: %q", gotQuery)
	}
	if gotToken != "secret-value" {
		t.Fatalf("securityStatusToken() = %q", gotToken)
	}
}

func TestSecurityHeadersDoNotTreatCircuitIDAsTorWithoutActiveOnion(t *testing.T) {
	s := newTestServer(t)
	s.config.Server.Tor.OnionAddress = "exampleexampleexampleexampleexampleexampleexampleexample.onion"
	r := httptest.NewRequest(http.MethodGet, "http://exampleexampleexampleexampleexampleexampleexampleexample.onion/", nil)
	r = r.WithContext(context.WithValue(r.Context(), torCircuitContextKey{}, "fc00::1234"))
	r.TLS = &tls.ConnectionState{}
	r.RemoteAddr = "10.0.0.5:443"
	r.Header.Set("X-Forwarded-For", "203.0.113.5")
	r.Header.Set("X-Forwarded-Host", "clearnet.example.com")
	r.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	TrustedClientIPFromHeaders(defaultTrustedProxyCIDRs...)(s.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))).ServeHTTP(w, r)

	if got := w.Header().Get("Strict-Transport-Security"); got == "" {
		t.Error("active TLS request without an active onion address must retain HSTS")
	}
	if got := w.Header().Get("Content-Security-Policy"); !strings.Contains(got, "upgrade-insecure-requests") {
		t.Errorf("CSP = %q, want clearnet insecure-request upgrade", got)
	}
	if got := w.Header().Get("Reporting-Endpoints"); !strings.Contains(got, "https://localhost") {
		t.Errorf("Reporting-Endpoints = %q, want the configured clearnet origin", got)
	}
	if got := w.Header().Get("Reporting-Endpoints"); !strings.Contains(got, `nel="https://localhost`) {
		t.Errorf("Reporting-Endpoints = %q, want a dedicated clearnet NEL endpoint", got)
	}
	if got := w.Header().Get("NEL"); !strings.Contains(got, `"report_to":"nel"`) {
		t.Errorf("NEL = %q, want report_to=nel", got)
	}
}

func TestOnionLocationOnlyOnClearnetHTMLPages(t *testing.T) {
	s := newTestServer(t)
	s.config.Server.Tor.OnionAddress = "exampleexampleexampleexampleexampleexampleexampleexample.onion"
	request := httptest.NewRequest(http.MethodGet, "http://airports.example/?q=Tokyo", nil)
	request.Header.Set("User-Agent", "Mozilla/5.0")
	request.Header.Set("Accept", "text/html")
	response := httptest.NewRecorder()
	s.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("HTML page status = %d, want %d", response.Code, http.StatusOK)
	}
	want := "http://exampleexampleexampleexampleexampleexampleexampleexample.onion/?q=Tokyo"
	if got := response.Header().Get("Onion-Location"); got != want {
		t.Errorf("Onion-Location = %q, want %q", got, want)
	}

	apiRequest := httptest.NewRequest(http.MethodGet, "http://airports.example/api/v1/server/healthz", nil)
	apiResponse := httptest.NewRecorder()
	s.Router().ServeHTTP(apiResponse, apiRequest)
	if got := apiResponse.Header().Get("Onion-Location"); got != "" {
		t.Errorf("API Onion-Location = %q, want omitted", got)
	}
}

// TestRequestIDHeader covers echoing of the chi-generated request ID into
// the X-Request-ID response header, and the no-op case when no request ID
// is present in the context (calling the handler directly, bypassing chi's
// RequestID middleware).
func TestRequestIDHeader(t *testing.T) {
	s := newTestServer(t)

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	s.requestIDHeader(next).ServeHTTP(w, r)

	if !called {
		t.Fatal("next handler was not called")
	}
	// No request ID was injected into the context (chi's own RequestID
	// middleware wasn't run), so no header should be set.
	if got := w.Header().Get("X-Request-ID"); got != "" {
		t.Errorf("X-Request-ID = %q, want empty (no request id in context)", got)
	}
}

// TestRequestIDHeaderViaRouter confirms the same middleware picks up a real
// chi-generated request ID when requests are routed through the full router.
func TestRequestIDHeaderViaRouter(t *testing.T) {
	s := newTestServer(t)

	r := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	w := httptest.NewRecorder()

	s.Router().ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if got := w.Header().Get("X-Request-ID"); got == "" {
		t.Error("expected X-Request-ID header to be set when routed through the full router")
	}
}

// TestRateLimiterMiddleware exercises a tight, dedicated limiter (distinct
// from the server's real 60 req/s, burst 120 limiter) so a 429 is reliably
// triggered within a handful of requests.
func TestRateLimiterMiddleware(t *testing.T) {
	rl := NewRateLimiter(1, 1, nil, "", nil)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := rl.Middleware(next)

	// First request consumes the single burst token and should pass.
	r1 := httptest.NewRequest(http.MethodGet, "/", nil)
	r1.RemoteAddr = "192.0.2.10:1111"
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("first request status = %d, want %d", w1.Code, http.StatusOK)
	}

	// Second immediate request from the same IP should be rate limited.
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.RemoteAddr = "192.0.2.10:1111"
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)

	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request status = %d, want %d, body=%s", w2.Code, http.StatusTooManyRequests, w2.Body.String())
	}
	if got := w2.Header().Get("Retry-After"); got != "60" {
		t.Errorf("Retry-After = %q, want %q", got, "60")
	}
	if got := w2.Header().Get("X-RateLimit-Limit"); got != "60" {
		t.Errorf("X-RateLimit-Limit = %q, want %q", got, "60")
	}
	if got := w2.Header().Get("X-RateLimit-Remaining"); got != "0" {
		t.Errorf("X-RateLimit-Remaining = %q, want %q", got, "0")
	}
	if got := w2.Header().Get("X-RateLimit-Reset"); got == "" {
		t.Error("expected X-RateLimit-Reset header to be set")
	}

	// A request from a different IP is a separate bucket and should pass.
	r3 := httptest.NewRequest(http.MethodGet, "/", nil)
	r3.RemoteAddr = "192.0.2.20:2222"
	w3 := httptest.NewRecorder()
	handler.ServeHTTP(w3, r3)
	if w3.Code != http.StatusOK {
		t.Fatalf("different-IP request status = %d, want %d", w3.Code, http.StatusOK)
	}
}
