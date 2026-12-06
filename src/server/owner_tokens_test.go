package server

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/logging"
)

func TestOperatorTokenResolvesToSystemOwnerAndCanRestore(t *testing.T) {
	token := "adm_0123456789abcdefghijklmnopqrstuv"
	server := &Server{config: &config.ApplicationConfig{}}
	server.config.Server.Token = token
	owner, kind, ok := server.validateOwnerToken(token)
	if !ok || owner != "system" || kind != "operator" {
		t.Fatalf("operator token validation = (%q, %q, %t), want system/operator/true", owner, kind, ok)
	}
	request := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	request.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: token})
	identity, value, ok := server.ownerTokenFromCookie(request)
	if !ok || value != token || identity.Owner != "system" || identity.Kind != "operator" || identity.Scope != "global" {
		t.Fatalf("operator owner cookie identity = (%#v, %q, %t)", identity, value, ok)
	}
	if canManageOwnerTokens(identity) != true {
		t.Fatal("operator identity cannot manage the system owner's linked tokens")
	}
	bearerRequest := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/tokens", nil)
	bearerRequest.Header.Set("Authorization", "Bearer "+token)
	bearer, ok := server.ownerTokenFromBearer(bearerRequest, false)
	if !ok || bearer.Owner != "system" || bearer.Kind != "operator" || bearer.Scope != "global" || bearer.Prefix == "" {
		t.Fatalf("operator Bearer identity = (%#v, %t)", bearer, ok)
	}
}

type ownerTokenAuditRecorder struct {
	events []string
}

func TestOwnerCookieLegacyWindowIsPersistentAndNotExtended(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "owner-cookie-window.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := ensureOwnerTokenSchemaWithCookieMaxAge(database, "2d"); err != nil {
		t.Fatal(err)
	}
	var first string
	if err := database.QueryRow(`SELECT value FROM server_state WHERE key = 'owner_cookie_legacy_window'`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	var window struct {
		StartedAt string `json:"started_at"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(first), &window); err != nil {
		t.Fatalf("decode owner cookie migration window: %v", err)
	}
	started, err := time.Parse(time.RFC3339, window.StartedAt)
	if err != nil {
		t.Fatalf("parse started_at: %v", err)
	}
	expires, err := time.Parse(time.RFC3339, window.ExpiresAt)
	if err != nil {
		t.Fatalf("parse expires_at: %v", err)
	}
	if expires.Sub(started) != 48*time.Hour || started.Location() != time.UTC {
		t.Fatalf("window = %s to %s, want 48-hour UTC interval", started, expires)
	}
	if err := ensureOwnerTokenSchemaWithCookieMaxAge(database, "10d"); err != nil {
		t.Fatal(err)
	}
	var second string
	if err := database.QueryRow(`SELECT value FROM server_state WHERE key = 'owner_cookie_legacy_window'`).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatalf("restart extended migration window: before=%s after=%s", first, second)
	}
}

func TestSystemOwnerIsCreatedAtSchemaInitializationAndExcludedFromIdlePurge(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "system-owner.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := ensureOwnerTokenSchema(database); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO owners(id, last_seen_at) VALUES('stale-owner', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := CleanupOwnerTokenData(database, 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	var systemCount, staleCount int
	if err := database.QueryRow(`SELECT COUNT(*) FROM owners WHERE id = 'system'`).Scan(&systemCount); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM owners WHERE id = 'stale-owner'`).Scan(&staleCount); err != nil {
		t.Fatal(err)
	}
	if systemCount != 1 || staleCount != 0 {
		t.Fatalf("owner counts after purge: system=%d stale=%d, want system=1 stale=0", systemCount, staleCount)
	}
}

