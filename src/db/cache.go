package db

import (
	"context"
	"database/sql"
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

var cacheTableReference = regexp.MustCompile("(?i)\\b(?:FROM|JOIN)\\s+([\"`]?[a-zA-Z_][a-zA-Z0-9_]*[\"`]?)")

// standardCacheTables lists only application tables declared by the schema.
var standardCacheTables = map[string]struct{}{
	"api_tokens":         {},
	"backups":            {},
	"captcha_challenges": {},
	"owners":             {},
	"scheduler_history":  {},
	"scheduler_tasks":    {},
	"security_reports":   {},
	"security_thanks":    {},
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

func databaseCacheOfflineMode(cfg config.DatabaseCacheConfig) bool {
	return cfg.OfflineMode == nil || *cfg.OfflineMode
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
	if err := s.r.PingContext(ctx); err != nil {
		s.remoteOnline.Store(false)
		return fmt.Errorf("remote database unavailable: %w", err)
	}
	s.remoteOnline.Store(true)
	tables, err := discoverRemoteCacheTables(ctx, s.r)
	if err != nil {
		s.remoteOnline.Store(false)
		return err
	}
	tx, err := s.cache.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cache batch: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	seen := make(map[string]bool, len(tables))
	for _, table := range tables {
		seen[table.localName] = true
		if err := syncCacheTable(ctx, s.r, tx, table); err != nil {
			return fmt.Errorf("sync cache table %s: %w", table.localName, err)
		}
	}
	localTables, err := cachedTableNames(ctx, tx)
	if err != nil {
		return fmt.Errorf("list local cache tables: %w", err)
	}
	for _, name := range localTables {
		if name == "cache_meta" || seen[name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+quoteIdentifier(name)); err != nil {
			return fmt.Errorf("remove stale cached table %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cache_meta WHERE table_name = ?`, name); err != nil {
			return fmt.Errorf("remove stale cache metadata %s: %w", name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit cache batch: %w", err)
	}
	committed = true
	s.cacheStateMu.Lock()
	s.cacheTables = make(map[string]cacheTable, len(tables))
	s.cacheDirty = make(map[string]bool)
	for _, table := range tables {
		s.cacheTables[table.localName] = table
	}
	s.cacheStateMu.Unlock()
	s.remoteOnline.Store(true)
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

func syncCacheTable(ctx context.Context, remote *sql.DB, tx *sql.Tx, table cacheTable) error {
	if err := ensureCacheTable(ctx, tx, table); err != nil {
		return err
	}
	var watermark string
	var dirty int
	err := tx.QueryRowContext(ctx, `SELECT watermark, dirty FROM cache_meta WHERE table_name = ?`, table.localName).Scan(&watermark, &dirty)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	full := errors.Is(err, sql.ErrNoRows) || dirty != 0 || table.updatedColumn == "" || watermark == ""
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

func (s *Store) cacheReader(query string) *sql.DB {
	if s == nil || s.cache == nil || !s.remote || !s.cacheConfig.Enabled {
		return nil
	}
	if !databaseCacheOfflineMode(s.cacheConfig) && !s.remoteOnline.Load() {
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
		if err != nil || time.Since(synced) > maxAge {
			return nil
		}
		_ = table
	}
	return s.cache
}

// CacheReady reports whether every discovered replica table has a clean,
// recent sync marker. Startup maintenance uses this before exposing cached
// public reads while the remote database is unavailable.
func (s *Store) CacheReady() bool {
	if s == nil || s.cache == nil || !s.cacheConfig.Enabled {
		return false
	}
	maxAge := parsePoolDuration(s.cacheConfig.MaxAge, time.Hour)
	if maxAge <= 0 {
		maxAge = time.Hour
	}
	s.cacheStateMu.RLock()
	defer s.cacheStateMu.RUnlock()
	if len(s.cacheTables) == 0 {
		return false
	}
	for name := range s.cacheTables {
		var syncedAt string
		var dirty int
		if s.cacheDirty[name] || s.cache.QueryRow(`SELECT synced_at, dirty FROM cache_meta WHERE table_name = ?`, name).Scan(&syncedAt, &dirty) != nil || dirty != 0 {
			return false
		}
		synced, err := time.Parse(time.RFC3339Nano, syncedAt)
		if err != nil || time.Since(synced) > maxAge {
			return false
		}
	}
	return true
}

func (s *Store) loadCacheCatalog() (retErr error) {
	rows, err := s.cache.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name != 'cache_meta' AND name NOT LIKE 'sqlite_%'`)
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
