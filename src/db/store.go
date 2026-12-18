package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/paths"
)

const (
	writeTimeout       = 10 * time.Second
	simpleReadTimeout  = 5 * time.Second
	readTimeout        = 15 * time.Second
	transactionTimeout = 30 * time.Second
	busyRetryAttempts  = 5
)

var joinedQueryPattern = regexp.MustCompile(`(?i)\bJOIN\b`)

func queryReadTimeout(query string) time.Duration {
	if joinedQueryPattern.MatchString(query) {
		return readTimeout
	}
	return simpleReadTimeout
}

// Store owns the configured database pools and an optional local SQLite replica.
// Callers must use Read and Write instead of receiving either raw handle.
type Store struct {
	w                     *sql.DB
	r                     *sql.DB
	remote                bool
	cache                 *sql.DB
	cacheConfig           config.DatabaseCacheConfig
	cacheSyncMu           sync.Mutex
	cacheWriteMu          sync.Mutex
	cacheStateMu          sync.RWMutex
	cacheTables           map[string]cacheTable
	cacheDirty            map[string]bool
	cacheStop             chan struct{}
	cacheDone             chan struct{}
	cacheStopOne          sync.Once
	cacheCancel           context.CancelFunc
	remoteURL             string
	remoteToken           string
	remoteOnline          atomic.Bool
	legacySecretsImported atomic.Bool
	remoteErrorMu         sync.RWMutex
	lastRemoteError       string
	syncPhase             atomic.Int32
	syncConflictCount     atomic.Int64
	replayedJournalCount  atomic.Int64
	conflictHandlerMu     sync.RWMutex
	conflictHandler       func(SyncConflict)
	statusHandlerMu       sync.RWMutex
	statusHandler         func(MirrorStatusChange)
}

const (
	cacheSyncIdle int32 = iota
	cacheSyncReplaying
	cacheSyncFull
)

var ErrDatabaseSyncing = errors.New("db: remote database reconciliation is in progress")

// OpenStore opens the configured SQLite or remote libSQL database. SQLite
// write handles have one connection and read pools are query-only.
func OpenStore(cfg config.DatabaseConfig, projectName string, legacySecrets ...map[string]string) (*Store, error) {
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		_, dataDir, _ = paths.GetDefaultDirs(projectName)
	}
	return OpenStoreWithDataDir(cfg, projectName, dataDir, legacySecrets...)
}

