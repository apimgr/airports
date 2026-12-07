package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/paths"
)

const cacheMetaDDL = `CREATE TABLE IF NOT EXISTS cache_meta (
	table_name TEXT PRIMARY KEY,
	synced_at TEXT NOT NULL,
	watermark TEXT NOT NULL DEFAULT '',
	dirty INTEGER NOT NULL DEFAULT 0
)`

const mirrorJournalDDL = `CREATE TABLE IF NOT EXISTS mirror_journal (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	table_name TEXT NOT NULL,
	row_key TEXT NOT NULL,
	op TEXT NOT NULL CHECK (op IN ('insert', 'update', 'delete')),
	row_data TEXT NOT NULL,
	base_updated_at TEXT NOT NULL DEFAULT '',
	base_row TEXT NOT NULL DEFAULT 'null',
	written_at TEXT NOT NULL
)`

var cacheTableReference = regexp.MustCompile("(?i)\\b(?:FROM|JOIN)\\s+([\"`]?[a-zA-Z_][a-zA-Z0-9_]*[\"`]?)")

// standardCacheTables lists only application tables declared by the schema.
var standardCacheTables = map[string]struct{}{
	"api_tokens":              {},
	"app_secrets":             {},
	"compliance_events":       {},
	"backups":                 {},
	"captcha_challenges":      {},
	"owners":                  {},
	"owner_cookie_migrations": {},
	"pgp_metadata":            {},
	"pgp_rotation_journal":    {},
	"scheduler_history":       {},
	"scheduler_tasks":         {},
	"server_state":            {},
	"security_reports":        {},
	"security_thanks":         {},
}

type cacheColumn struct {
	name            string
	typeName        string
	primaryKeyOrder int
}

type cacheTable struct {
	remoteName    string
	localName     string
	columns       []cacheColumn
	keyColumns    []string
	updatedColumn string
}

func openDatabaseCache(cfg config.DatabaseCacheConfig, projectName, dataDir string) (*sql.DB, error) {
	if dataDir == "" {
		dataDir = os.Getenv("DATA_DIR")
	}
	if dataDir == "" {
		_, dataDir, _ = paths.GetDefaultDirs(projectName)
	}
	path := strings.TrimSpace(cfg.Path)
	if path == "" {
		path = filepath.Join(dataDir, "db", "cache.db")
	} else {
		path = strings.ReplaceAll(path, "${DATA_DIR}", dataDir)
		path = strings.ReplaceAll(path, "$DATA_DIR", dataDir)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve cache path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create cache directory: %w", err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("secure cache directory: %w", err)
	}
	if info, statErr := os.Lstat(path); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("cache path must not be a symlink")
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect cache path: %w", statErr)
	}
	database, err := openSQLiteHandle(path, true)
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(4)
	database.SetMaxIdleConns(4)
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, errors.Join(fmt.Errorf("secure cache file: %w", err), database.Close())
	}
	if _, err := database.Exec(cacheMetaDDL); err != nil {
		return nil, errors.Join(fmt.Errorf("initialize cache metadata: %w", err), database.Close())
	}
	if _, err := database.Exec(mirrorJournalDDL); err != nil {
		return nil, errors.Join(fmt.Errorf("initialize mirror journal: %w", err), database.Close())
	}
	if err := database.Ping(); err != nil {
		return nil, errors.Join(fmt.Errorf("check cache database: %w", err), database.Close())
	}
	return database, nil
}

func (s *Store) cacheSyncLoop(ctx context.Context) {
	defer close(s.cacheDone)
	interval := parsePoolDuration(s.cacheConfig.SyncInterval, 30*time.Second)
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.cacheStop:
			return
		case <-ticker.C:
			syncCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			if err := s.SyncCache(syncCtx); err != nil {
				log.Printf("WARN db.cache sync failed: %s", s.safeCacheError(err))
			}
			cancel()
		}
	}
}

// SyncCache pulls a consistent replica batch from remote libSQL into local SQLite.
func (s *Store) SyncCache(ctx context.Context) error {
	if s == nil || !s.remote || s.r == nil || s.cache == nil {
		return errors.New("db: remote cache is not enabled")
	}
	s.cacheSyncMu.Lock()
	defer s.cacheSyncMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	wasOffline := !s.remoteOnline.Load()
	journalPending, err := mirrorJournalPending(ctx, s.cache)
	if err != nil {
		return fmt.Errorf("inspect mirror journal: %w", err)
	}
	if err := s.r.PingContext(ctx); err != nil {
		s.setRemoteOnline(false, err)
		return fmt.Errorf("remote database unavailable: %w", err)
	}
	s.replayedJournalCount.Store(0)
	syncRecovery := wasOffline || journalPending
	forceFull := syncRecovery || !s.CacheReady()
	if syncRecovery {
		s.cacheWriteMu.Lock()
		s.setSyncPhase(cacheSyncReplaying)
		s.cacheWriteMu.Unlock()
	}
	s.setRemoteOnline(true, nil)
	if journalPending {
		if err := s.replayMirrorJournal(ctx); err != nil {
			return fmt.Errorf("replay mirror journal: %w", err)
		}
	}
	if forceFull && s.syncPhase.Load() != cacheSyncFull {
		s.cacheWriteMu.Lock()
		s.setSyncPhase(cacheSyncFull)
		s.cacheWriteMu.Unlock()
	}
	if !forceFull {
		return s.syncCacheIncremental(ctx)
	}
	return s.syncCacheFull(ctx, syncRecovery)
}