func TestFreshOwnerTokenIDsAreUUIDv7(t *testing.T) {
	s := newTestServer(t)
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "uuid-token.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	s.db = database
	s.config.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x51}, 32))
	owner, token, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := database.QueryRow(`SELECT id FROM api_tokens WHERE token_hash = ?`, tokenHash(token)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if !validOwnerTokenID(id) {
		t.Fatalf("fresh token ID = %q, want canonical UUID v7", id)
	}
	records, err := s.ownerTokenRecords(owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != id {
		t.Fatalf("owner token records = %#v, want public UUID ID %q", records, id)
	}
}

func TestMergeOwnerTokenOwnersMovesResourcesAndKeepsPreviousPrimaryWorking(t *testing.T) {
	s := newTestServer(t)
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "owner-merge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	s.db = database
	s.config.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x51}, 32))
	s.config.Server.Tokens.MaxLinked = 5
	source, oldPrimary, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	target, newPrimary, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE TABLE saved_airports (id INTEGER PRIMARY KEY, owner_id TEXT NOT NULL, code TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO saved_airports(owner_id, code) VALUES (?, 'JFK')`, source); err != nil {
		t.Fatal(err)
	}
	moved, linked, tokensMoved, err := s.mergeOwnerTokenOwners(source, target)
	if err != nil || moved != 1 || linked != 1 || tokensMoved != 1 {
		t.Fatalf("merge = (%d, %d, %d, %v), want (1, 1, 1, nil)", moved, linked, tokensMoved, err)
	}
	owner, kind, ok := s.validateOwnerToken(oldPrimary)
	if !ok || owner != target || kind != "linked" {
		t.Fatalf("old primary resolves to (%q, %q, %v), want target linked token", owner, kind, ok)
	}
	var scope, name string
	var expiry sql.NullInt64
	if err := database.QueryRow(`SELECT scope, name, expires_at FROM api_tokens WHERE token_hash = ?`, tokenHash(oldPrimary)).Scan(&scope, &name, &expiry); err != nil {
		t.Fatal(err)
	}
	if scope != "read-write" || expiry.Valid || !strings.HasPrefix(name, "Linked from this browser (") {
		t.Fatalf("converted token metadata = (%q, %q, %v)", scope, name, expiry)
	}
	var ownerRows, resourceRows int
	if err := database.QueryRow(`SELECT COUNT(*) FROM owners WHERE id = ?`, source).Scan(&ownerRows); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM saved_airports WHERE owner_id = ?`, target).Scan(&resourceRows); err != nil {
		t.Fatal(err)
	}
	if ownerRows != 0 || resourceRows != 1 {
		t.Fatalf("after merge: source owners=%d target resources=%d", ownerRows, resourceRows)
	}
	if _, _, ok := s.validateOwnerToken(newPrimary); !ok {
		t.Fatal("target primary token stopped working")
	}
}

func TestMergeOwnerTokenOwnersLimitMakesNoChanges(t *testing.T) {
	s := newTestServer(t)
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "owner-merge-limit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	s.db = database
	s.config.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x51}, 32))
	s.config.Server.Tokens.MaxLinked = 0
	source, _, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	target, _, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	_, count, _, err := s.mergeOwnerTokenOwners(source, target)
	if !errors.Is(err, errOwnerTokenMergeLimit) || count != 1 {
		t.Fatalf("merge result = (count %d, %v), want (1, limit error)", count, err)
	}
	var owners int
	if err := database.QueryRow(`SELECT COUNT(*) FROM owners WHERE id IN (?, ?)`, source, target).Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if owners != 2 {
		t.Fatalf("owners after refused merge = %d, want 2", owners)
	}
}

func TestLegacyIntegerTokenIDsMigrateToPublicUUIDv7(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "legacy-token-id.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	_, err = database.Exec(`CREATE TABLE owners (id TEXT PRIMARY KEY, created_at INTEGER NOT NULL DEFAULT 0, last_seen_at INTEGER NOT NULL DEFAULT 0);
		INSERT INTO owners(id) VALUES ('legacy-owner');
		CREATE TABLE api_tokens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			name TEXT,
			token_hash TEXT NOT NULL UNIQUE,
			token_prefix TEXT NOT NULL,
			token_suffix TEXT NOT NULL DEFAULT '',
			token_enc TEXT NOT NULL,
			created_at INTEGER NOT NULL DEFAULT 0,
			rotated_at INTEGER,
			expires_at INTEGER,
			last_used_at INTEGER,
			revoked_at INTEGER,
			revoked_reason TEXT
		);
		INSERT INTO api_tokens(id, owner_id, kind, token_hash, token_prefix, token_suffix, token_enc) VALUES (73, 'legacy-owner', 'linked', 'legacy-hash', 'own_legacy', 'ABCD', 'cipher');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureOwnerTokenSchema(database); err != nil {
		t.Fatal(err)
	}
	var internalID int64
	var publicID, last4 string
	if err := database.QueryRow(`SELECT id, public_id, token_last4 FROM api_tokens WHERE token_hash = 'legacy-hash'`).Scan(&internalID, &publicID, &last4); err != nil {
		t.Fatal(err)
	}
	if internalID != 73 {
		t.Fatalf("legacy internal id = %d, want preserved integer key 73", internalID)
	}
	if !validOwnerTokenID(publicID) {
		t.Fatalf("legacy public id = %q, want UUID v7", publicID)
	}
	if last4 != "ABCD" {
		t.Fatalf("migrated token_last4 = %q, want copied legacy suffix", last4)
	}
	if err := insertOwnerToken(database, "legacy-owner", "linked", "new client", "read-write", "own_newtokenvalue0123456789ABCDEF", "cipher", nil); err != nil {
		t.Fatal(err)
	}
	var newPublicID string
	if err := database.QueryRow(`SELECT public_id FROM api_tokens WHERE name = 'new client'`).Scan(&newPublicID); err != nil {
		t.Fatal(err)
	}
	if !validOwnerTokenID(newPublicID) || newPublicID == publicID {
		t.Fatalf("new legacy-schema public id = %q, want unique UUID v7", newPublicID)
	}
}