// OpenStoreWithDataDir opens the configured database using the resolved data
// directory for its remote-primary SQLite mirror.
func OpenStoreWithDataDir(cfg config.DatabaseConfig, projectName, dataDir string, legacySecrets ...map[string]string) (*Store, error) {
	var legacyValues map[string]string
	if len(legacySecrets) > 0 {
		legacyValues = legacySecrets[0]
	}
	if isLibSQLDriver(cfg.Driver) {
		dsn := strings.TrimSpace(cfg.URL)
		if dsn == "" {
			return nil, errors.New("db: libsql driver requires a remote URL")
		}
		var err error
		dsn, err = libSQLURL(dsn, cfg.Token)
		if err != nil {
			return nil, err
		}
		database, err := sql.Open("libsql", dsn)
		if err != nil {
			return nil, fmt.Errorf("db: open libsql database: %w", err)
		}
		maxOpen := cfg.Pool.MaxOpen
		if maxOpen <= 0 {
			maxOpen = 25
		}
		maxIdle := cfg.Pool.MaxIdle
		if maxIdle <= 0 {
			maxIdle = 5
		}
		if maxIdle > maxOpen {
			maxIdle = maxOpen
		}
		database.SetMaxOpenConns(maxOpen)
		database.SetMaxIdleConns(maxIdle)
		database.SetConnMaxLifetime(parsePoolDuration(cfg.Pool.MaxLifetime, 5*time.Minute))
		database.SetConnMaxIdleTime(parsePoolDuration(cfg.Pool.MaxIdleTime, time.Minute))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = database.PingContext(ctx)
		cancel()
		store := &Store{w: database, r: database, remote: true, remoteURL: dsn, remoteToken: cfg.Token}
		store.setRemoteOnline(err == nil, err)
		cacheDB, cacheErr := openDatabaseCache(cfg.Cache, projectName, dataDir)
		if cacheErr != nil {
			return nil, errors.Join(fmt.Errorf("db: open SQLite mirror: %w", cacheErr), database.Close())
		}
		store.cache = cacheDB
		store.cacheConfig = cfg.Cache
		store.cacheTables = make(map[string]cacheTable)
		store.cacheDirty = make(map[string]bool)
		store.cacheStop = make(chan struct{})
		store.cacheDone = make(chan struct{})
		if loadErr := store.loadCacheCatalog(); loadErr != nil {
			return nil, errors.Join(fmt.Errorf("db: load SQLite mirror catalog: %w", loadErr), cacheDB.Close(), database.Close())
		}
		if err == nil {
			if secretErr := initializeAppSecrets(store, legacyValues); secretErr != nil {
				probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
				probeErr := database.PingContext(probeCtx)
				probeCancel()
				if probeErr == nil {
					return nil, errors.Join(fmt.Errorf("db: initialize application secrets: %w", secretErr), cacheDB.Close(), database.Close())
				}
				store.setRemoteOnline(false, secretErr)
			} else {
				store.legacySecretsImported.Store(true)
				if syncErr := store.SyncCache(context.Background()); syncErr != nil {
					log.Printf("WARN db.mirror initial sync failed: %s", store.safeCacheError(syncErr))
				}
			}
		}
		cacheCtx, cacheCancel := context.WithCancel(context.Background())
		store.cacheCancel = cacheCancel
		go store.cacheSyncLoop(cacheCtx)
		return store, nil
	}
	if !isSQLiteDriver(cfg.Driver) {
		return nil, fmt.Errorf("db: unsupported driver %q", cfg.Driver)
	}
	dsn, err := databaseDSN(cfg, projectName)
	if err != nil {
		return nil, err
	}
	readers := cfg.Pool.MaxOpen
	if readers <= 0 {
		readers = 25
	}
	maxIdle := cfg.Pool.MaxIdle
	if maxIdle <= 0 {
		maxIdle = 5
	}
	if maxIdle > readers {
		maxIdle = readers
	}
	maxLifetime := parsePoolDuration(cfg.Pool.MaxLifetime, 5*time.Minute)
	maxIdleTime := parsePoolDuration(cfg.Pool.MaxIdleTime, time.Minute)
	return OpenSQLiteWithPool(dsn, readers, maxIdle, maxLifetime, maxIdleTime, legacySecrets...)
}

// OpenSQLite opens the write and read handles of one SQLite file.
func OpenSQLite(path string, readers int, legacySecrets ...map[string]string) (*Store, error) {
	if readers <= 0 {
		readers = 25
	}
	maxIdle := min(5, readers)
	return OpenSQLiteWithPool(path, readers, maxIdle, 5*time.Minute, time.Minute, legacySecrets...)
}

// OpenSQLiteWithPool opens both handles using the configured read-pool limits.
func OpenSQLiteWithPool(path string, readers, maxIdle int, maxLifetime, maxIdleTime time.Duration, legacySecrets ...map[string]string) (*Store, error) {
	if readers <= 0 {
		readers = 25
	}
	if maxIdle < 0 || maxIdle > readers {
		maxIdle = readers
	}
	writeDB, err := openSQLiteHandle(path, true)
	if err != nil {
		return nil, err
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	writeDB.SetConnMaxLifetime(0)
	writeDB.SetConnMaxIdleTime(0)

	readDB, err := openSQLiteHandle(path, false)
	if err != nil {
		return nil, errors.Join(err, writeDB.Close())
	}
	readDB.SetMaxOpenConns(readers)
	readDB.SetMaxIdleConns(maxIdle)
	readDB.SetConnMaxLifetime(maxLifetime)
	readDB.SetConnMaxIdleTime(maxIdleTime)
	if err := initializeAppSecrets(writeDB, legacySecrets...); err != nil {
		return nil, errors.Join(fmt.Errorf("db: initialize application secrets: %w", err), readDB.Close(), writeDB.Close())
	}
	store := &Store{w: writeDB, r: readDB}
	store.legacySecretsImported.Store(true)
	return store, nil
}

// LegacyAppSecretsImported reports whether startup initialization reached the
// primary database with the supplied legacy values before generating defaults.
func (s *Store) LegacyAppSecretsImported() bool {
	return s != nil && s.legacySecretsImported.Load()
}

// Read runs fn with the query-only read pool and a bounded context.
func (s *Store) Read(ctx context.Context, fn func(context.Context, *sql.DB) error) error {
	if s == nil || s.r == nil {
		return errors.New("db: read from a closed store")
	}
	if fn == nil {
		return errors.New("db: nil read callback")
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(ctx, s.r)
}

// Exec runs a single write statement inside the store's retried write path.
func (s *Store) Exec(query string, args ...any) (sql.Result, error) {
	return s.ExecContext(context.Background(), query, args...)
}

// ExecContext runs a single write statement inside the store's retried write path.
func (s *Store) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	var result sql.Result
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = tx.Exec(rewriteTableNames(query, s.remote && !s.localMirrorActive()), args...)
		return err
	})
	return result, err
}

