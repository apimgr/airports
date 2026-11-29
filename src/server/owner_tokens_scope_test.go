package server

import (
	"net/http"
	"testing"
	"time"
)

func TestOwnerTokenDateExpiryUsesFollowingUTCMidnight(t *testing.T) {
	tomorrow := time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	date := tomorrow.Format("2006-01-02")
	expiresAt, err := parseOwnerTokenExpiry(date)
	if err != nil {
		t.Fatal(err)
	}
	want := tomorrow.Add(24 * time.Hour).Unix()
	if expiresAt == nil || *expiresAt != want {
		t.Fatalf("expiry = %v, want following UTC midnight %d", expiresAt, want)
	}
	if _, err := parseOwnerTokenExpiry(tomorrow.Add(-48 * time.Hour).Format("2006-01-02")); err == nil {
		t.Fatal("past UTC date was accepted")
	}
}

func TestOwnerTokenScopesRestrictMethods(t *testing.T) {
	tests := []struct {
		scope  string
		method string
		allow  bool
	}{
		{"read", http.MethodGet, true},
		{"read", http.MethodHead, true},
		{"read", http.MethodOptions, true},
		{"read", http.MethodPost, false},
		{"read", http.MethodPut, false},
		{"read", http.MethodPatch, false},
		{"read", http.MethodDelete, false},
		{"read-write", http.MethodDelete, true},
		{"global", http.MethodPost, true},
	}
	for _, test := range tests {
		t.Run(test.scope+"/"+test.method, func(t *testing.T) {
			if got := tokenScopeAllows(test.scope, test.method); got != test.allow {
				t.Fatalf("tokenScopeAllows(%q, %q) = %t, want %t", test.scope, test.method, got, test.allow)
			}
		})
	}
}

func TestOwnerTokenReadScopeAllowsOnlyMCPTransportPost(t *testing.T) {
	tests := []struct {
		method string
		path   string
		allow  bool
	}{
		{http.MethodPost, "/api/v1/server/mcp", true},
		{http.MethodPost, "/api/mcp", true},
		{http.MethodPost, "/mcp", true},
		{http.MethodPost, "/api/v1/server/preferences", false},
		{http.MethodPost, "/api/v1/airports", false},
		{http.MethodPut, "/api/v1/server/mcp", false},
		{http.MethodGet, "/api/v1/server/mcp", true},
	}
	for _, test := range tests {
		t.Run(test.method+"/"+test.path, func(t *testing.T) {
			if got := tokenScopeAllowsRequest("read", test.method, test.path); got != test.allow {
				t.Fatalf("tokenScopeAllowsRequest(read, %q, %q) = %t, want %t", test.method, test.path, got, test.allow)
			}
		})
	}
}