func (r *ownerTokenAuditRecorder) WriteAudit(_ logging.AuditCategory, line string) error {
	r.events = append(r.events, line)
	return nil
}

func TestLegacyOwnerCookieMigratesAfterTokenValidation(t *testing.T) {
	s := newTestServer(t)
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "legacy-cookie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	s.db = database
	s.config.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x51}, 32))
	ownerID, token, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	if ownerID == "" {
		t.Fatal("owner token did not create an owner")
	}

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: ownerTokenLegacyCookieName, Value: token})
	response := httptest.NewRecorder()
	s.ownerTokenCookieLifecycle(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("response status = %d, want 200", response.Code)
	}
	var newCookie, legacyCleared bool
	for _, cookie := range response.Result().Cookies() {
		switch cookie.Name {
		case ownerTokenCookieName:
			newCookie = cookie.Value == token && cookie.MaxAge > 0 && cookie.HttpOnly && cookie.Secure && cookie.SameSite == http.SameSiteStrictMode
		case ownerTokenLegacyCookieName:
			legacyCleared = cookie.Value == "" && cookie.MaxAge < 0
		}
	}
	if !newCookie || !legacyCleared {
		t.Fatalf("legacy cookie migration missing: new=%t legacy_cleared=%t", newCookie, legacyCleared)
	}
}

func TestOwnerCookieNamePrefersCompliantName(t *testing.T) {
	s := newTestServer(t)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: ownerTokenLegacyCookieName, Value: "legacy"})
	r.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: "current"})
	cookie, err := s.ownerTokenCookie(r)
	if err != nil || cookie.Name != ownerTokenCookieName || cookie.Value != "current" {
		t.Fatalf("ownerTokenCookie() = %#v, %v; want current cookie", cookie, err)
	}
}

func TestLegacyOwnerCookieFallbackExpiresAfterConfiguredMaxAge(t *testing.T) {
	s := newTestServer(t)
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "expired-legacy-cookie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	s.db = database
	if err := s.ensureOwnerTokenSchema(); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`UPDATE server_state SET value = ? WHERE key = 'owner_cookie_legacy_window'`, `{"started_at":"1970-01-01T00:00:01Z","expires_at":"1970-01-02T00:00:01Z"}`); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: ownerTokenLegacyCookieName, Value: "legacy"})
	if cookie, err := s.ownerTokenCookie(r); err == nil || cookie != nil {
		t.Fatalf("expired legacy cookie fallback = %#v, %v; want no cookie", cookie, err)
	}
}

func TestOwnerTokenViewCookieRevealsOnlyOwnedCardOnce(t *testing.T) {
	s := newTestServer(t)
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "token-view.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	s.db = database
	s.config.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x51}, 32))
	ownerID, primary, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	linked, err := s.createLinkedOwnerToken(ownerID, "MCP client", "read-write", "never")
	if err != nil {
		t.Fatal(err)
	}
	linkedID, err := s.ownerTokenIDByRaw(linked)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	request.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: primary})
	request.AddCookie(&http.Cookie{Name: ownerTokenViewCookieName, Value: fmt.Sprint(linkedID)})
	request.AddCookie(&http.Cookie{Name: ownerTokenNoticeCookieName, Value: "created"})
	response := httptest.NewRecorder()
	s.handleOwnerTokensPage(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("token page status = %d, want 200", response.Code)
	}
	if !strings.Contains(response.Body.String(), linked) || strings.Contains(response.Body.String(), primary) {
		t.Fatal("one-use view cookie did not reveal only the designated linked token")
	}
	if !strings.Contains(response.Body.String(), "Token created. Save it somewhere safe.") {
		t.Fatal("post-redirect token feedback was not rendered for the no-JavaScript path")
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", response.Header().Get("Cache-Control"))
	}
	cleared := false
	noticeCleared := false
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == ownerTokenViewCookieName {
			cleared = cookie.MaxAge <= 0 && cookie.Value == "" && cookie.HttpOnly && cookie.Secure && cookie.SameSite == http.SameSiteStrictMode && cookie.Path == "/server/preferences/tokens"
		}
		if cookie.Name == ownerTokenNoticeCookieName {
			noticeCleared = cookie.MaxAge <= 0 && cookie.Value == "" && cookie.HttpOnly && cookie.Secure && cookie.SameSite == http.SameSiteStrictMode && cookie.Path == "/server/preferences/tokens"
		}
	}
	if !cleared {
		t.Fatal("one-use token view cookie was not cleared with the required attributes")
	}
	if !noticeCleared {
		t.Fatal("post-redirect notice cookie was not cleared")
	}

	reload := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	reload.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: primary})
	reloadResponse := httptest.NewRecorder()
	s.handleOwnerTokensPage(reloadResponse, reload)
	if strings.Contains(reloadResponse.Body.String(), linked) || strings.Contains(reloadResponse.Body.String(), primary) {
		t.Fatal("a later page load revealed a raw owner token")
	}
}