// Query runs a bounded read query through the query-only pool.
func (s *Store) Query(query string, args ...any) (*sql.Rows, error) {
	return s.QueryContext(context.Background(), query, args...)
}

// QueryContext runs a bounded read query through the query-only pool.
func (s *Store) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if s == nil || s.r == nil {
		return nil, errors.New("db: query from a closed store")
	}
	timeout := queryReadTimeout(query)
	if cache := s.cacheReader(query, s.localMirrorActive()); cache != nil {
		cacheCtx, cacheCancel := context.WithCancel(ctx)
		time.AfterFunc(timeout, cacheCancel)
		rows, err := cache.QueryContext(cacheCtx, query, args...)
		if err == nil {
			return rows, nil
		}
	}
	queryCtx, cancel := context.WithCancel(ctx)
	time.AfterFunc(timeout, cancel)
	rows, err := s.r.QueryContext(queryCtx, rewriteTableNames(query, s.remote && !s.localMirrorActive()), args...)
	if s.remote && (err == nil || isConnectionFailure(err)) {
		s.setRemoteOnline(err == nil, err)
	}
	if err != nil {
		cancel()
		if s.remote && isConnectionFailure(err) {
			if cache := s.cacheReader(query, true); cache != nil {
				cacheCtx, cacheCancel := context.WithCancel(ctx)
				time.AfterFunc(timeout, cacheCancel)
				if cached, cacheErr := cache.QueryContext(cacheCtx, query, args...); cacheErr == nil {
					return cached, nil
				}
			}
		}
		return nil, err
	}
	return rows, nil
}

// QueryRow runs a bounded single-row query through the query-only pool.
func (s *Store) QueryRow(query string, args ...any) *sql.Row {
	return s.QueryRowContext(context.Background(), query, args...)
}

// QueryRowContext runs a bounded single-row query through the query-only pool.
func (s *Store) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if s == nil || s.r == nil {
		return (&sql.DB{}).QueryRowContext(ctx, query, args...)
	}
	timeout := queryReadTimeout(query)
	if cache := s.cacheReader(query, s.localMirrorActive()); cache != nil {
		cacheCtx, cacheCancel := context.WithCancel(ctx)
		time.AfterFunc(timeout, cacheCancel)
		row := cache.QueryRowContext(cacheCtx, query, args...)
		if row.Err() == nil {
			return row
		}
	}
	queryCtx, cancel := context.WithCancel(ctx)
	time.AfterFunc(timeout, cancel)
	row := s.r.QueryRowContext(queryCtx, rewriteTableNames(query, s.remote && !s.localMirrorActive()), args...)
	if s.remote && (row.Err() == nil || isConnectionFailure(row.Err())) {
		s.setRemoteOnline(row.Err() == nil, row.Err())
	}
	if s.remote && row.Err() != nil && isConnectionFailure(row.Err()) {
		if cache := s.cacheReader(query, true); cache != nil {
			cacheCtx, cacheCancel := context.WithCancel(ctx)
			time.AfterFunc(timeout, cacheCancel)
			cached := cache.QueryRowContext(cacheCtx, query, args...)
			if cached.Err() == nil {
				return cached
			}
		}
	}
	return row
}

// PingContext checks connectivity through the read-only pool.
func (s *Store) PingContext(ctx context.Context) error {
	if s == nil || s.r == nil {
		return errors.New("db: ping a closed store")
	}
	pingCtx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	err := s.r.PingContext(pingCtx)
	if s.remote {
		s.setRemoteOnline(err == nil, err)
	}
	return err
}

// RemoteAvailable reports the last connectivity result for a remote database.
func (s *Store) RemoteAvailable() bool {
	return s != nil && (!s.remote || s.remoteOnline.Load())
}

// CacheEnabled reports whether a local SQLite read replica is open.
func (s *Store) CacheEnabled() bool {
	return s != nil && s.cache != nil
}

type MirrorStatus string

type MirrorStatusChange struct {
	Previous MirrorStatus
	Current  MirrorStatus
	Error    string
}