func (s *Store) syncCacheIncremental(ctx context.Context) error {
	return s.syncCacheTables(ctx, false)
}

func (s *Store) syncCacheFull(ctx context.Context, recovery bool) error {
	if err := s.syncCacheTables(ctx, true); err != nil {
		if recovery {
			s.setSyncPhase(cacheSyncReplaying)
		} else {
			s.setSyncPhase(cacheSyncIdle)
		}
		return err
	}
	s.setSyncPhase(cacheSyncIdle)
	return nil
}

func (s *Store) syncCacheTables(ctx context.Context, forceFull bool) error {
	tables, err := discoverRemoteCacheTables(ctx, s.r)
	if err != nil {
		if isConnectionFailure(err) {
			s.setRemoteOnline(false, err)
		}
		return err
	}
	seen := make(map[string]bool, len(tables))
	for _, table := range tables {
		seen[table.localName] = true
		tx, err := s.cache.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin cache batch for %s: %w", table.localName, err)
		}
		if err := syncCacheTable(ctx, s.r, tx, table, forceFull); err != nil {
			_ = tx.Rollback()
			if isConnectionFailure(err) {
				s.setRemoteOnline(false, err)
			}
			return fmt.Errorf("sync cache table %s: %w", table.localName, err)
		}
		if err := tx.Commit(); err != nil {
			if isConnectionFailure(err) {
				s.setRemoteOnline(false, err)
			}
			return fmt.Errorf("commit cache table %s: %w", table.localName, err)
		}
	}
	tx, err := s.cache.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin stale cache cleanup: %w", err)
	}
	localTables, err := cachedTableNames(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("list local cache tables: %w", err)
	}
	for _, name := range localTables {
		if name == "cache_meta" || name == "mirror_journal" || name == "sqlite_sequence" || seen[name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+quoteIdentifier(name)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("remove stale cached table %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cache_meta WHERE table_name = ?`, name); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("remove stale cache metadata %s: %w", name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit stale cache cleanup: %w", err)
	}
	s.cacheStateMu.Lock()
	s.cacheTables = make(map[string]cacheTable, len(tables))
	s.cacheDirty = make(map[string]bool)
	for _, table := range tables {
		s.cacheTables[table.localName] = table
	}
	s.cacheStateMu.Unlock()
	s.setRemoteOnline(true, nil)
	return nil
}

func discoverRemoteCacheTables(ctx context.Context, database *sql.DB) ([]cacheTable, error) {
	rows, err := database.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'srv\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("discover remote tables: %w", err)
	}
	var remoteNames []string
	for rows.Next() {
		var remoteName string
		if err := rows.Scan(&remoteName); err != nil {
			_ = rows.Close()
			return nil, err
		}
		remoteNames = append(remoteNames, remoteName)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("read remote table list: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var tables []cacheTable
	for _, remoteName := range remoteNames {
		localName := strings.TrimPrefix(remoteName, "srv_")
		if !eligibleCacheTable(localName) {
			continue
		}
		table, err := inspectCacheTable(ctx, database, remoteName, localName)
		if err != nil {
			return nil, fmt.Errorf("inspect remote table %s: %w", remoteName, err)
		}
		if len(table.columns) > 0 {
			tables = append(tables, table)
		}
	}
	return tables, nil
}

func eligibleCacheTable(name string) bool {
	lower := strings.ToLower(name)
	_, ok := standardCacheTables[lower]
	return ok
}

func inspectCacheTable(ctx context.Context, database *sql.DB, remoteName, localName string) (table cacheTable, retErr error) {
	table = cacheTable{remoteName: remoteName, localName: localName}
	rows, err := database.QueryContext(ctx, "PRAGMA table_info("+quoteIdentifier(remoteName)+")")
	if err != nil {
		return table, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	type keyColumn struct {
		name  string
		order int
	}
	var keys []keyColumn
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, typeName string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typeName, &notNull, &defaultValue, &primaryKey); err != nil {
			return table, err
		}
		table.columns = append(table.columns, cacheColumn{name: name, typeName: typeName, primaryKeyOrder: primaryKey})
		if strings.EqualFold(name, "updated_at") {
			table.updatedColumn = name
		}
		if primaryKey > 0 {
			keys = append(keys, keyColumn{name: name, order: primaryKey})
		}
	}
	if err := rows.Err(); err != nil {
		return table, err
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].order < keys[j].order })
	for _, key := range keys {
		table.keyColumns = append(table.keyColumns, key.name)
	}
	return table, nil
}

