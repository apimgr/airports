package server

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"testing"
	"time"
)

func TestOwnerTokenActivityIsCoalescedAndFlushedWithHotCounters(t *testing.T) {
	s := newTestServer(t)
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "owner-token-activity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	s.db = database
	s.config.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x62}, 32))
	ownerID, token, err := s.issueOwnerToken()
	if err != nil {
		t.Fatal(err)
	}
	tokenID, err := s.ownerTokenIDByRaw(token)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Unix() - 61
	if _, err := database.Exec("UPDATE api_tokens SET last_used_at = ? WHERE token_hash = ?", old, tokenHash(token)); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec("UPDATE owners SET last_seen_at = ? WHERE id = ?", old, ownerID); err != nil {
		t.Fatal(err)
	}
	s.rateLimiter.mu.Lock()
	s.rateLimiter.fallbackDB = database
	s.rateLimiter.mu.Unlock()

	for i := 0; i < 2; i++ {
		gotOwner, kind, ok := s.validateOwnerToken(token)
		if !ok || gotOwner != ownerID || kind != "primary" {
			t.Fatalf("validateOwnerToken() = (%q, %q, %t), want (%q, primary, true)", gotOwner, kind, ok, ownerID)
		}
	}
	var lastUsed, lastSeen int64
	if err := database.QueryRow("SELECT last_used_at FROM api_tokens WHERE token_hash = ?", tokenHash(token)).Scan(&lastUsed); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow("SELECT last_seen_at FROM owners WHERE id = ?", ownerID).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if lastUsed != old || lastSeen != old {
		t.Fatalf("authentication wrote synchronously: last_used_at=%d last_seen_at=%d, want %d", lastUsed, lastSeen, old)
	}
	s.rateLimiter.mu.Lock()
	pending := len(s.rateLimiter.pendingOwnerTokens)
	s.rateLimiter.mu.Unlock()
	if pending != 1 {
		t.Fatalf("pending owner-token activity entries = %d, want one coalesced entry for token %q", pending, tokenID)
	}

	if _, err := database.Exec("CREATE TRIGGER fail_owner_activity BEFORE UPDATE OF last_used_at ON api_tokens BEGIN SELECT RAISE(FAIL, 'injected owner activity failure'); END"); err != nil {
		t.Fatal(err)
	}
	if err := s.rateLimiter.flushRateLimitCounters(); err == nil {
		t.Fatal("hot-counter flush accepted an owner-token write failure")
	}
	s.rateLimiter.mu.Lock()
	pending = len(s.rateLimiter.pendingOwnerTokens)
	s.rateLimiter.mu.Unlock()
	if pending != 1 {
		t.Fatalf("failed flush discarded owner-token activity: pending=%d, want one", pending)
	}
	if _, err := database.Exec("DROP TRIGGER fail_owner_activity"); err != nil {
		t.Fatal(err)
	}
	if err := s.rateLimiter.flushRateLimitCounters(); err != nil {
		t.Fatalf("flush owner-token activity: %v", err)
	}
	if err := database.QueryRow("SELECT last_used_at FROM api_tokens WHERE token_hash = ?", tokenHash(token)).Scan(&lastUsed); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow("SELECT last_seen_at FROM owners WHERE id = ?", ownerID).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if lastUsed <= old || lastSeen <= old {
		t.Fatalf("hot-counter flush did not persist both timestamps: last_used_at=%d last_seen_at=%d old=%d", lastUsed, lastSeen, old)
	}
	if _, _, ok := s.validateOwnerToken(token); !ok {
		t.Fatal("recently used owner token failed validation")
	}
	s.rateLimiter.mu.Lock()
	pending = len(s.rateLimiter.pendingOwnerTokens)
	s.rateLimiter.mu.Unlock()
	if pending != 0 {
		t.Fatalf("recent token activity was queued again inside one minute: pending=%d", pending)
	}
}