func TestPrimaryTokenRevokeConfirmsAndDeletesOwnerResources(t *testing.T) {
	s := newTestServer(t)
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "owners.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	s.db = database
	s.config.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	if err := s.ensureOwnerTokenSchema(); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE TABLE saved_airports (id INTEGER PRIMARY KEY, owner_id TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	ownerID, primary, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.createLinkedOwnerToken(ownerID, "MCP client", "read-write", "never"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO saved_airports(owner_id) VALUES (?), (?)`, ownerID, ownerID); err != nil {
		t.Fatal(err)
	}
	audit := &ownerTokenAuditRecorder{}
	s.SetAuditLogger(audit)

	pageRequest := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	pageRequest.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: primary})
	pageResponse := httptest.NewRecorder()
	s.Router().ServeHTTP(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK {
		t.Fatalf("token page status = %d, want 200: %s", pageResponse.Code, pageResponse.Body.String())
	}
	if !strings.Contains(pageResponse.Body.String(), "1 linked tokens and 2 airports") || !strings.Contains(pageResponse.Body.String(), primary[len(primary)-4:]) {
		t.Fatalf("token page omitted live revoke counts or primary suffix")
	}

	request := func(confirm string) *httptest.ResponseRecorder {
		body := strings.NewReader(fmt.Sprintf(`{"confirm":%q}`, confirm))
		r := httptest.NewRequest(http.MethodDelete, "/api/v1/server/preferences/tokens/primary", body)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+primary)
		r.RemoteAddr = "203.0.113.5:4321"
		response := httptest.NewRecorder()
		s.handleOwnerTokenPrimaryRevokeAPI(response, r)
		return response
	}
	wrong := request("####")
	if wrong.Code != http.StatusBadRequest {
		t.Fatalf("wrong confirmation status = %d, want 400", wrong.Code)
	}
	var remaining int
	if err := database.QueryRow(`SELECT COUNT(*) FROM owners WHERE id = ?`, ownerID).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("wrong confirmation changed owner data: count=%d err=%v", remaining, err)
	}

	response := request(primary[len(primary)-4:])
	if response.Code != http.StatusOK {
		t.Fatalf("valid confirmation status = %d, want 200: %s", response.Code, response.Body.String())
	}
	var body struct {
		Data struct {
			Tokens    int `json:"tokens"`
			Resources int `json:"resources"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Tokens != 2 || body.Data.Resources != 2 {
		t.Fatalf("revoke response counts = %+v, want 2 tokens and 2 resources", body.Data)
	}
	for _, table := range []string{"api_tokens", "saved_airports"} {
		if err := database.QueryRow(`SELECT COUNT(*) FROM "` + table + `"`).Scan(&remaining); err != nil || remaining != 0 {
			t.Fatalf("%s contains rows after revoke: count=%d err=%v", table, remaining, err)
		}
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM owners`).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("owners contains %d rows after revoke, want reserved system owner: %v", remaining, err)
	}
	if len(audit.events) != 1 || !strings.Contains(audit.events[0], "event=token.revoked") || !strings.Contains(audit.events[0], "scope=\"owner\"") || !strings.Contains(audit.events[0], "token_count=2") || !strings.Contains(audit.events[0], "resource_count=2") || !strings.Contains(audit.events[0], "source=\"api\"") || !strings.Contains(audit.events[0], "ip=\"203.0.113.5\"") {
		t.Fatalf("primary revoke audit events = %#v", audit.events)
	}
}
