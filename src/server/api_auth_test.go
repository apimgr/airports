package server

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOperatorTokenMatchesCachedSHA256(t *testing.T) {
	server := newTestServer(t)
	setTestOperatorToken(server, "adm_test-token")
	if !server.operatorTokenMatches("adm_test-token") || server.operatorTokenMatches("adm_test-tokeN") {
		t.Fatal("operator token hash accepted the wrong credential or rejected the configured credential")
	}
	server.configMu.Lock()
	server.config.Server.Token = "adm_rotated-token"
	server.operatorTokenHash = sha256.Sum256([]byte("adm_rotated-token"))
	server.configMu.Unlock()
	if server.operatorTokenMatches("adm_test-token") || !server.operatorTokenMatches("adm_rotated-token") {
		t.Fatal("operator token hash did not follow the rotated configuration")
	}
}

func TestAPITokenCheckOperator(t *testing.T) {
	server := contactTestServer(t)
	setTestOperatorToken(server, "adm_test-token")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
	request.Header.Set("Authorization", "Bearer adm_test-token")
	recorder := httptest.NewRecorder()
	server.handleAPITokenCheck(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if !strings.Contains(recorder.Body.String(), `"kind": "operator"`) {
		t.Fatalf("response = %s, want operator kind", recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "adm_test-token") {
		t.Fatal("response echoed the bearer token")
	}
}

func TestAPITokenCheckRejectsInvalidToken(t *testing.T) {
	server := contactTestServer(t)
	setTestOperatorToken(server, "adm_test-token")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
	request.Header.Set("Authorization", "Bearer invalid")
	recorder := httptest.NewRecorder()
	server.handleAPITokenCheck(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusUnauthorized)
	}
	if strings.Contains(recorder.Body.String(), "invalid") {
		t.Fatal("response echoed the invalid bearer token")
	}
}

func TestAPITokenCheckRejectsMalformedConfiguredOperatorToken(t *testing.T) {
	server := contactTestServer(t)
	setTestOperatorToken(server, "malformed-operator-token")
	server.config.Server.OperatorTokenInvalid = true
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
	request.Header.Set("Authorization", "Bearer malformed-operator-token")
	recorder := httptest.NewRecorder()
	server.handleAPITokenCheck(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusUnauthorized)
	}
}