func syncCacheTable(ctx context.Context, remote *sql.DB, tx *sql.Tx, table cacheTable, forceFull bool) error {
	if err := ensureCacheTable(ctx, tx, table); err != nil {
		return err
	}
	var watermark string
	var dirty int
	err := tx.QueryRowContext(ctx, `SELECT watermark, dirty FROM cache_meta WHERE table_name = ?`, table.localName).Scan(&watermark, &dirty)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	full := forceFull || errors.Is(err, sql.ErrNoRows) || dirty != 0 || table.updatedColumn == "" || watermark == ""
	if len(table.keyColumns) == 0 {
		full = true
	}
	if full {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+quoteIdentifier(table.localName)); err != nil {
			return err
		}
	}
	query := "SELECT " + quotedNames(table.columns) + " FROM " + quoteIdentifier(table.remoteName)
	var rows *sql.Rows
	if !full && table.updatedColumn != "" {
		query += " WHERE " + quoteIdentifier(table.updatedColumn) + " >= ?"
		query += " ORDER BY " + quoteIdentifier(table.updatedColumn)
		rows, err = remote.QueryContext(ctx, query, watermark)
	} else {
		rows, err = remote.QueryContext(ctx, query)
	}
	if err != nil {
		return err
	}
	maxWatermark := watermark
	for rows.Next() {
		values := make([]any, len(table.columns))
		valuePtrs := make([]any, len(values))
		for i := range values {
			valuePtrs[i] = &values[i]
		}
		if err := rows.Scan(valuePtrs...); err != nil {
			_ = rows.Close()
			return err
		}
		if err := upsertCacheRow(ctx, tx, table, values); err != nil {
			_ = rows.Close()
			return err
		}
		if table.updatedColumn != "" {
			updated := cacheValueString(values[columnIndex(table.columns, table.updatedColumn)])
			if watermarkLess(maxWatermark, updated) {
				maxWatermark = updated
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(table.keyColumns) > 0 {
		if err := reconcileCacheDeletes(ctx, remote, tx, table); err != nil {
			return err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = tx.ExecContext(ctx, `INSERT INTO cache_meta(table_name, synced_at, watermark, dirty) VALUES(?, ?, ?, 0) ON CONFLICT(table_name) DO UPDATE SET synced_at = excluded.synced_at, watermark = excluded.watermark, dirty = 0`, table.localName, now, maxWatermark)
	return err
}

func ensureCacheTable(ctx context.Context, tx *sql.Tx, table cacheTable) error {
	var existing int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?`, table.localName).Scan(&existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, cacheTableDDL(table)); err != nil {
			return err
		}
		return nil
	}
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info("+quoteIdentifier(table.localName)+")")
	if err != nil {
		return err
	}
	existingColumns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, typeName string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typeName, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = rows.Close()
			return err
		}
		existingColumns[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, column := range table.columns {
		if existingColumns[column.name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+quoteIdentifier(table.localName)+" ADD COLUMN "+quoteIdentifier(column.name)+" "+safeSQLType(column.typeName)); err != nil {
			return err
		}
	}
	return nil
}

func cacheTableDDL(table cacheTable) string {
	definitions := make([]string, 0, len(table.columns)+1)
	for _, column := range table.columns {
		definitions = append(definitions, quoteIdentifier(column.name)+" "+safeSQLType(column.typeName))
	}
	if len(table.keyColumns) > 0 {
		definitions = append(definitions, "PRIMARY KEY ("+quotedStrings(table.keyColumns)+")")
	}
	return "CREATE TABLE IF NOT EXISTS " + quoteIdentifier(table.localName) + " (" + strings.Join(definitions, ", ") + ")"
}

func safeSQLType(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "" {
		return "BLOB"
	}
	for _, r := range value {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == ' ', r == '(', r == ')', r == ',':
		default:
			return "BLOB"
		}
	}
	return value
}

func upsertCacheRow(ctx context.Context, tx *sql.Tx, table cacheTable, values []any) error {
	placeholders := make([]string, len(values))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	query := "INSERT INTO " + quoteIdentifier(table.localName) + " (" + quotedNames(table.columns) + ") VALUES (" + strings.Join(placeholders, ",") + ")"
	if len(table.keyColumns) > 0 {
		query += " ON CONFLICT (" + quotedStrings(table.keyColumns) + ") DO UPDATE SET "
		updates := make([]string, 0, len(table.columns))
		for _, column := range table.columns {
			if !containsString(table.keyColumns, column.name) {
				updates = append(updates, quoteIdentifier(column.name)+" = excluded."+quoteIdentifier(column.name))
			}
		}
		if len(updates) == 0 {
			query += quoteIdentifier(table.keyColumns[0]) + " = excluded." + quoteIdentifier(table.keyColumns[0])
		} else {
			query += strings.Join(updates, ", ")
		}
	}
	_, err := tx.ExecContext(ctx, query, values...)
	return err
}

func reconcileCacheDeletes(ctx context.Context, remote *sql.DB, tx *sql.Tx, table cacheTable) error {
	remoteQuery := "SELECT " + quotedStrings(table.keyColumns) + " FROM " + quoteIdentifier(table.remoteName)
	rows, err := remote.QueryContext(ctx, remoteQuery)
	if err != nil {
		return err
	}
	remoteKeys := make(map[string]bool)
	for rows.Next() {
		values := make([]any, len(table.keyColumns))
		pointers := make([]any, len(values))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			_ = rows.Close()
			return err
		}
		remoteKeys[cacheKey(values)] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	localRows, err := tx.QueryContext(ctx, "SELECT "+quotedStrings(table.keyColumns)+" FROM "+quoteIdentifier(table.localName))
	if err != nil {
		return err
	}
	var deleted [][]any
	for localRows.Next() {
		values := make([]any, len(table.keyColumns))
		pointers := make([]any, len(values))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := localRows.Scan(pointers...); err != nil {
			_ = localRows.Close()
			return err
		}
		if !remoteKeys[cacheKey(values)] {
			deleted = append(deleted, values)
		}
	}
	if err := localRows.Err(); err != nil {
		_ = localRows.Close()
		return err
	}
	if err := localRows.Close(); err != nil {
		return err
	}
	where := make([]string, len(table.keyColumns))
	for i, key := range table.keyColumns {
		where[i] = quoteIdentifier(key) + " = ?"
	}
	deleteSQL := "DELETE FROM " + quoteIdentifier(table.localName) + " WHERE " + strings.Join(where, " AND ")
	for _, values := range deleted {
		if _, err := tx.ExecContext(ctx, deleteSQL, values...); err != nil {
			return err
		}
	}
	return nil
}

type mirrorSnapshot map[string]map[string]map[string]any

type mirrorJournalEntry struct {
	seq           int64
	tableName     string
	rowKey        string
	op            string
	rowData       string
	baseUpdatedAt string
	baseRow       string
}

// writeOfflineCache applies a write and journals its row-level effects in the
// same SQLite transaction so a crash cannot separate local data from intent.
func (s *Store) writeOfflineCache(ctx context.Context, fn func(*sql.Tx) error) error {
	s.cacheWriteMu.Lock()
	defer s.cacheWriteMu.Unlock()
	if s.syncPhase.Load() == cacheSyncFull {
		return ErrDatabaseSyncing
	}
	tx, err := s.cache.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin local mirror write: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	before, err := snapshotMirrorTables(ctx, tx, s.mirrorTables())
	if err != nil {
		return fmt.Errorf("snapshot local mirror before write: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	after, err := snapshotMirrorTables(ctx, tx, s.mirrorTables())
	if err != nil {
		return fmt.Errorf("snapshot local mirror after write: %w", err)
	}
	if err := s.appendMirrorJournal(ctx, tx, s.mirrorTables(), before, after); err != nil {
		return fmt.Errorf("journal local mirror write: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit local mirror write: %w", err)
	}
	committed = true
	return nil
}

func (s *Store) mirrorTables() map[string]cacheTable {
	s.cacheStateMu.RLock()
	defer s.cacheStateMu.RUnlock()
	tables := make(map[string]cacheTable, len(s.cacheTables))
	for name, table := range s.cacheTables {
		tables[name] = table
	}
	return tables
}

func snapshotMirrorTables(ctx context.Context, tx *sql.Tx, tables map[string]cacheTable) (mirrorSnapshot, error) {
	snapshot := make(mirrorSnapshot, len(tables))
	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		table := tables[name]
		rows, err := tx.QueryContext(ctx, "SELECT "+quotedNames(table.columns)+" FROM "+quoteIdentifier(table.localName))
		if err != nil {
			return nil, err
		}
		rowsByKey := make(map[string]map[string]any)
		for rows.Next() {
			values := make([]any, len(table.columns))
			pointers := make([]any, len(values))
			for index := range values {
				pointers[index] = &values[index]
			}
			if err := rows.Scan(pointers...); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if len(table.keyColumns) == 0 {
				_ = rows.Close()
				return nil, fmt.Errorf("mirror table %s has no primary key", table.localName)
			}
			keyValues := make([]any, len(table.keyColumns))
			for index, column := range table.keyColumns {
				keyValues[index] = values[columnIndex(table.columns, column)]
			}
			key, err := json.Marshal(encodeMirrorValues(keyValues))
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			row := make(map[string]any, len(table.columns))
			for index, column := range table.columns {
				row[column.name] = values[index]
			}
			rowsByKey[string(key)] = row
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		snapshot[name] = rowsByKey
	}
	return snapshot, nil
}

func (s *Store) appendMirrorJournal(ctx context.Context, tx *sql.Tx, tables map[string]cacheTable, before, after mirrorSnapshot) error {
	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	sort.Strings(names)
	writtenAt := time.Now().UTC().Format(time.RFC3339Nano)
	for _, name := range names {
		table := tables[name]
		oldRows, newRows := before[name], after[name]
		keys := make(map[string]struct{}, len(oldRows)+len(newRows))
		for key := range oldRows {
			keys[key] = struct{}{}
		}
		for key := range newRows {
			keys[key] = struct{}{}
		}
		orderedKeys := make([]string, 0, len(keys))
		for key := range keys {
			orderedKeys = append(orderedKeys, key)
		}
		sort.Strings(orderedKeys)
		for _, key := range orderedKeys {
			oldRow, hadOld := oldRows[key]
			newRow, hasNew := newRows[key]
			if hadOld && hasNew && equalCacheRows(table, oldRow, newRow) {
				continue
			}
			keyValues, err := decodeMirrorKey(table, key)
			if err != nil {
				if isConnectionFailure(err) {
					s.setRemoteOnline(false, err)
				}
				return err
			}
			keyJSON, err := json.Marshal(encodeMirrorValues(keyValues))
			if err != nil {
				return err
			}
			baseJSON := []byte("null")
			baseUpdatedAt := ""
			if hadOld {
				baseJSON, err = marshalMirrorRow(oldRow)
				if err != nil {
					return err
				}
				if table.updatedColumn != "" {
					baseUpdatedAt = cacheValueString(oldRow[table.updatedColumn])
				}
			}
			operation := "update"
			rowJSON := []byte("null")
			switch {
			case !hadOld && hasNew:
				operation = "insert"
				rowJSON, err = marshalMirrorRow(newRow)
			case hadOld && !hasNew:
				operation = "delete"
			default:
				rowJSON, err = marshalMirrorRow(newRow)
			}
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO mirror_journal(table_name, row_key, op, row_data, base_updated_at, base_row, written_at) VALUES(?, ?, ?, ?, ?, ?, ?)`, name, string(keyJSON), operation, string(rowJSON), baseUpdatedAt, string(baseJSON), writtenAt); err != nil {
				return err
			}
		}
	}
	return nil
}

func decodeMirrorKey(table cacheTable, encoded string) ([]any, error) {
	var rawValues []json.RawMessage
	if err := json.Unmarshal([]byte(encoded), &rawValues); err != nil {
		return nil, err
	}
	if len(rawValues) != len(table.keyColumns) {
		return nil, fmt.Errorf("mirror journal key for %s has invalid column count", table.localName)
	}
	values := make([]any, len(rawValues))
	for index, raw := range rawValues {
		columnPosition := columnIndex(table.columns, table.keyColumns[index])
		if columnPosition < 0 {
			return nil, fmt.Errorf("mirror table %s is missing key column %s", table.localName, table.keyColumns[index])
		}
		column := table.columns[columnPosition]
		value, err := decodeMirrorValue(raw, column.typeName)
		if err != nil {
			return nil, err
		}
		values[index] = value
	}
	return values, nil
}

func decodeMirrorRow(table cacheTable, encoded string) (map[string]any, error) {
	var rawRow map[string]json.RawMessage
	if err := json.Unmarshal([]byte(encoded), &rawRow); err != nil {
		return nil, err
	}
	if rawRow == nil {
		return nil, nil
	}
	row := make(map[string]any, len(table.columns))
	for _, column := range table.columns {
		raw, ok := rawRow[column.name]
		if !ok {
			return nil, fmt.Errorf("mirror journal row for %s is missing column %s", table.localName, column.name)
		}
		value, err := decodeMirrorValue(raw, column.typeName)
		if err != nil {
			return nil, fmt.Errorf("decode mirror journal column %s: %w", column.name, err)
		}
		row[column.name] = value
	}
	return row, nil
}

func decodeMirrorValue(raw json.RawMessage, typeName string) (any, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var tagged map[string]string
	if err := json.Unmarshal(raw, &tagged); err == nil {
		if encoded := tagged["$binary"]; encoded != "" {
			value, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, err
			}
			return value, nil
		}
	}
	upper := strings.ToUpper(typeName)
	if strings.Contains(upper, "BLOB") {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return nil, err
		}
		value, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, err
		}
		return value, nil
	}
	if strings.Contains(upper, "INT") {
		var number json.Number
		if err := json.Unmarshal(raw, &number); err != nil {
			return nil, err
		}
		value, err := number.Int64()
		if err != nil {
			return nil, err
		}
		return value, nil
	}
	if strings.Contains(upper, "REAL") || strings.Contains(upper, "FLOA") || strings.Contains(upper, "DOUB") {
		var value float64
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return value, nil
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if number, ok := value.(json.Number); ok {
		if integer, err := number.Int64(); err == nil {
			return integer, nil
		}
		return number.Float64()
	}
	return value, nil
}