// SyncConflict contains only table and row metadata; it never contains row values.
type SyncConflict struct {
	Table           string
	RowKey          string
	LocalUpdatedAt  string
	RemoteUpdatedAt string
}

const (
	MirrorStatusHealthy     MirrorStatus = "healthy"
	MirrorStatusDegraded    MirrorStatus = "degraded"
	MirrorStatusUnavailable MirrorStatus = "unavailable"
	MirrorStatusReplaying   MirrorStatus = "replaying"
	MirrorStatusSyncing     MirrorStatus = "syncing"
)

// MirrorStatus reports whether the remote is serving, the mirror is usable,
// or reconciliation is in progress.
func (s *Store) MirrorStatus() MirrorStatus {
	if s == nil || !s.remote {
		return MirrorStatusHealthy
	}
	if !s.remoteOnline.Load() {
		if s.CacheReady() {
			return MirrorStatusDegraded
		}
		return MirrorStatusUnavailable
	}
	switch s.syncPhase.Load() {
	case cacheSyncReplaying:
		return MirrorStatusReplaying
	case cacheSyncFull:
		return MirrorStatusSyncing
	}
	return MirrorStatusHealthy
}

// SetSyncConflictHandler registers a callback for safe row metadata only.
func (s *Store) SetSyncConflictHandler(handler func(SyncConflict)) {
	if s == nil {
		return
	}
	s.conflictHandlerMu.Lock()
	s.conflictHandler = handler
	s.conflictHandlerMu.Unlock()
}

// SyncConflictCount reports the number of conflicts found by this process.
func (s *Store) SyncConflictCount() int64 {
	if s == nil {
		return 0
	}
	return s.syncConflictCount.Load()
}

// LastSyncReplayedCount reports journal entries applied to the remote during
// the most recent mirror reconciliation, excluding entries resolved as conflicts.
func (s *Store) LastSyncReplayedCount() int64 {
	if s == nil {
		return 0
	}
	return s.replayedJournalCount.Load()
}

// SetMirrorStatusHandler registers a callback for degraded and recovered
// transitions. Error text is redacted before it is supplied.
func (s *Store) SetMirrorStatusHandler(handler func(MirrorStatusChange)) {
	if s == nil {
		return
	}
	s.statusHandlerMu.Lock()
	s.statusHandler = handler
	s.statusHandlerMu.Unlock()
}

func (s *Store) setRemoteOnline(online bool, cause error) {
	if s == nil || !s.remote {
		return
	}
	s.remoteErrorMu.Lock()
	if online {
		s.lastRemoteError = ""
	} else if cause != nil {
		s.lastRemoteError = s.safeCacheError(cause)
	}
	s.remoteErrorMu.Unlock()
	previous := s.MirrorStatus()
	s.remoteOnline.Store(online)
	current := s.MirrorStatus()
	if previous == current {
		return
	}
	s.emitMirrorStatusChange(previous, current, cause)
}

// LastMirrorError returns the last redacted remote connectivity error.
func (s *Store) LastMirrorError() string {
	if s == nil {
		return ""
	}
	s.remoteErrorMu.RLock()
	defer s.remoteErrorMu.RUnlock()
	return s.lastRemoteError
}

func (s *Store) setSyncPhase(phase int32) {
	if s == nil {
		return
	}
	previous := s.MirrorStatus()
	s.syncPhase.Store(phase)
	current := s.MirrorStatus()
	if previous != current {
		s.emitMirrorStatusChange(previous, current, nil)
	}
}

func (s *Store) emitMirrorStatusChange(previous, current MirrorStatus, cause error) {
	change := MirrorStatusChange{Previous: previous, Current: current}
	if cause != nil {
		change.Error = s.safeCacheError(cause)
	}
	s.statusHandlerMu.RLock()
	handler := s.statusHandler
	s.statusHandlerMu.RUnlock()
	if handler != nil {
		handler(change)
	}
}

// HealthProbe verifies that both database pools can execute a trivial query.
func (s *Store) HealthProbe(ctx context.Context) error {
	if s == nil || s.r == nil || s.w == nil {
		return errors.New("db: health probe on a closed store")
	}
	for _, pool := range []*sql.DB{s.w, s.r} {
		var value int
		if err := pool.QueryRowContext(ctx, "SELECT 1").Scan(&value); err != nil {
			if s.remote {
				s.setRemoteOnline(false, err)
			}
			return fmt.Errorf("db: health probe: %w", err)
		}
	}
	if s.remote {
		s.setRemoteOnline(true, nil)
	}
	return nil
}

