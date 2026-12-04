package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/apimgr/airports/src/config"
)

func TestRemoteCacheSyncFallbackAndReconciliation(t *testing.T) {
	store := newCacheTestStore(t)
	ctx := context.Background()
	if _, err := store.r.Exec(`CREATE TABLE srv_owners (id TEXT PRIMARY KEY, name TEXT NOT NULL, updated_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_owners(id, name, updated_at) VALUES('one', 'first', '2026-01-01T00:00:00Z'), ('gone', 'removed', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`CREATE TABLE srv_app_secrets (name TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_app_secrets(name, value) VALUES('installation_secret', 'enc:v1:test-ciphertext')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`CREATE TABLE srv_custom_credentials (id TEXT PRIMARY KEY, secret TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_custom_credentials(id, secret) VALUES('one', 'must-not-cache')`); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncCache(ctx); err != nil {
		t.Fatalf("initial cache sync: %v", err)
	}
	if !store.CacheReady() {
		t.Fatal("cache is not reported ready after a successful sync")
	}
	var count int
	if err := store.cache.QueryRow(`SELECT COUNT(*) FROM owners`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("cached owners count = %d, err = %v", count, err)
	}
	if err := store.cache.QueryRow(`SELECT COUNT(*) FROM app_secrets WHERE name='installation_secret' AND value='enc:v1:test-ciphertext'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("encrypted app_secrets mirror count = %d, err = %v", count, err)
	}
	if err := store.cache.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='custom_credentials'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("nonstandard custom_credentials table was cached: count=%d err=%v", count, err)
	}
	if _, err := store.r.Exec(`UPDATE srv_owners SET name='updated', updated_at='2026-01-02T00:00:00Z' WHERE id='one'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`DELETE FROM srv_owners WHERE id='gone'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_owners(id, name, updated_at) VALUES('two', 'second', '2026-01-03T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncCache(ctx); err != nil {
		t.Fatalf("incremental cache sync: %v", err)
	}
	store.remoteOnline.Store(false)
	rows, err := store.QueryContext(ctx, `SELECT id, name FROM owners ORDER BY id`)
	if err != nil {
		t.Fatalf("offline cache query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		got[id] = name
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["one"] != "updated" || got["two"] != "second" {
		t.Fatalf("offline cached rows = %#v", got)
	}
}

func TestRemoteCacheUsesRemoteWhenStaleAndKeepsFailedWritesLocalState(t *testing.T) {
	store := newCacheTestStore(t)
	if _, err := store.r.Exec(`CREATE TABLE srv_app_secrets (name TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_app_secrets(name, value) VALUES('installation_secret', 'enc:v1:test-ciphertext')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`CREATE TABLE srv_owners (id TEXT PRIMARY KEY, name TEXT NOT NULL, updated_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_owners(id, name, updated_at) VALUES('one', 'first', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncCache(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`UPDATE srv_owners SET name='remote', updated_at='2026-01-02T00:00:00Z' WHERE id='one'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.cache.Exec(`UPDATE cache_meta SET synced_at=? WHERE table_name='owners'`, time.Now().Add(-2*time.Hour).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	store.remoteOnline.Store(false)
	if !store.CacheReady() {
		t.Fatal("fully synced cache should remain ready while remote is down, regardless of age")
	}
	store.remoteOnline.Store(true)
	row := store.QueryRow(`SELECT name FROM owners WHERE id='one'`)
	var name string
	if err := row.Scan(&name); err != nil || name != "remote" {
		t.Fatalf("stale cache should use remote: name=%q err=%v", name, err)
	}
	before := ""
	if err := store.cache.QueryRow(`SELECT name FROM owners WHERE id='one'`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO srv_missing(id) VALUES('x')`)
		return err
	}); err == nil {
		t.Fatal("invalid remote write unexpectedly succeeded")
	}
	after := ""
	if err := store.cache.QueryRow(`SELECT name FROM owners WHERE id='one'`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("failed write changed local cache from %q to %q", before, after)
	}
	if _, err := store.Exec(`UPDATE owners SET name='written', updated_at='2026-01-03T00:00:00Z' WHERE id='one'`); err != nil {
		t.Fatalf("successful remote write: %v", err)
	}
	if err := store.cache.QueryRow(`SELECT name FROM owners WHERE id='one'`).Scan(&after); err != nil || after != "written" {
		t.Fatalf("successful write was not reflected in local cache: name=%q err=%v", after, err)
	}
}

func TestDatabaseCacheFileAndDirectoryPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	path := filepath.Join(dir, "cache.db")
	database, err := openDatabaseCache(config.DatabaseCacheConfig{Path: path}, "airports-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	directoryInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if directoryInfo.Mode().Perm() != 0o700 || fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("cache permissions: directory=%#o file=%#o", directoryInfo.Mode().Perm(), fileInfo.Mode().Perm())
	}
}

func TestDatabaseCacheDefaultPathUsesResolvedDataDirectory(t *testing.T) {
	dataDir := t.TempDir()
	database, err := openDatabaseCache(config.DatabaseCacheConfig{}, "airports-test", dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "db", "cache.db")); err != nil {
		t.Fatalf("cache was not created under resolved data directory: %v", err)
	}
}

func newCacheTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	remote, err := openSQLiteHandle(filepath.Join(dir, "remote.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	cache, err := openDatabaseCache(config.DatabaseCacheConfig{Path: filepath.Join(dir, "cache", "cache.db")}, "airports-test", dir)
	if err != nil {
		_ = remote.Close()
		t.Fatal(err)
	}
	store := &Store{
		w: remote, r: remote, remote: true, cache: cache,
		cacheConfig: config.DatabaseCacheConfig{},
		cacheTables: make(map[string]cacheTable), cacheDirty: make(map[string]bool),
	}
	store.remoteOnline.Store(true)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestMirrorJournalReplaysWritesAndDeletesCommittedEntries(t *testing.T) {
	store := newCacheTestStore(t)
	if _, err := store.r.Exec(`CREATE TABLE srv_app_secrets (name TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_app_secrets(name, value) VALUES('installation_secret', 'enc:v1:test-ciphertext')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`CREATE TABLE srv_owners (id TEXT PRIMARY KEY, name TEXT NOT NULL, updated_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_owners(id, name, updated_at) VALUES('one', 'before', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncCache(context.Background()); err != nil {
		t.Fatal(err)
	}
	store.remoteOnline.Store(false)
	if _, err := store.Exec(`UPDATE owners SET name = ?, updated_at = ? WHERE id = ?`, "local", "2026-01-02T00:00:00Z", "one"); err != nil {
		t.Fatalf("offline mirror write: %v", err)
	}
	var pending int
	if err := store.cache.QueryRow(`SELECT COUNT(*) FROM mirror_journal`).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("pending journal rows = %d, err = %v; want one", pending, err)
	}
	if err := store.SyncCache(context.Background()); err != nil {
		t.Fatalf("replay offline mirror write: %v", err)
	}
	if store.LastSyncReplayedCount() != 1 {
		t.Fatalf("replayed journal entries = %d, want one applied write", store.LastSyncReplayedCount())
	}
	var name string
	if err := store.r.QueryRow(`SELECT name FROM srv_owners WHERE id = 'one'`).Scan(&name); err != nil || name != "local" {
		t.Fatalf("remote value after replay = %q, err = %v; want local", name, err)
	}
	if err := store.cache.QueryRow(`SELECT COUNT(*) FROM mirror_journal`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending journal rows after replay = %d, err = %v; want zero", pending, err)
	}
}

func TestMirrorJournalConflictsCompareBaseRowWithoutUpdatedAt(t *testing.T) {
	store := newCacheTestStore(t)
	if _, err := store.r.Exec(`CREATE TABLE srv_app_secrets (name TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_app_secrets(name, value) VALUES('installation_secret', 'enc:v1:test-ciphertext')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`CREATE TABLE srv_scheduler_history (id INTEGER PRIMARY KEY, event TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.r.Exec(`INSERT INTO srv_scheduler_history(id, event) VALUES(1, 'before')`); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncCache(context.Background()); err != nil {
		t.Fatal(err)
	}
	store.remoteOnline.Store(false)
	if _, err := store.Exec(`UPDATE scheduler_history SET event = ? WHERE id = ?`, "local", 1); err != nil {
		t.Fatalf("offline mirror write: %v", err)
	}
	if _, err := store.r.Exec(`UPDATE srv_scheduler_history SET event = 'concurrent' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	var observed SyncConflict
	store.SetSyncConflictHandler(func(conflict SyncConflict) { observed = conflict })
	if err := store.SyncCache(context.Background()); err != nil {
		t.Fatalf("reconcile conflicting journal row: %v", err)
	}
	var event string
	if err := store.r.QueryRow(`SELECT event FROM srv_scheduler_history WHERE id = 1`).Scan(&event); err != nil || event != "concurrent" {
		t.Fatalf("remote value after conflict = %q, err = %v; remote must win", event, err)
	}
	if observed.Table != "scheduler_history" || observed.RowKey == "" || observed.LocalUpdatedAt != "" || observed.RemoteUpdatedAt != "" {
		t.Fatalf("conflict metadata = %+v; want table/key without timestamps", observed)
	}
	if store.SyncConflictCount() != 1 {
		t.Fatalf("sync conflict count = %d, want one", store.SyncConflictCount())
	}
	if store.LastSyncReplayedCount() != 0 {
		t.Fatalf("replayed journal entries = %d, want zero for a conflict", store.LastSyncReplayedCount())
	}
	var pending int
	if err := store.cache.QueryRow(`SELECT COUNT(*) FROM mirror_journal`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending journal rows after conflict = %d, err = %v; want zero", pending, err)
	}
}
