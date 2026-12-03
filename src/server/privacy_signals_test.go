package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/logging"
)

type privacyAuditRecorder struct{ events []string }

func (a *privacyAuditRecorder) WriteAudit(_ logging.AuditCategory, event string) error {
	a.events = append(a.events, event)
	return nil
}

func TestGPCBlocksPreferenceImportAndAnalytics(t *testing.T) {
	s := newTestServer(t)
	r := httptest.NewRequest(http.MethodPost, "/server/preferences/sync/import", nil)
	r = r.WithContext(context.WithValue(r.Context(), privacySignalContextKey{}, privacySignal{optOut: true, source: "gpc"}))
	w := httptest.NewRecorder()
	applied, ignored := s.applyPreferenceValues(w, r, url.Values{"theme": {"light"}, "lang": {"fr"}})
	if len(applied) != 0 || len(ignored) != 2 || len(w.Header().Values("Set-Cookie")) != 0 {
		t.Fatalf("GPC preference import applied=%v ignored=%v cookies=%v", applied, ignored, w.Header().Values("Set-Cookie"))
	}
	consent := &ConsentState{Essential: true, Preferences: true, Analytics: true}
	r = r.WithContext(context.WithValue(r.Context(), consentContextKey{}, consent))
	if CanSetPreferenceCookie(r) || canLoadAnalytics(r, s.config) {
		t.Fatal("GPC did not override saved preferences/analytics consent")
	}
}

func TestPrivacySignalMiddlewareHonorsGPC(t *testing.T) {
	audit := &privacyAuditRecorder{}
	s := &Server{auditLogger: audit}
	handler := s.privacySignalMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !privacyOptOut(r) || !gpcSignalReceived(r) {
			t.Error("GPC signal was not exposed in request context")
		}
		if _, err := r.Cookie("theme"); err == nil {
			t.Error("nonessential theme cookie remained in request")
		}
		if _, err := r.Cookie(ownerTokenCookieName); err != nil {
			t.Error("required owner cookie was removed")
		}
		http.SetCookie(w, &http.Cookie{Name: "theme", Value: "dark", Path: "/"})
		http.SetCookie(w, &http.Cookie{Name: "lang", Value: "fr", Path: "/"})
		http.SetCookie(w, &http.Cookie{Name: ownerTokenCookieName, Value: "token", Path: "/"})
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/server/privacy", nil)
	req.Header.Set("Sec-GPC", "1")
	req.Header.Set("Cookie", "theme=dark; lang=fr; "+ownerTokenCookieName+"=token")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if got := response.Header().Values("Set-Cookie"); len(got) != 1 || !strings.HasPrefix(got[0], ownerTokenCookieName+"=") {
		t.Fatalf("Set-Cookie = %v, want only required owner cookie", got)
	}
	if len(audit.events) != 1 || audit.events[0] != "event=compliance.gpc_honored signal=gpc" {
		t.Fatalf("audit events = %v", audit.events)
	}
}

func TestSecFetchSiteValidation(t *testing.T) {
	s := &Server{}
	handler := s.secFetchValidationMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	cases := []struct {
		name, path, method, fetchSite, authorization string
		wantStatus                                   int
	}{
		{name: "missing header passes", path: "/contact", method: http.MethodPost, wantStatus: http.StatusNoContent},
		{name: "cross site frontend rejected", path: "/contact", method: http.MethodPost, fetchSite: "cross-site", wantStatus: http.StatusForbidden},
		{name: "bearer passes", path: "/contact", method: http.MethodPost, fetchSite: "cross-site", authorization: "Bearer token", wantStatus: http.StatusNoContent},
		{name: "api passes", path: "/api/v1/airports", method: http.MethodPost, fetchSite: "cross-site", wantStatus: http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, tc.wantStatus)
			}
		})
	}
}