// Stats combines connection statistics from the read and write pools.
func (s *Store) Stats() sql.DBStats {
	if s == nil {
		return sql.DBStats{}
	}
	readStats, writeStats := sql.DBStats{}, sql.DBStats{}
	if s.r != nil {
		readStats = s.r.Stats()
	}
	if s.w != nil {
		writeStats = s.w.Stats()
	}
	readStats.MaxOpenConnections += writeStats.MaxOpenConnections
	readStats.OpenConnections += writeStats.OpenConnections
	readStats.InUse += writeStats.InUse
	readStats.Idle += writeStats.Idle
	readStats.WaitCount += writeStats.WaitCount
	readStats.WaitDuration += writeStats.WaitDuration
	readStats.MaxIdleClosed += writeStats.MaxIdleClosed
	readStats.MaxIdleTimeClosed += writeStats.MaxIdleTimeClosed
	readStats.MaxLifetimeClosed += writeStats.MaxLifetimeClosed
	return readStats
}

// WriteMapped runs a retried write transaction and supplies the database namespace mapper.
func (s *Store) WriteMapped(ctx context.Context, fn func(*sql.Tx, func(string) string) error) error {
	if fn == nil {
		return errors.New("db: nil mapped write callback")
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		return fn(tx, func(query string) string { return rewriteTableNames(query, s.remote && !s.localMirrorActive()) })
	})
}

// Write runs fn in one transaction and retries busy failures up to five
// attempts within a ten-second context deadline.
func (s *Store) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	if s == nil || s.w == nil {
		return errors.New("db: write to a closed store")
	}
	if fn == nil {
		return errors.New("db: nil write callback")
	}
	writeLocked := false
	if s.remote && s.cache != nil {
		s.cacheWriteMu.Lock()
		phase := s.syncPhase.Load()
		if phase == cacheSyncFull {
			s.cacheWriteMu.Unlock()
			return ErrDatabaseSyncing
		}
		if !s.remoteOnline.Load() || phase == cacheSyncReplaying {
			s.cacheWriteMu.Unlock()
			return s.writeOfflineCache(ctx, fn)
		}
		writeLocked = true
		defer func() {
			if writeLocked {
				s.cacheWriteMu.Unlock()
			}
		}()
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	caller := callingFunction(2)
	var totalWait time.Duration
	var busyRetries int
	defer func() { ObserveWriteWait(totalWait, busyRetries) }()
	var err error
	for attempt := 0; attempt < busyRetryAttempts; attempt++ {
		var retry bool
		var wait time.Duration
		retry, wait, err = s.writeOnce(ctx, fn)
		totalWait += wait
		if retry && isBusy(err) {
			busyRetries++
		}
		if !retry || !isBusy(err) {
			if totalWait > time.Second {
				log.Printf("WARN db.busy wait_ms=%d caller=%q", totalWait.Milliseconds(), caller)
			}
			if s.remote && s.cache != nil {
				if writeLocked {
					s.cacheWriteMu.Unlock()
					writeLocked = false
				}
				if err != nil {
					probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
					probeErr := s.r.PingContext(probeCtx)
					s.setRemoteOnline(probeErr == nil, probeErr)
					probeCancel()
					if retry && isConnectionFailure(err) && probeErr != nil {
						return s.writeOfflineCache(ctx, fn)
					}
				} else {
					s.setRemoteOnline(true, nil)
					if syncErr := s.SyncCache(ctx); syncErr != nil {
						s.invalidateCache(syncErr)
					}
				}
			}
			return err
		}
		if attempt+1 == busyRetryAttempts {
			break
		}
		backoff := time.Duration(25*(1<<attempt))*time.Millisecond + time.Duration(rand.IntN(25))*time.Millisecond
		totalWait += backoff
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if totalWait > time.Second {
		log.Printf("WARN db.busy wait_ms=%d caller=%q", totalWait.Milliseconds(), caller)
	}
	return err
}

func (s *Store) localMirrorActive() bool {
	return s != nil && s.remote && s.cache != nil && (!s.remoteOnline.Load() || s.syncPhase.Load() == cacheSyncReplaying)
}

func isConnectionFailure(err error) bool {
	if err == nil {
		return false
	}
	var networkError net.Error
	if errors.As(err, &networkError) || errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"connection refused", "connection reset", "connection closed", "connection lost", "network is unreachable", "host is unreachable", "failed to connect", "connection timed out", "no route to host", "server is unavailable"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func (s *Store) writeOnce(ctx context.Context, fn func(*sql.Tx) error) (bool, time.Duration, error) {
	started := time.Now()
	tx, err := s.w.BeginTx(ctx, nil)
	lockWait := time.Since(started)
	if err != nil {
		return true, lockWait, err
	}
	if err := fn(tx); err != nil {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
		return true, lockWait, err
	}
	// A commit error is never replayed: the caller cannot safely know whether
	// the server committed before the connection reported an error.
	if err := tx.Commit(); err != nil {
		return false, lockWait, err
	}
	return false, lockWait, nil
}

// Close checkpoints the WAL, closes read connections, then closes the writer.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	if s.cacheStop != nil {
		if s.cacheCancel != nil {
			s.cacheCancel()
		}
		s.cacheStopOne.Do(func() { close(s.cacheStop) })
		<-s.cacheDone
	}
	var checkpointErr error
	if s.w != nil && !s.remote {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, checkpointErr = s.w.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
		cancel()
	}
	var readErr, writeErr error
	if s.r != nil {
		readErr = s.r.Close()
	}
	if s.w != nil && s.w != s.r {
		writeErr = s.w.Close()
	}
	var cacheErr error
	if s.cache != nil {
		cacheErr = s.cache.Close()
	}
	return errors.Join(checkpointErr, readErr, writeErr, cacheErr)
}

