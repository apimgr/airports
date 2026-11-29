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
	if _, err := store.r.Exec(`INSERT INTO srv_app_secrets(name, value) VALUES('installation_secret', 'must-not-cache')`); err != nil {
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
	if err := store.cache.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='app_secrets'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("app_secrets cached count = %d, err = %v", count, err)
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
	if store.CacheReady() {
		t.Fatal("cache is reported ready after exceeding max_age")
	}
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
	database, err := openDatabaseCache(config.DatabaseCacheConfig{Enabled: true, Path: path}, "airports-test", "")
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
	database, err := openDatabaseCache(config.DatabaseCacheConfig{Enabled: true}, "airports-test", dataDir)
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
	cache, err := openDatabaseCache(config.DatabaseCacheConfig{Enabled: true, Path: filepath.Join(dir, "cache", "cache.db")}, "airports-test", dir)
	if err != nil {
		_ = remote.Close()
		t.Fatal(err)
	}
	store := &Store{
		w: remote, r: remote, remote: true, cache: cache,
		cacheConfig: config.DatabaseCacheConfig{Enabled: true},
		cacheTables: make(map[string]cacheTable), cacheDirty: make(map[string]bool),
	}
	store.remoteOnline.Store(true)
	t.Cleanup(func() { _ = store.Close() })
	return store
}