func encodeMirrorValues(values []any) []any {
	encoded := make([]any, len(values))
	for index, value := range values {
		if binary, ok := value.([]byte); ok {
			encoded[index] = map[string]string{"$binary": base64.StdEncoding.EncodeToString(binary)}
		} else {
			encoded[index] = value
		}
	}
	return encoded
}

func marshalMirrorRow(row map[string]any) ([]byte, error) {
	encoded := make(map[string]any, len(row))
	for column, value := range row {
		if binary, ok := value.([]byte); ok {
			encoded[column] = map[string]string{"$binary": base64.StdEncoding.EncodeToString(binary)}
		} else {
			encoded[column] = value
		}
	}
	return json.Marshal(encoded)
}

func equalCacheRows(table cacheTable, left, right map[string]any) bool {
	for _, column := range table.columns {
		if !equalCacheValues(left[column.name], right[column.name]) {
			return false
		}
	}
	return true
}

func equalCacheValues(left, right any) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftBytes, leftIsBytes := left.([]byte)
	rightBytes, rightIsBytes := right.([]byte)
	if leftIsBytes || rightIsBytes {
		if leftIsBytes && rightIsBytes {
			return bytes.Equal(leftBytes, rightBytes)
		}
		if leftIsBytes {
			return string(leftBytes) == fmt.Sprint(right)
		}
		return fmt.Sprint(left) == string(rightBytes)
	}
	return fmt.Sprint(left) == fmt.Sprint(right)
}