// Snapshot copies a consistent SQLite snapshot to a new database file using
// VACUUM INTO on the serialized write handle.
func (s *Store) Snapshot(ctx context.Context, destination string) error {
	if s == nil || s.w == nil {
		return errors.New("db: snapshot from a closed store")
	}
	if s.remote {
		return errors.New("db: SQLite snapshot is unavailable for remote libsql databases")
	}
	if strings.TrimSpace(destination) == "" {
		return errors.New("db: snapshot destination is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if _, err := s.w.ExecContext(ctx, `VACUUM INTO ?`, destination); err != nil {
		return fmt.Errorf("db: create SQLite snapshot: %w", err)
	}
	return nil
}

var serverTableAndIndexNames = []string{
	"api_tokens", "app_secrets", "captcha_challenges", "compliance_events", "owner_cookie_migrations", "owners",
	"pgp_metadata", "pgp_rotation_journal", "rate_limits", "scheduler_history", "scheduler_tasks",
	"security_reports", "security_thanks", "server_state", "idx_api_tokens_active", "idx_api_tokens_hash",
	"idx_api_tokens_owner", "idx_api_tokens_prefix", "idx_rate_limits_window", "idx_scheduler_history_task", "idx_scheduler_history_started", "idx_scheduler_tasks_id",
	"idx_security_reports_status",
}

// DatabaseObjectName applies the single database namespace rule to table and index names.
func DatabaseObjectName(remote bool, name string) string {
	if remote && !strings.HasPrefix(name, "srv_") {
		return "srv_" + name
	}
	return name
}

func rewriteTableNames(query string, remote bool) string {
	if !remote {
		return query
	}
	for _, name := range serverTableAndIndexNames {
		query = regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(name)+`\b`).ReplaceAllString(query, DatabaseObjectName(remote, name))
	}
	return query
}

func sqliteDSN(raw string, write bool) (string, error) {
	raw = strings.TrimSpace(raw)
	var parsed *url.URL
	var err error
	if raw == ":memory:" {
		parsed = &url.URL{Scheme: "file", Opaque: ":memory:"}
	} else if strings.HasPrefix(strings.ToLower(raw), "file:") {
		parsed, err = url.Parse(raw)
		if err != nil {
			return "", fmt.Errorf("db: invalid SQLite URL: %w", err)
		}
	} else {
		parsed = &url.URL{Scheme: "file", Path: raw}
	}
	query := parsed.Query()
	query.Add("_pragma", "busy_timeout(10000)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "synchronous(NORMAL)")
	query.Add("_pragma", "foreign_keys(1)")
	if !write {
		query.Add("_pragma", "query_only(1)")
	} else {
		query.Set("_txlock", "immediate")
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func isBusy(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToUpper(err.Error())
	return strings.Contains(message, "SQLITE_BUSY") || strings.Contains(message, "SQLITE_LOCKED") || strings.Contains(message, "DATABASE IS LOCKED")
}

func callingFunction(skip int) string {
	pc, _, _, ok := runtime.Caller(skip)
	if !ok {
		return "unknown"
	}
	function := runtime.FuncForPC(pc)
	if function == nil {
		return "unknown"
	}
	return function.Name()
}
