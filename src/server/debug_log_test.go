package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDebugLogRedactsSensitiveQueryAndRefererValues(t *testing.T) {
	query := redactSensitiveQuery("page=2&Access_Token=private&password=hunter2")
	if !strings.Contains(query, "page=2") || strings.Contains(query, "private") || strings.Contains(query, "hunter2") {
		t.Fatalf("redacted query = %q", query)
	}
	referer := redactLoggedURL("https://user" + ":pass@example.test/path?token=private&view=full#secret")
	for _, secret := range []string{"user", "pass", "private", "secret"} {
		if strings.Contains(referer, secret) {
			t.Errorf("redacted referer %q contains %q", referer, secret)
		}
	}
}

func TestDebugResponseWriterEmitsServerTiming(t *testing.T) {
	response := httptest.NewRecorder()
	timing := &requestDebugTiming{}
	timing.addDB(1500 * time.Microsecond)
	timing.setRender(2500 * time.Microsecond)
	writer := &debugResponseWriter{ResponseWriter: response, status: http.StatusOK, started: time.Now().Add(-time.Millisecond), timing: timing}
	if _, err := writer.Write([]byte("ok")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	got := response.Header().Get("Server-Timing")
	for _, component := range []string{"db;dur=1.5", "render;dur=2.5", "total;dur="} {
		if !strings.Contains(got, component) {
			t.Errorf("Server-Timing = %q, missing %q", got, component)
		}
	}
}

func TestSanitizeDebugBodyRedactsCredentialFields(t *testing.T) {
	got := sanitizeDebugBody([]byte(`{"user":"visitor","nested":{"api_key":"private","ok":true}}`), "application/json")
	if !strings.Contains(got, `"user":"visitor"`) || !strings.Contains(got, `"api_key":"[redacted]"`) || strings.Contains(got, "private") {
		t.Fatalf("sanitized JSON body = %s", got)
	}
	form := sanitizeDebugBody([]byte("name=visitor&csrf_token=private"), "application/x-www-form-urlencoded")
	if !strings.Contains(form, "name=visitor") || strings.Contains(form, "private") {
		t.Fatalf("sanitized form body = %s", form)
	}
	if got := sanitizeDebugBody([]byte("password=private"), "text/plain"); got != "[redacted: unsupported body type]" {
		t.Fatalf("sanitized text body = %q", got)
	}
}

func TestDebugResponseWriterCapturesOnlyConfiguredBound(t *testing.T) {
	response := httptest.NewRecorder()
	writer := &debugResponseWriter{ResponseWriter: response, status: 200, bodyLimit: 3}
	if _, err := writer.Write([]byte("abcdef")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if response.Body.String() != "abcdef" || string(writer.body) != "abcd" || !writer.bodyTruncated {
		t.Fatalf("captured response body=%q truncated=%t; sent body=%q", writer.body, writer.bodyTruncated, response.Body.String())
	}
}