// replayMirrorJournal replays each entry in sequence order, committing the
// remote row before removing its durable local journal record.
func (s *Store) replayMirrorJournal(ctx context.Context) error {
	for {
		entry, err := nextMirrorJournalEntry(ctx, s.cache)
		if err != nil {
			return err
		}
		if entry == nil {
			s.cacheWriteMu.Lock()
			entry, err = nextMirrorJournalEntry(ctx, s.cache)
			if err == nil && entry == nil {
				s.setSyncPhase(cacheSyncFull)
			}
			s.cacheWriteMu.Unlock()
			if err != nil {
				return err
			}
			if entry == nil {
				return nil
			}
		}
		conflict, err := s.applyMirrorJournalEntry(ctx, *entry)
		if err != nil {
			if isConnectionFailure(err) {
				s.setRemoteOnline(false, err)
			}
			return err
		}
		if err := deleteMirrorJournalEntry(ctx, s.cache, entry.seq); err != nil {
			return err
		}
		if conflict != nil {
			s.recordSyncConflict(*conflict)
		} else {
			s.replayedJournalCount.Add(1)
		}
	}
}

func nextMirrorJournalEntry(ctx context.Context, database *sql.DB) (*mirrorJournalEntry, error) {
	entry := &mirrorJournalEntry{}
	err := database.QueryRowContext(ctx, `SELECT seq, table_name, row_key, op, row_data, base_updated_at, base_row FROM mirror_journal ORDER BY seq LIMIT 1`).Scan(&entry.seq, &entry.tableName, &entry.rowKey, &entry.op, &entry.rowData, &entry.baseUpdatedAt, &entry.baseRow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return entry, nil
}

func mirrorJournalPending(ctx context.Context, database *sql.DB) (bool, error) {
	var count int
	err := database.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mirror_journal LIMIT 1)`).Scan(&count)
	return count != 0, err
}

func deleteMirrorJournalEntry(ctx context.Context, database *sql.DB, seq int64) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mirror_journal WHERE seq = ?`, seq); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) applyMirrorJournalEntry(ctx context.Context, entry mirrorJournalEntry) (*SyncConflict, error) {
	s.cacheStateMu.RLock()
	table, ok := s.cacheTables[entry.tableName]
	s.cacheStateMu.RUnlock()
	if !ok || !eligibleCacheTable(table.localName) || len(table.keyColumns) == 0 {
		return nil, fmt.Errorf("mirror journal references unknown or unsafe table %q", entry.tableName)
	}
	keyValues, err := decodeMirrorKey(table, entry.rowKey)
	if err != nil {
		return nil, err
	}
	baseRow, err := decodeMirrorRow(table, entry.baseRow)
	if err != nil {
		return nil, err
	}
	rowData, err := decodeMirrorRow(table, entry.rowData)
	if err != nil {
		return nil, err
	}
	tx, err := s.r.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	remoteRow, exists, err := fetchMirrorRow(ctx, tx, table, keyValues)
	if err != nil {
		return nil, err
	}
	conflict := false
	alreadyApplied := false
	switch entry.op {
	case "insert":
		if exists {
			alreadyApplied = equalCacheRows(table, remoteRow, rowData)
			conflict = !alreadyApplied
		}
	case "delete":
		if !exists {
			alreadyApplied = true
		} else {
			conflict = !matchesMirrorBase(table, remoteRow, baseRow, entry.baseUpdatedAt)
		}
	case "update":
		if !exists {
			conflict = true
		} else if equalCacheRows(table, remoteRow, rowData) {
			alreadyApplied = true
		} else {
			conflict = !matchesMirrorBase(table, remoteRow, baseRow, entry.baseUpdatedAt)
		}
	default:
		return nil, fmt.Errorf("mirror journal has invalid operation %q", entry.op)
	}
	if !conflict && !alreadyApplied {
		if err := applyMirrorRemoteChange(ctx, tx, table, keyValues, entry.op, rowData); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	if !conflict {
		return nil, nil
	}
	conflictRowKey := entry.rowKey
	change := &SyncConflict{Table: table.localName, RowKey: conflictRowKey}
	if table.updatedColumn != "" {
		change.LocalUpdatedAt = cacheValueString(rowData[table.updatedColumn])
		change.RemoteUpdatedAt = cacheValueString(remoteRow[table.updatedColumn])
	}
	return change, nil
}

func fetchMirrorRow(ctx context.Context, tx *sql.Tx, table cacheTable, keyValues []any) (map[string]any, bool, error) {
	where := make([]string, len(table.keyColumns))
	for index, key := range table.keyColumns {
		where[index] = quoteIdentifier(key) + " = ?"
	}
	query := "SELECT " + quotedNames(table.columns) + " FROM " + quoteIdentifier(table.remoteName) + " WHERE " + strings.Join(where, " AND ")
	values := make([]any, len(table.columns))
	pointers := make([]any, len(values))
	for index := range values {
		pointers[index] = &values[index]
	}
	if err := tx.QueryRowContext(ctx, query, keyValues...).Scan(pointers...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	row := make(map[string]any, len(table.columns))
	for index, column := range table.columns {
		row[column.name] = values[index]
	}
	return row, true, nil
}

func matchesMirrorBase(table cacheTable, remoteRow, baseRow map[string]any, baseUpdatedAt string) bool {
	if baseRow == nil {
		return false
	}
	if table.updatedColumn != "" {
		return cacheValueString(remoteRow[table.updatedColumn]) == baseUpdatedAt
	}
	return equalCacheRows(table, remoteRow, baseRow)
}

func applyMirrorRemoteChange(ctx context.Context, tx *sql.Tx, table cacheTable, keyValues []any, operation string, row map[string]any) error {
	where := make([]string, len(table.keyColumns))
	for index, key := range table.keyColumns {
		where[index] = quoteIdentifier(key) + " = ?"
	}
	condition := strings.Join(where, " AND ")
	switch operation {
	case "delete":
		_, err := tx.ExecContext(ctx, "DELETE FROM "+quoteIdentifier(table.remoteName)+" WHERE "+condition, keyValues...)
		return err
	case "insert":
		values := make([]any, len(table.columns))
		for index, column := range table.columns {
			values[index] = row[column.name]
		}
		placeholders := make([]string, len(values))
		for index := range placeholders {
			placeholders[index] = "?"
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO "+quoteIdentifier(table.remoteName)+" ("+quotedNames(table.columns)+") VALUES ("+strings.Join(placeholders, ",")+")", values...)
		return err
	case "update":
		assignments := make([]string, 0, len(table.columns)-len(table.keyColumns))
		values := make([]any, 0, len(assignments)+len(keyValues))
		for _, column := range table.columns {
			if containsString(table.keyColumns, column.name) {
				continue
			}
			assignments = append(assignments, quoteIdentifier(column.name)+" = ?")
			values = append(values, row[column.name])
		}
		if len(assignments) == 0 {
			return nil
		}
		values = append(values, keyValues...)
		_, err := tx.ExecContext(ctx, "UPDATE "+quoteIdentifier(table.remoteName)+" SET "+strings.Join(assignments, ", ")+" WHERE "+condition, values...)
		return err
	default:
		return fmt.Errorf("mirror journal has invalid operation %q", operation)
	}
}

func (s *Store) recordSyncConflict(conflict SyncConflict) {
	s.syncConflictCount.Add(1)
	s.conflictHandlerMu.RLock()
	handler := s.conflictHandler
	s.conflictHandlerMu.RUnlock()
	if handler != nil {
		handler(conflict)
	}
}

func (s *Store) cacheReader(query string, offline bool) *sql.DB {
	if s == nil || s.cache == nil || !s.remote {
		return nil
	}
	references := cacheTableReference.FindAllStringSubmatch(query, -1)
	if len(references) == 0 {
		return nil
	}
	maxAge := parsePoolDuration(s.cacheConfig.MaxAge, time.Hour)
	if maxAge <= 0 {
		maxAge = time.Hour
	}
	s.cacheStateMu.RLock()
	defer s.cacheStateMu.RUnlock()
	for _, reference := range references {
		name := strings.Trim(reference[1], "\"`")
		table, ok := s.cacheTables[name]
		if !ok || !eligibleCacheTable(name) || s.cacheDirty[name] {
			return nil
		}
		var syncedAt string
		var dirty int
		if err := s.cache.QueryRow(`SELECT synced_at, dirty FROM cache_meta WHERE table_name = ?`, name).Scan(&syncedAt, &dirty); err != nil || dirty != 0 {
			return nil
		}
		synced, err := time.Parse(time.RFC3339Nano, syncedAt)
		if err != nil || (!offline && time.Since(synced) > maxAge) {
			return nil
		}
		_ = table
	}
	return s.cache
}

// CacheReady reports whether every discovered replica table has a completed,
// clean sync marker. Mirror age does not affect readiness while remote is down.
func (s *Store) CacheReady() bool {
	if s == nil || s.cache == nil || !s.remote {
		return false
	}
	s.cacheStateMu.RLock()
	defer s.cacheStateMu.RUnlock()
	if len(s.cacheTables) == 0 || s.cacheTables["app_secrets"].localName == "" {
		return false
	}
	for name := range s.cacheTables {
		var syncedAt string
		var dirty int
		if s.cacheDirty[name] || s.cache.QueryRow(`SELECT synced_at, dirty FROM cache_meta WHERE table_name = ?`, name).Scan(&syncedAt, &dirty) != nil || dirty != 0 {
			return false
		}
		if _, err := time.Parse(time.RFC3339Nano, syncedAt); err != nil {
			return false
		}
	}
	return true
}

func (s *Store) loadCacheCatalog() (retErr error) {
	rows, err := s.cache.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT IN ('cache_meta', 'mirror_journal') AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return err
	}
	rowsClosed := false
	defer func() {
		if !rowsClosed {
			retErr = errors.Join(retErr, rows.Close())
		}
	}()
	tables := make(map[string]cacheTable)
	for rows.Next() {
		var localName string
		if err := rows.Scan(&localName); err != nil {
			return err
		}
		table, err := inspectCacheTable(context.Background(), s.cache, localName, localName)
		if err != nil {
			return err
		}
		table.remoteName = "srv_" + localName
		if eligibleCacheTable(localName) && len(table.columns) > 0 {
			tables[localName] = table
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	rowsClosed = true
	metaRows, err := s.cache.Query(`SELECT table_name, dirty FROM cache_meta`)
	if err != nil {
		return err
	}
	metaRowsClosed := false
	defer func() {
		if !metaRowsClosed {
			retErr = errors.Join(retErr, metaRows.Close())
		}
	}()
	dirty := make(map[string]bool)
	for metaRows.Next() {
		var name string
		var isDirty int
		if err := metaRows.Scan(&name, &isDirty); err != nil {
			return err
		}
		dirty[name] = isDirty != 0
	}
	if err := metaRows.Err(); err != nil {
		return err
	}
	if err := metaRows.Close(); err != nil {
		return err
	}
	metaRowsClosed = true
	s.cacheStateMu.Lock()
	s.cacheTables = tables
	s.cacheDirty = dirty
	s.cacheStateMu.Unlock()
	return nil
}

func (s *Store) invalidateCache(cause error) {
	if s == nil || s.cache == nil {
		return
	}
	s.cacheStateMu.Lock()
	defer s.cacheStateMu.Unlock()
	for name := range s.cacheTables {
		_, _ = s.cache.Exec("DELETE FROM " + quoteIdentifier(name))
		s.cacheDirty[name] = true
		_, _ = s.cache.Exec(`UPDATE cache_meta SET dirty = 1 WHERE table_name = ?`, name)
	}
	log.Printf("WARN db.cache invalidated after remote write: %s", s.safeCacheError(cause))
}

func (s *Store) safeCacheError(err error) string {
	if err == nil {
		return "unknown error"
	}
	message := err.Error()
	if s.remoteURL != "" {
		if parsed, parseErr := url.Parse(s.remoteURL); parseErr == nil {
			query := parsed.Query()
			if token := query.Get("authToken"); token != "" {
				message = strings.ReplaceAll(message, token, "xxxxx")
				message = strings.ReplaceAll(message, url.QueryEscape(token), "xxxxx")
				query.Del("authToken")
				parsed.RawQuery = query.Encode()
			}
			if parsed.User != nil {
				parsed.User = url.UserPassword("xxxxx", "xxxxx")
			}
			message = strings.ReplaceAll(message, s.remoteURL, "[database endpoint]")
			message = strings.ReplaceAll(message, parsed.String(), "[database endpoint]")
		} else {
			message = strings.ReplaceAll(message, s.remoteURL, "[database endpoint]")
		}
	}
	if s.remoteToken != "" {
		message = strings.ReplaceAll(message, s.remoteToken, "xxxxx")
	}
	return message
}

func cachedTableNames(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return nil, err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return names, nil
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func quotedStrings(values []string) string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = quoteIdentifier(value)
	}
	return strings.Join(result, ", ")
}

func quotedNames(columns []cacheColumn) string {
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = quoteIdentifier(column.name)
	}
	return strings.Join(names, ", ")
}

func columnIndex(columns []cacheColumn, name string) int {
	for index, column := range columns {
		if column.name == name {
			return index
		}
	}
	return -1
}

func cacheValueString(value any) string {
	switch item := value.(type) {
	case []byte:
		return string(item)
	case nil:
		return ""
	default:
		return fmt.Sprint(item)
	}
}

func watermarkLess(left, right string) bool {
	leftNumber, leftErr := strconv.ParseFloat(left, 64)
	rightNumber, rightErr := strconv.ParseFloat(right, 64)
	if leftErr == nil && rightErr == nil {
		return rightNumber > leftNumber
	}
	return right > left
}

func cacheKey(values []any) string {
	var builder strings.Builder
	for _, value := range values {
		text := cacheValueString(value)
		fmt.Fprintf(&builder, "%d:%s", len(text), text)
	}
	return builder.String()
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
