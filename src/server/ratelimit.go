package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cachepkg "github.com/apimgr/airports/src/cache"
	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/config"
	dbmetrics "github.com/apimgr/airports/src/db"
	"github.com/apimgr/airports/src/mode"
	"github.com/apimgr/airports/src/notify"
	"github.com/go-chi/chi/v5/middleware"
	"golang.org/x/time/rate"
)

// requestFloodWindow bounds how recent rate-limit rejections must be to
// count toward the abuse-detection "10x rate limit in short burst" trigger
// (AI.md PART 11 "Abuse Detection"); a gap longer than this resets the
// per-IP rejection counter rather than accumulating forever.
const requestFloodWindow = time.Minute

// ipLimiter holds a rate limiter and the last-seen time for an IP, plus the
// request-flood abuse-detection rejection counter.
type ipLimiter struct {
	limiter        *rate.Limiter
	lastSeen       time.Time
	rejections     int
	windowStart    time.Time
	floodTriggered bool
}

type ownerTokenActivity struct {
	ownerID  string
	idColumn string
	usedAt   int64
}

// RateLimiter is a per-identity rate limiter store. When cfg/blockStore are set
// (via NewRateLimiter) it also implements the request-flood abuse-detection
// auto-block/auto-alert trigger from AI.md PART 11 "Abuse Detection".
type RateLimiter struct {
	mu                 sync.Mutex
	dbRateMu           sync.Mutex
	flushOnce          sync.Once
	flushStopOnce      sync.Once
	flushMu            sync.Mutex
	limiters           map[string]*ipLimiter
	windows            map[string]map[string][]time.Time
	reportCounters     map[string]rateWindowCounter
	counterMirror      map[string]rateWindowCounter
	pendingOwnerTokens map[string]ownerTokenActivity
	r                  rate.Limit
	b                  int
	read               config.RateLimitBucket
	write              config.RateLimitBucket
	health             config.RateLimitBucket
	strict             config.RateLimitBucket
	authFailures       config.RateLimitBucket
	reports            config.RateLimitBucket
	reportsBurst       config.RateLimitBucket
	global             int
	installationSecret []byte

	cfg                     *config.ApplicationConfig
	configDir               string
	blockStore              *BlockStore
	metrics                 *appMetrics
	db                      dbmetrics.Handle
	fallbackDB              dbmetrics.Handle
	cache                   cachepkg.RateLimitStore
	externalCacheConfigured bool
	externalCacheFallback   bool
	counterMirrorFallback   bool
	storageWarningLogged    bool
	debugLogCache           atomic.Bool
	debugLogDB              func(string, []any, time.Duration, int64, error)
	flushStop               chan struct{}
	flushDone               chan struct{}
}

// NewConfiguredRateLimiter builds weighted sliding-window buckets from
// server.rate_limit. Persistence is attached by Server.New.
func NewConfiguredRateLimiter(cfg *config.ApplicationConfig, configDir string, blockStore *BlockStore) *RateLimiter {
	defaults := config.DefaultApplicationConfig().Server.RateLimit
	limits := defaults
	if cfg != nil {
		limits = cfg.Server.RateLimit
	}
	if limits.Read.Requests <= 0 || limits.Read.Window <= 0 {
		limits.Read = defaults.Read
	}
	if limits.Write.Requests <= 0 || limits.Write.Window <= 0 {
		limits.Write = defaults.Write
	}
	if limits.Health.Requests <= 0 || limits.Health.Window <= 0 {
		limits.Health = defaults.Health
	}
	if limits.Strict.Requests <= 0 || limits.Strict.Window <= 0 {
		limits.Strict = defaults.Strict
	}
	if limits.AuthFailures.Requests <= 0 || limits.AuthFailures.Window <= 0 {
		limits.AuthFailures = defaults.AuthFailures
	}
	reports := config.RateLimitBucket{Requests: 60, Window: 60}
	reportsBurst := config.RateLimitBucket{Requests: 10, Window: 10}
	if cfg != nil && cfg.Web.Reports.RateLimitPerMinute > 0 {
		reports.Requests = cfg.Web.Reports.RateLimitPerMinute
	}
	if cfg != nil && cfg.Web.Reports.RateLimitPerIPBurst > 0 {
		reportsBurst.Requests = cfg.Web.Reports.RateLimitPerIPBurst
	}
	if limits.GlobalBurst <= 0 {
		limits.GlobalBurst = defaults.GlobalBurst
	}
	rl := &RateLimiter{
		limiters:       make(map[string]*ipLimiter),
		windows:        make(map[string]map[string][]time.Time),
		reportCounters: make(map[string]rateWindowCounter),
		counterMirror:  make(map[string]rateWindowCounter),
		read:           limits.Read,
		write:          limits.Write,
		health:         limits.Health,
		strict:         limits.Strict,
		authFailures:   limits.AuthFailures,
		reports:        reports,
		reportsBurst:   reportsBurst,
		global:         limits.GlobalBurst,
		cfg:            cfg,
		configDir:      configDir,
		blockStore:     blockStore,
	}
	rl.debugLogCache.Store(cfg != nil && cfg.Server.Debug.LogCache)
	go rl.cleanupLoop()
	return rl
}

// SetPersistence selects the external cache when configured, otherwise server.db.
// The local mirror is seeded from and flushed to server.db for bounded fallback.
func (rl *RateLimiter) SetPersistence(database dbmetrics.Handle, cache cachepkg.Cache, cacheConfigured bool) error {
	if database != nil {
		var encoded []byte
		if err := database.QueryRow(`SELECT value FROM app_secrets WHERE name = 'installation_secret'`).Scan(&encoded); err != nil {
			return fmt.Errorf("rate limit: load installation secret: %w", err)
		}
		secret := dbmetrics.DecodeAppSecret("installation_secret", encoded)
		if len(secret) != 32 {
			return errors.New("rate limit: invalid installation secret")
		}
		rl.mu.Lock()
		rl.installationSecret = append([]byte(nil), secret...)
		rl.mu.Unlock()
	}
	rl.mu.Lock()
	hasInstallationSecret := len(rl.installationSecret) == 32
	rl.mu.Unlock()
	if (database != nil || cacheConfigured) && !hasInstallationSecret {
		return errors.New("rate limit: installation secret is required for persistent counters")
	}
	var schemaErr error
	if database != nil {
		schemaErr = ensureRateLimitSchema(database)
		if schemaErr == nil {
			schemaErr = rl.seedRateLimitCounters(database)
		}
		if schemaErr != nil {
			rl.warnStorageFallback("database", schemaErr)
		}
	}
	rl.mu.Lock()
	rl.externalCacheConfigured = cacheConfigured
	rl.counterMirrorFallback = false
	rl.fallbackDB = database
	if cacheConfigured {
		store, ok := cache.(cachepkg.RateLimitStore)
		rl.cache = store
		rl.db = nil
		rl.externalCacheFallback = !ok
		rl.mu.Unlock()
		if database != nil && schemaErr == nil {
			rl.startCounterFlushLoop()
		}
		if !ok {
			rl.warnStorageFallback("cache", errors.New("rate-limit operations unavailable"))
		}
		return schemaErr
	}
	rl.cache = nil
	rl.externalCacheFallback = false
	rl.db = database
	rl.mu.Unlock()
	if database == nil {
		return nil
	}
	if schemaErr != nil {
		rl.mu.Lock()
		rl.db = nil
		rl.counterMirrorFallback = true
		rl.mu.Unlock()
		return schemaErr
	}
	if err := cleanupRateLimitRows(database, time.Now().Add(-rl.maxRateLimitWindow()).Unix(), 500); err != nil {
		rl.warnStorageFallback("database", err)
	}
	rl.startCounterFlushLoop()
	return nil
}

func (rl *RateLimiter) seedRateLimitCounters(database dbmetrics.Handle) (resultErr error) {
	rows, err := database.Query(`SELECT key,count,prev_count,window_start FROM rate_limits`)
	if err != nil {
		return err
	}
	defer func() {
		if err := rows.Close(); resultErr == nil && err != nil {
			resultErr = err
		}
	}()
	seeded := make(map[string]rateWindowCounter)
	for rows.Next() {
		var key string
		var counter rateWindowCounter
		if err := rows.Scan(&key, &counter.count, &counter.previous, &counter.start); err != nil {
			return err
		}
		seeded[key] = counter
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rl.mu.Lock()
	rl.counterMirror = seeded
	rl.mu.Unlock()
	return nil
}

func (rl *RateLimiter) startCounterFlushLoop() {
	rl.flushOnce.Do(func() {
		rl.flushStop = make(chan struct{})
		rl.flushDone = make(chan struct{})
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			defer close(rl.flushDone)
			for {
				select {
				case <-ticker.C:
					if err := rl.flushRateLimitCounters(); err != nil {
						rl.warnStorageFallback("database", err)
					}
				case <-rl.flushStop:
					return
				}
			}
		}()
	})
}

func (rl *RateLimiter) flushRateLimitCounters() error {
	rl.flushMu.Lock()
	defer rl.flushMu.Unlock()
	rl.mu.Lock()
	database := rl.fallbackDB
	snapshot := make(map[string]rateWindowCounter, len(rl.counterMirror))
	oldest := time.Now().Add(-2 * rl.maxRateLimitWindow()).Unix()
	for key, counter := range rl.counterMirror {
		if counter.start < oldest {
			delete(rl.counterMirror, key)
			continue
		}
		snapshot[key] = counter
	}
	tokenSnapshot := make(map[string]ownerTokenActivity, len(rl.pendingOwnerTokens))
	for tokenID, activity := range rl.pendingOwnerTokens {
		tokenSnapshot[tokenID] = activity
	}
	rl.mu.Unlock()
	if database == nil || len(snapshot) == 0 && len(tokenSnapshot) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := dbmetrics.Transaction(ctx, database, func(tx *dbmetrics.TransactionHandle) error {
		for key, counter := range snapshot {
			if err := saveRateCounter(tx, ctx, key, counter, time.Now()); err != nil {
				return err
			}
		}
		for tokenID, activity := range tokenSnapshot {
			query := fmt.Sprintf("UPDATE api_tokens SET last_used_at = CASE WHEN last_used_at IS NULL OR last_used_at < ? THEN ? ELSE last_used_at END WHERE %s = ? AND revoked_at IS NULL", activity.idColumn)
			result, err := tx.ExecContext(ctx, query, activity.usedAt, activity.usedAt, tokenID)
			if err != nil {
				return err
			}
			updated, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if updated == 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, "UPDATE owners SET last_seen_at = ? WHERE id = ? AND last_seen_at < ?", activity.usedAt, activity.ownerID, activity.usedAt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	rl.mu.Lock()
	for tokenID, activity := range tokenSnapshot {
		if rl.pendingOwnerTokens[tokenID] == activity {
			delete(rl.pendingOwnerTokens, tokenID)
		}
	}
	rl.mu.Unlock()
	return nil
}

func (rl *RateLimiter) recordOwnerTokenUse(tokenID, ownerID, idColumn string, lastUsed, ownerLastSeen sql.NullInt64, now time.Time) {
	if rl == nil || tokenID == "" || ownerID == "" || (idColumn != "id" && idColumn != "public_id") {
		return
	}
	nowUnix := now.Unix()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if pending, ok := rl.pendingOwnerTokens[tokenID]; ok && nowUnix-pending.usedAt < 60 {
		return
	}
	if !lastUsed.Valid || nowUnix-lastUsed.Int64 >= 60 || !ownerLastSeen.Valid || nowUnix-ownerLastSeen.Int64 >= 60 {
		if rl.pendingOwnerTokens == nil {
			rl.pendingOwnerTokens = make(map[string]ownerTokenActivity)
		}
		rl.pendingOwnerTokens[tokenID] = ownerTokenActivity{ownerID: ownerID, idColumn: idColumn, usedAt: nowUnix}
	}
}

func (rl *RateLimiter) rateLimitKey(identity, class string) string {
	rl.mu.Lock()
	digest := rateLimitKeyWithSecret(identity, class, rl.installationSecret)
	rl.mu.Unlock()
	return digest
}

func rateLimitKeyWithSecret(identity, class string, secret []byte) string {
	if len(secret) == 0 {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(identity+"\x00"+class)))
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(identity + "\x00" + class))
	return fmt.Sprintf("%x", mac.Sum(nil))
}

func (rl *RateLimiter) maxRateLimitWindow() time.Duration {
	maxWindow := time.Minute
	for _, seconds := range []int{rl.read.Window, rl.write.Window, rl.health.Window, rl.strict.Window, rl.authFailures.Window, 60} {
		if duration := time.Duration(seconds) * time.Second; duration > maxWindow {
			maxWindow = duration
		}
	}
	return maxWindow
}

// ShutdownRateLimitCounters stops periodic persistence and flushes the final
// in-process snapshot to server.db.
func (rl *RateLimiter) ShutdownRateLimitCounters() error {
	rl.mu.Lock()
	stop, done := rl.flushStop, rl.flushDone
	rl.mu.Unlock()
	if stop == nil {
		return nil
	}
	rl.flushStopOnce.Do(func() { close(stop) })
	if done != nil {
		<-done
	}
	return rl.flushRateLimitCounters()
}

// ExternalCacheDegraded reports that external-cache rate limiting currently
// uses the server.db-seeded in-process fallback.
func (rl *RateLimiter) ExternalCacheDegraded() bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return rl.externalCacheConfigured && rl.externalCacheFallback
}

func ensureRateLimitSchema(database dbmetrics.Handle) error {
	query := `CREATE TABLE IF NOT EXISTS rate_limits (
		key TEXT PRIMARY KEY,
		count INTEGER NOT NULL DEFAULT 1,
		prev_count INTEGER NOT NULL DEFAULT 0,
		window_start INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
		updated_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
	)`
	started := time.Now()
	result, err := database.Exec(query)
	logRateLimitSQL(query, 0, started, result, err)
	if err != nil {
		return fmt.Errorf("rate limit: create schema: %w", err)
	}
	columns, columnErr := database.Query(`SELECT prev_count FROM rate_limits LIMIT 0`)
	if columnErr == nil {
		columnErr = columns.Close()
	}
	if columnErr != nil {
		query = `ALTER TABLE rate_limits ADD COLUMN prev_count INTEGER NOT NULL DEFAULT 0`
		started = time.Now()
		result, columnErr = database.Exec(query)
		logRateLimitSQL(query, 0, started, result, columnErr)
		if columnErr != nil {
			return fmt.Errorf("rate limit: migrate previous-window counter: %w", columnErr)
		}
	}
	query = `CREATE INDEX IF NOT EXISTS idx_rate_limits_window ON rate_limits(window_start)`
	started = time.Now()
	result, err = database.Exec(query)
	logRateLimitSQL(query, 0, started, result, err)
	if err != nil {
		return fmt.Errorf("rate limit: create window index: %w", err)
	}
	return nil
}

func cleanupRateLimitRows(database dbmetrics.Handle, before int64, batch int) error {
	if batch <= 0 || batch > 5000 {
		batch = 500
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	query := `DELETE FROM rate_limits WHERE key IN (
		SELECT key FROM rate_limits WHERE window_start < ? ORDER BY window_start LIMIT ?
	)`
	result, err := database.ExecContext(ctx, query, before, batch)
	logRateLimitSQL(query, 2, started, result, err)
	dbmetrics.ObserveQuery("delete", "rate_limits", started, err)
	return err
}

func logRateLimitSQL(query string, argumentCount int, started time.Time, result sql.Result, err error) {
	rows := int64(0)
	if result != nil {
		if affected, resultErr := result.RowsAffected(); resultErr == nil {
			rows = affected
		}
	}
	dbmetrics.LogQuery(query, argumentCount, started, rows, err)
}

// NewRateLimiter creates a new per-IP rate limiter.
// r = requests per second; b = burst size. cfg/configDir/blockStore wire up
// the request-flood abuse-detection auto-block/auto-alert trigger (AI.md
// PART 11 "Abuse Detection"); pass nil/"" /nil to disable it (e.g. tests
// that only exercise plain rate limiting).
func NewRateLimiter(r rate.Limit, b int, cfg *config.ApplicationConfig, configDir string, blockStore *BlockStore) *RateLimiter {
	rl := &RateLimiter{
		limiters:   make(map[string]*ipLimiter),
		r:          r,
		b:          b,
		cfg:        cfg,
		configDir:  configDir,
		blockStore: blockStore,
	}
	rl.debugLogCache.Store(cfg != nil && cfg.Server.Debug.LogCache)
	go rl.cleanupLoop()
	return rl
}

func (rl *RateLimiter) getLimiter(ip string) *rate.Limiter {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	entry, ok := rl.limiters[ip]
	if !ok {
		entry = &ipLimiter{limiter: rate.NewLimiter(rl.r, rl.b)}
		rl.limiters[ip] = entry
	}
	entry.lastSeen = time.Now()
	return entry.limiter
}

// allowConfigured applies the route-class bucket and the absolute per-identity
// ceiling, returning the active limit, remaining requests, and reset time.
func (rl *RateLimiter) allowConfigured(ip, method, requestPath string, now time.Time) (bool, int, int, time.Time, string) {
	return rl.allowConfiguredObserved(ip, method, requestPath, now, nil)
}

func (rl *RateLimiter) allowConfiguredObserved(ip, method, requestPath string, now time.Time, observeDB func(time.Duration)) (bool, int, int, time.Time, string) {
	if isReportRoute(requestPath) && method == http.MethodPost {
		return rl.allowConfiguredReportsObserved(ip, now, observeDB)
	}
	class, bucket := "read", rl.read
	if isHealthRateLimitPath(requestPath) {
		class, bucket = "health", rl.health
	} else if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete {
		class, bucket = "write", rl.write
	}
	return rl.allowConfiguredBucketObserved(ip, class, bucket, now, observeDB)
}

func isReportRoute(requestPath string) bool {
	parts := strings.Split(strings.Trim(requestPath, "/"), "/")
	for i := 0; i+2 < len(parts); i++ {
		if parts[i] != "server" || parts[i+1] != "reports" {
			continue
		}
		if i+3 != len(parts) {
			return false
		}
		switch parts[i+2] {
		case "csp", "nel", "default":
			return true
		default:
			return false
		}
	}
	return false
}

func isReportRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && isReportRoute(r.URL.Path)
}

func (rl *RateLimiter) allowConfiguredReportsObserved(identity string, now time.Time, observeDB func(time.Duration)) (bool, int, int, time.Time, string) {
	minuteWindow := time.Duration(rl.reports.Window) * time.Second
	burstWindow := time.Duration(rl.reportsBurst.Window) * time.Second
	minuteKey := rl.rateLimitKey(identity, "reports_minute")
	burstKey := rl.rateLimitKey(identity, "reports_burst")
	globalKey := rl.rateLimitKey(identity, "global")
	rl.mu.Lock()
	cacheStore, database := rl.cache, rl.db
	rl.mu.Unlock()
	store, supportsReports := cacheStore.(cachepkg.ReportRateLimitStore)
	if cacheStore != nil && !supportsReports {
		err := errors.New("cache: atomic dual-window report rate limiting unavailable")
		rl.warnStorageFallback("cache", err)
		rl.mu.Lock()
		rl.cache = nil
		rl.externalCacheFallback = true
		rl.mu.Unlock()
	}
	if supportsReports {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		started := time.Now()
		allowed, minuteCount, burstCount, globalCount, minuteReset, burstReset, globalReset, err := store.AllowReportRateLimit(ctx, minuteKey, burstKey, globalKey, now, minuteWindow, burstWindow, time.Minute, rl.reports.Requests, rl.reportsBurst.Requests, rl.global)
		cancel()
		rl.logRateLimitCache(minuteKey+":"+burstKey, "reports", allowed, time.Since(started), err)
		if err == nil {
			rl.mirrorReportCounters(identity, now)
			reset, limit, limitType := minuteReset, rl.reports.Requests, "per_ip"
			if !allowed {
				minuteRejected := minuteCount > rl.reports.Requests
				burstRejected := burstCount > rl.reportsBurst.Requests
				globalRejected := globalCount > rl.global
				if globalRejected {
					reset, limit, limitType = globalReset, rl.global, "global"
				}
				if burstRejected && (!minuteRejected || burstReset.Before(minuteReset)) {
					if !globalRejected || burstReset.Before(globalReset) {
						reset, limit, limitType = burstReset, rl.reportsBurst.Requests, "per_ip"
					}
				}
				if minuteRejected && (!burstRejected || minuteReset.Before(burstReset)) && (!globalRejected || minuteReset.Before(globalReset)) {
					reset, limit, limitType = minuteReset, rl.reports.Requests, "per_ip"
				}
			}
			if reset.IsZero() {
				reset = now.Add(minuteWindow)
			}
			remaining := limit - minuteCount
			if limit == rl.reportsBurst.Requests {
				remaining = limit - burstCount
			}
			if remaining < 0 {
				remaining = 0
			}
			return allowed, limit, remaining, reset, limitType
		}
		rl.warnStorageFallback("cache", err)
		rl.mu.Lock()
		rl.cache = nil
		rl.externalCacheFallback = true
		rl.mu.Unlock()
	}
	if database != nil {
		started := time.Now()
		allowed, limit, remaining, reset, limitType, err := rl.allowConfiguredReportsDatabase(database, identity, now)
		if observeDB != nil {
			observeDB(time.Since(started))
		}
		if err == nil {
			rl.mirrorReportCounters(identity, now)
			return allowed, limit, remaining, reset, limitType
		}
		rl.warnStorageFallback("database", err)
		rl.mu.Lock()
		rl.db = nil
		rl.counterMirrorFallback = true
		rl.mu.Unlock()
	}
	return rl.allowConfiguredReportsMemory(minuteKey, burstKey, globalKey, now)
}

func (rl *RateLimiter) allowConfiguredReportsMemory(minuteKey, burstKey, globalKey string, now time.Time) (bool, int, int, time.Time, string) {
	minuteWindow := time.Duration(rl.reports.Window) * time.Second
	burstWindow := time.Duration(rl.reportsBurst.Window) * time.Second
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.reportCounters == nil {
		rl.reportCounters = make(map[string]rateWindowCounter)
	}
	minuteStoreKey, burstStoreKey, globalStoreKey := "v1:"+minuteKey, "v1:"+burstKey, "v1:"+globalKey
	minute := rl.counterMirror[minuteStoreKey]
	burst := rl.counterMirror[burstStoreKey]
	global := rl.counterMirror[globalStoreKey]
	if testMinute, ok := rl.reportCounters[minuteKey]; ok {
		minute = testMinute
	}
	if testBurst, ok := rl.reportCounters[burstKey]; ok {
		burst = testBurst
	}
	var err error
	minute, err = loadRateCounterValue(minute.count, minute.previous, minute.start, now, minuteWindow)
	if err != nil {
		return false, 0, 0, now.Add(minuteWindow), "per_ip"
	}
	burst, err = loadRateCounterValue(burst.count, burst.previous, burst.start, now, burstWindow)
	if err != nil {
		return false, 0, 0, now.Add(burstWindow), "per_ip"
	}
	global, err = loadRateCounterValue(global.count, global.previous, global.start, now, time.Minute)
	if err != nil {
		return false, 0, 0, now.Add(time.Minute), "global"
	}
	minuteTotal := minute.weighted(now, minuteWindow)
	burstTotal := burst.weighted(now, burstWindow)
	globalTotal := global.weighted(now, time.Minute)
	allowed := minuteTotal+1 <= float64(rl.reports.Requests) && burstTotal+1 <= float64(rl.reportsBurst.Requests) && globalTotal+1 <= float64(rl.global)
	minuteReset := minute.resetTime(now, minuteWindow, rl.reports.Requests)
	burstReset := burst.resetTime(now, burstWindow, rl.reportsBurst.Requests)
	globalReset := global.resetTime(now, time.Minute, rl.global)
	minute.count++
	burst.count++
	global.count++
	rl.reportCounters[minuteKey] = minute
	rl.reportCounters[burstKey] = burst
	rl.reportCounters[globalKey] = global
	if rl.counterMirror == nil {
		rl.counterMirror = make(map[string]rateWindowCounter)
	}
	rl.counterMirror[minuteStoreKey] = minute
	rl.counterMirror[burstStoreKey] = burst
	rl.counterMirror[globalStoreKey] = global
	limit, remaining, reset := rl.reports.Requests, rl.reports.Requests-int(math.Ceil(minuteTotal))-1, minuteReset
	limitType := "per_ip"
	if globalTotal+1 > float64(rl.global) {
		limit, remaining, reset, limitType = rl.global, 0, globalReset, "global"
	}
	if burstTotal+1 > float64(rl.reportsBurst.Requests) && (minuteTotal+1 <= float64(rl.reports.Requests) || burstReset.Before(minuteReset)) && (globalTotal+1 <= float64(rl.global) || burstReset.Before(globalReset)) {
		limit, remaining, reset = rl.reportsBurst.Requests, rl.reportsBurst.Requests-int(math.Ceil(burstTotal))-1, burstReset
		limitType = "per_ip"
	}
	if minuteTotal+1 > float64(rl.reports.Requests) && (burstTotal+1 <= float64(rl.reportsBurst.Requests) || minuteReset.Before(burstReset)) && (globalTotal+1 <= float64(rl.global) || minuteReset.Before(globalReset)) {
		limit, remaining, reset, limitType = rl.reports.Requests, rl.reports.Requests-int(math.Ceil(minuteTotal))-1, minuteReset, "per_ip"
	}
	if remaining < 0 {
		remaining = 0
	}
	return allowed, limit, remaining, reset, limitType
}

func (rl *RateLimiter) allowConfiguredReportsDatabase(database dbmetrics.Handle, identity string, now time.Time) (bool, int, int, time.Time, string, error) {
	rl.dbRateMu.Lock()
	defer rl.dbRateMu.Unlock()
	minuteWindow := time.Duration(rl.reports.Window) * time.Second
	burstWindow := time.Duration(rl.reportsBurst.Window) * time.Second
	minuteKey := "v1:" + rl.rateLimitKey(identity, "reports_minute")
	burstKey := "v1:" + rl.rateLimitKey(identity, "reports_burst")
	globalKey := "v1:" + rl.rateLimitKey(identity, "global")
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	allowed := false
	limit, remaining, reset := rl.reports.Requests, 0, now.Add(minuteWindow)
	limitType := "per_ip"
	err := dbmetrics.Transaction(ctx, database, func(tx *dbmetrics.TransactionHandle) error {
		minute, err := loadRateCounter(tx, ctx, minuteKey, now, minuteWindow)
		if err != nil {
			return err
		}
		burst, err := loadRateCounter(tx, ctx, burstKey, now, burstWindow)
		if err != nil {
			return err
		}
		global, err := loadRateCounter(tx, ctx, globalKey, now, time.Minute)
		if err != nil {
			return err
		}
		minuteTotal := minute.weighted(now, minuteWindow)
		burstTotal := burst.weighted(now, burstWindow)
		globalTotal := global.weighted(now, time.Minute)
		allowed = minuteTotal+1 <= float64(rl.reports.Requests) && burstTotal+1 <= float64(rl.reportsBurst.Requests) && globalTotal+1 <= float64(rl.global)
		minuteReset, burstReset := minute.resetTime(now, minuteWindow, rl.reports.Requests), burst.resetTime(now, burstWindow, rl.reportsBurst.Requests)
		globalReset := global.resetTime(now, time.Minute, rl.global)
		limitType = "per_ip"
		if globalTotal+1 > float64(rl.global) {
			limit, reset, limitType = rl.global, globalReset, "global"
		}
		if burstTotal+1 > float64(rl.reportsBurst.Requests) && (minuteTotal+1 <= float64(rl.reports.Requests) || burstReset.Before(minuteReset)) && (globalTotal+1 <= float64(rl.global) || burstReset.Before(globalReset)) {
			limit, reset = rl.reportsBurst.Requests, burstReset
			limitType = "per_ip"
		}
		if minuteTotal+1 > float64(rl.reports.Requests) && (burstTotal+1 <= float64(rl.reportsBurst.Requests) || minuteReset.Before(burstReset)) && (globalTotal+1 <= float64(rl.global) || minuteReset.Before(globalReset)) {
			limit, reset = rl.reports.Requests, minuteReset
			limitType = "per_ip"
		}
		remaining = limit - int(math.Ceil(minuteTotal)) - 1
		if limit == rl.reportsBurst.Requests {
			remaining = limit - int(math.Ceil(burstTotal)) - 1
		}
		minute.count++
		burst.count++
		global.count++
		if err := saveRateCounter(tx, ctx, minuteKey, minute, now); err != nil {
			return err
		}
		if err := saveRateCounter(tx, ctx, burstKey, burst, now); err != nil {
			return err
		}
		return saveRateCounter(tx, ctx, globalKey, global, now)
	})
	if err != nil {
		return false, 0, 0, time.Time{}, "per_ip", err
	}
	if remaining < 0 {
		remaining = 0
	}
	return allowed, limit, remaining, reset, limitType, nil
}

func (rl *RateLimiter) allowConfiguredBucket(ip, class string, bucket config.RateLimitBucket, now time.Time) (bool, int, int, time.Time, string) {
	return rl.allowConfiguredBucketObserved(ip, class, bucket, now, nil)
}

func (rl *RateLimiter) allowConfiguredBucketObserved(ip, class string, bucket config.RateLimitBucket, now time.Time, observeDB func(time.Duration)) (bool, int, int, time.Time, string) {
	window := time.Duration(bucket.Window) * time.Second
	rl.mu.Lock()
	cacheStore, database := rl.cache, rl.db
	externalFallback := rl.externalCacheFallback || rl.counterMirrorFallback
	rl.mu.Unlock()
	useCounterMirror := externalFallback
	if cacheStore != nil {
		identity := rl.rateLimitKey(ip, class)
		globalIdentity := rl.rateLimitKey(ip, "global")
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		started := time.Now()
		allowed, classCount, globalCount, classReset, globalReset, err := cacheStore.AllowRateLimit(ctx, identity, globalIdentity, now, window, time.Minute, bucket.Requests, rl.global)
		cancel()
		rl.logRateLimitCache(identity, class, allowed, time.Since(started), err)
		if err == nil {
			rl.mirrorSecurityCounter(ip, class, now)
			if allowed {
				return true, bucket.Requests, bucket.Requests - classCount, now.Add(window), "per_ip"
			}
			limit, limitType := bucket.Requests, "per_ip"
			reset := classReset
			if globalCount >= rl.global {
				limit, reset, limitType = rl.global, globalReset, "global"
			}
			if reset.IsZero() {
				reset = now.Add(window)
			}
			return false, limit, 0, reset, limitType
		}
		rl.warnStorageFallback("cache", err)
		rl.mu.Lock()
		rl.cache = nil
		rl.externalCacheFallback = true
		rl.counterMirrorFallback = true
		rl.mu.Unlock()
		useCounterMirror = true
	}
	if database != nil && !externalFallback {
		debugLog := rl.debugLogDB
		if observeDB != nil {
			previous := debugLog
			debugLog = func(query string, args []any, duration time.Duration, rows int64, err error) {
				observeDB(duration)
				if previous != nil {
					previous(query, args, duration, rows, err)
				}
			}
		}
		allowed, limit, remaining, reset, limitType, err := rl.allowConfiguredDatabase(database, rl.global, ip, class, bucket, window, now, debugLog)
		if err == nil {
			rl.mirrorSecurityCounter(ip, class, now)
			return allowed, limit, remaining, reset, limitType
		}
		rl.warnStorageFallback("database", err)
		rl.mu.Lock()
		rl.db = nil
		rl.counterMirrorFallback = true
		rl.mu.Unlock()
		useCounterMirror = true
	}
	if useCounterMirror {
		return rl.allowConfiguredMirror(ip, class, bucket, now)
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	byClass := rl.windows[ip]
	if byClass == nil {
		byClass = make(map[string][]time.Time)
		rl.windows[ip] = byClass
	}
	classTimes := recentRateLimitTimes(byClass[class], now.Add(-window))
	globalTimes := recentRateLimitTimes(byClass["global"], now.Add(-time.Minute))
	byClass[class] = classTimes
	byClass["global"] = globalTimes
	classCount, globalCount := len(classTimes)+1, len(globalTimes)+1
	allowed := classCount <= bucket.Requests && globalCount <= rl.global
	limit, active, interval := bucket.Requests, classTimes, window
	limitType := "per_ip"
	if globalCount > rl.global {
		limit, active, interval = rl.global, globalTimes, time.Minute
		limitType = "global"
	}
	byClass[class] = append(classTimes, now)
	byClass["global"] = append(globalTimes, now)
	if allowed {
		return true, bucket.Requests, bucket.Requests - classCount, now.Add(window), limitType
	}
	if globalCount <= rl.global {
		limit, active, interval, limitType = bucket.Requests, classTimes, window, "per_ip"
	}
	reset := now.Add(interval)
	if len(active) > 0 {
		reset = active[0].Add(interval)
	}
	return false, limit, 0, reset, limitType
}

func (rl *RateLimiter) allowConfiguredMirror(identity, class string, bucket config.RateLimitBucket, now time.Time) (bool, int, int, time.Time, string) {
	window := time.Duration(bucket.Window) * time.Second
	classKey := "v1:" + rl.rateLimitKey(identity, class)
	globalKey := "v1:" + rl.rateLimitKey(identity, "global")
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.counterMirror == nil {
		rl.counterMirror = make(map[string]rateWindowCounter)
	}
	classCounter, exists := rl.counterMirror[classKey]
	if !exists {
		classCounter.start = now.Unix()
	} else {
		classCounter, _ = loadRateCounterValue(classCounter.count, classCounter.previous, classCounter.start, now, window)
	}
	globalCounter, exists := rl.counterMirror[globalKey]
	if !exists {
		globalCounter.start = now.Unix()
	} else {
		globalCounter, _ = loadRateCounterValue(globalCounter.count, globalCounter.previous, globalCounter.start, now, time.Minute)
	}
	classTotal := classCounter.weighted(now, window)
	globalTotal := globalCounter.weighted(now, time.Minute)
	allowed := classTotal+1 <= float64(bucket.Requests) && globalTotal+1 <= float64(rl.global)
	limit, reset, remaining := bucket.Requests, classCounter.resetTime(now, window, bucket.Requests), bucket.Requests-int(math.Ceil(classTotal))-1
	limitType := "per_ip"
	if globalTotal+1 > float64(rl.global) {
		limit, reset, remaining, limitType = rl.global, globalCounter.resetTime(now, time.Minute, rl.global), 0, "global"
	}
	classCounter.count++
	globalCounter.count++
	rl.counterMirror[classKey], rl.counterMirror[globalKey] = classCounter, globalCounter
	return allowed, limit, remaining, reset, limitType
}

func (rl *RateLimiter) mirrorSecurityCounter(ip, class string, now time.Time) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.counterMirror == nil {
		rl.counterMirror = make(map[string]rateWindowCounter)
	}
	classWindow := time.Minute
	switch class {
	case "read":
		classWindow = time.Duration(rl.read.Window) * time.Second
	case "write":
		classWindow = time.Duration(rl.write.Window) * time.Second
	case "health":
		classWindow = time.Duration(rl.health.Window) * time.Second
	case "strict":
		classWindow = time.Duration(rl.strict.Window) * time.Second
	case "auth_failures":
		classWindow = time.Duration(rl.authFailures.Window) * time.Second
	}
	addRateCounter(&rl.counterMirror, "v1:"+rateLimitKeyWithSecret(ip, class, rl.installationSecret), now, classWindow)
	addRateCounter(&rl.counterMirror, "v1:"+rateLimitKeyWithSecret(ip, "global", rl.installationSecret), now, time.Minute)
	if class != "strict" && class != "auth_failures" {
		return
	}
	byClass := rl.windows[ip]
	if byClass == nil {
		byClass = make(map[string][]time.Time)
		rl.windows[ip] = byClass
	}
	byClass[class] = append(byClass[class], now)
	byClass["global"] = append(byClass["global"], now)
}

func addRateCounter(counters *map[string]rateWindowCounter, key string, now time.Time, window time.Duration) {
	if *counters == nil {
		*counters = make(map[string]rateWindowCounter)
	}
	counter, exists := (*counters)[key]
	if !exists {
		counter.start = now.Unix()
	} else {
		counter, _ = loadRateCounterValue(counter.count, counter.previous, counter.start, now, window)
	}
	counter.count++
	(*counters)[key] = counter
}

func (rl *RateLimiter) mirrorReportCounters(identity string, now time.Time) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	addRateCounter(&rl.counterMirror, "v1:"+rateLimitKeyWithSecret(identity, "reports_minute", rl.installationSecret), now, time.Duration(rl.reports.Window)*time.Second)
	addRateCounter(&rl.counterMirror, "v1:"+rateLimitKeyWithSecret(identity, "reports_burst", rl.installationSecret), now, time.Duration(rl.reportsBurst.Window)*time.Second)
	addRateCounter(&rl.counterMirror, "v1:"+rateLimitKeyWithSecret(identity, "global", rl.installationSecret), now, time.Minute)
}

// authFailureLocked reports whether the IP has reached the failed-auth
// threshold, without recording another request in that bucket.
func (rl *RateLimiter) authFailureLocked(ip string, now time.Time) (bool, time.Time) {
	bucket := rl.authFailures
	window := time.Duration(bucket.Window) * time.Second
	if bucket.Requests <= 0 || window <= 0 {
		return false, time.Time{}
	}
	identity := rl.rateLimitKey(ip, "auth_failures")
	rl.mu.Lock()
	cacheStore, database := rl.cache, rl.db
	externalFallback := rl.externalCacheFallback || rl.counterMirrorFallback
	rl.mu.Unlock()
	if cacheStore != nil {
		if status, ok := cacheStore.(cachepkg.RateLimitStatusStore); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			globalIdentity := rl.rateLimitKey(ip, "global")
			count, reset, err := status.CheckRateLimit(ctx, identity, globalIdentity, now, window, bucket.Requests)
			cancel()
			if err == nil {
				return count >= bucket.Requests, reset
			}
			rl.warnStorageFallback("cache", err)
			rl.mu.Lock()
			rl.cache = nil
			rl.externalCacheFallback = true
			rl.mu.Unlock()
			externalFallback = true
			database = nil
		}
	}
	if database != nil {
		var count, previous int
		var start int64
		err := database.QueryRow(`SELECT count,prev_count,window_start FROM rate_limits WHERE key=?`, "v1:"+identity).Scan(&count, &previous, &start)
		if errors.Is(err, sql.ErrNoRows) {
			return false, time.Time{}
		}
		if err == nil {
			counter, _ := loadRateCounterValue(count, previous, start, now, window)
			return counter.weighted(now, window) >= float64(bucket.Requests), counter.resetTime(now, window, bucket.Requests)
		}
		rl.warnStorageFallback("database", err)
		rl.mu.Lock()
		rl.db = nil
		rl.counterMirrorFallback = true
		rl.mu.Unlock()
		externalFallback = true
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if externalFallback && len(rl.installationSecret) == 32 {
		key := "v1:" + rateLimitKeyWithSecret(ip, "auth_failures", rl.installationSecret)
		counter, ok := rl.counterMirror[key]
		if !ok {
			return false, time.Time{}
		}
		counter, _ = loadRateCounterValue(counter.count, counter.previous, counter.start, now, window)
		return counter.weighted(now, window) >= float64(bucket.Requests), counter.resetTime(now, window, bucket.Requests)
	}
	classes := rl.windows[ip]
	if classes == nil {
		return false, time.Time{}
	}
	active := recentRateLimitTimes(classes["auth_failures"], now.Add(-window))
	if len(active) < bucket.Requests {
		return false, time.Time{}
	}
	return true, active[0].Add(window)
}

func (rl *RateLimiter) logRateLimitCache(key, operation string, allowed bool, duration time.Duration, err error) {
	if rl == nil || !rl.debugLogCache.Load() || !mode.IsDebugEnabled() {
		return
	}
	attrs := []any{
		"operation", "allow_rate_limit_" + operation,
		"key", key,
		"hit", err == nil,
		"allowed", allowed,
		"duration_us", duration.Microseconds(),
	}
	if err != nil {
		attrs = append(attrs, "error", err.Error())
	}
	slog.Debug("cache", attrs...)
}

func (rl *RateLimiter) setDebugLogCache(enabled bool) {
	if rl != nil {
		rl.debugLogCache.Store(enabled)
	}
}

func (rl *RateLimiter) warnStorageFallback(backend string, err error) {
	rl.mu.Lock()
	shouldLog := !rl.storageWarningLogged
	rl.storageWarningLogged = true
	rl.mu.Unlock()
	if shouldLog {
		slog.Warn("persistent rate-limit backend unavailable; using process-local counters until restart", "backend", backend, "error", rateLimitStorageErrorKind(err))
	}
}

func rateLimitStorageErrorKind(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timeout"
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "connection") || strings.Contains(message, "closed") || strings.Contains(message, "busy") {
		return "unavailable"
	}
	return "storage_error"
}

func (rl *RateLimiter) allowConfiguredDatabase(database dbmetrics.Handle, globalLimit int, ip, class string, bucket config.RateLimitBucket, window time.Duration, now time.Time, debugLog func(string, []any, time.Duration, int64, error)) (bool, int, int, time.Time, string, error) {
	rl.dbRateMu.Lock()
	defer rl.dbRateMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	allowed := false
	limitType := "per_ip"
	remaining := 0
	reset := now.Add(window)
	limit := bucket.Requests
	started := time.Now()
	err := dbmetrics.Transaction(ctx, database, func(tx *dbmetrics.TransactionHandle) error {
		classKey := "v1:" + rl.rateLimitKey(ip, class)
		globalKey := "v1:" + rl.rateLimitKey(ip, "global")
		classCounter, err := loadRateCounter(tx, ctx, classKey, now, window)
		if err != nil {
			return err
		}
		globalCounter, err := loadRateCounter(tx, ctx, globalKey, now, time.Minute)
		if err != nil {
			return err
		}
		classTotal := classCounter.weighted(now, window)
		globalTotal := globalCounter.weighted(now, time.Minute)
		allowed = classTotal+1 <= float64(bucket.Requests) && globalTotal+1 <= float64(globalLimit)
		if globalTotal+1 > float64(globalLimit) {
			limitType, limit, reset = "global", globalLimit, globalCounter.resetTime(now, time.Minute, globalLimit)
		} else if classTotal+1 > float64(bucket.Requests) {
			reset = classCounter.resetTime(now, window, bucket.Requests)
		}
		classCounter.count++
		globalCounter.count++
		remaining = bucket.Requests - int(math.Ceil(classTotal+1))
		if err := saveRateCounter(tx, ctx, classKey, classCounter, now); err != nil {
			return err
		}
		return saveRateCounter(tx, ctx, globalKey, globalCounter, now)
	})
	if debugLog != nil {
		debugLog("rate_limit", nil, time.Since(started), 0, err)
	}
	if err != nil {
		return false, 0, 0, time.Time{}, "", err
	}
	if !allowed {
		return false, limit, 0, reset, limitType, nil
	}
	return true, bucket.Requests, remaining, now.Add(window), limitType, nil
}

type rateWindowCounter struct {
	count    int
	previous int
	start    int64
}

func loadRateCounter(tx *dbmetrics.TransactionHandle, ctx context.Context, key string, now time.Time, window time.Duration) (rateWindowCounter, error) {
	counter := rateWindowCounter{start: now.Unix()}
	err := tx.QueryRowContext(ctx, `SELECT count,prev_count,window_start FROM rate_limits WHERE key=?`, key).Scan(&counter.count, &counter.previous, &counter.start)
	if errors.Is(err, sql.ErrNoRows) {
		return counter, nil
	}
	if err != nil {
		return rateWindowCounter{}, err
	}
	return loadRateCounterValue(counter.count, counter.previous, counter.start, now, window)
}

func loadRateCounterValue(count, previous int, start int64, now time.Time, window time.Duration) (rateWindowCounter, error) {
	counter := rateWindowCounter{count: count, previous: previous, start: start}
	windowSeconds := int64(window / time.Second)
	if windowSeconds <= 0 {
		windowSeconds = 1
	}
	elapsed := now.Unix() - counter.start
	if elapsed >= windowSeconds {
		periods := elapsed / windowSeconds
		if periods == 1 {
			counter.previous = counter.count
		} else {
			counter.previous = 0
		}
		counter.count = 0
		counter.start += periods * windowSeconds
	}
	return counter, nil
}

func (c rateWindowCounter) weighted(now time.Time, window time.Duration) float64 {
	seconds := window.Seconds()
	if seconds <= 0 {
		return float64(c.count)
	}
	elapsed := float64(now.Unix() - c.start)
	if elapsed < 0 {
		elapsed = 0
	}
	if elapsed > seconds {
		elapsed = seconds
	}
	return float64(c.previous)*(1-elapsed/seconds) + float64(c.count)
}

func (c rateWindowCounter) resetTime(now time.Time, window time.Duration, limit int) time.Time {
	boundary := time.Unix(c.start, 0).Add(window)
	if c.count < limit && c.previous > 0 {
		elapsed := float64(now.Unix() - c.start)
		needed := 1 - (float64(limit-c.count) / float64(c.previous))
		if needed <= elapsed/window.Seconds() {
			return now.Add(time.Nanosecond)
		}
		if needed < 1 {
			return time.Unix(c.start, 0).Add(time.Duration(needed*window.Seconds()*float64(time.Second)) + time.Nanosecond)
		}
	}
	if c.count >= limit && c.count > 0 {
		boundary = boundary.Add(time.Duration((1 - float64(limit)/float64(c.count)) * window.Seconds() * float64(time.Second)))
	}
	return boundary.Add(time.Nanosecond)
}

func saveRateCounter(tx *dbmetrics.TransactionHandle, ctx context.Context, key string, counter rateWindowCounter, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO rate_limits (key,count,prev_count,window_start,updated_at) VALUES (?,?,?,?,?) ON CONFLICT(key) DO UPDATE SET count=excluded.count,prev_count=excluded.prev_count,window_start=excluded.window_start,updated_at=excluded.updated_at`, key, counter.count, counter.previous, counter.start, now.Unix())
	return err
}

func recentRateLimitTimes(times []time.Time, after time.Time) []time.Time {
	first := 0
	for first < len(times) && !times[first].After(after) {
		first++
	}
	return append([]time.Time(nil), times[first:]...)
}

func isHealthRateLimitPath(requestPath string) bool {
	return requestPath == "/server/healthz" || requestPath == "/healthz" || requestPath == "/api/healthz" || strings.HasSuffix(requestPath, "/server/healthz")
}

// recordRejection tracks a rate-limit rejection for ip and, once it crosses
// server.security.abuse_detection.request_flood.multiplier within
// requestFloodWindow, fires the "Request Flood" auto-block/auto-alert per
// AI.md PART 11 "Abuse Detection". Allowlisted IPs never reach here (the
// Middleware bypasses rate limiting for them entirely), so no allowlist
// check is needed on this path.
func (rl *RateLimiter) recordRejection(ip string) {
	if rl.cfg == nil {
		return
	}
	ad := rl.cfg.Server.Security.AbuseDetection
	multiplier := ad.RequestFlood.Multiplier
	if multiplier <= 0 {
		multiplier = 10
	}

	rl.mu.Lock()
	entry, ok := rl.limiters[ip]
	if !ok {
		// Should not normally happen (getLimiter always creates the entry
		// first), but guard defensively rather than panic.
		entry = &ipLimiter{limiter: rate.NewLimiter(rl.r, rl.b)}
		rl.limiters[ip] = entry
	}

	now := time.Now()
	if entry.windowStart.IsZero() || now.Sub(entry.windowStart) > requestFloodWindow {
		entry.windowStart = now
		entry.rejections = 0
		entry.floodTriggered = false
	}
	entry.rejections++

	trigger := !entry.floodTriggered && entry.rejections >= multiplier
	if trigger {
		entry.floodTriggered = true
	}
	rejections := entry.rejections
	rl.mu.Unlock()

	if trigger {
		rl.triggerRequestFlood(ip, rejections, multiplier)
	}
}

// triggerRequestFlood performs the "Request Flood" auto-actions (block IP,
// alert via email) per AI.md PART 11 "Abuse Detection". Both actions are
// individually gated by their own config toggle and never applied to an
// allowlisted IP (the allowlist bypasses auto IP blocking entirely).
func (rl *RateLimiter) triggerRequestFlood(ip string, rejections, multiplier int) {
	ad := rl.cfg.Server.Security.AbuseDetection
	details := fmt.Sprintf("%d rate-limit rejections within %s (threshold: %dx)", rejections, requestFloodWindow, multiplier)

	if ad.AutoBlockIP && rl.blockStore != nil {
		duration, err := time.ParseDuration(ad.RequestFlood.BlockDuration)
		if err != nil || duration <= 0 {
			duration = time.Hour
		}
		rl.blockStore.AddTemporary(ip, "request_flood", duration)
		log.Printf("security.ip_blocked: auto-blocked ip=%s reason=request_flood duration=%s offenses=%d", ip, duration, rejections)
	}

	if ad.AutoAlert {
		if err := notify.Send(rl.cfg, rl.configDir, "security_alert", abuseNotifyRecipient(rl.cfg), map[string]string{
			"event":   "Request flood detected",
			"ip":      ip,
			"details": details,
		}); err != nil {
			log.Printf("Warning: failed to send security_alert notification email: %v", err)
		}
	}
}

// abuseNotifyRecipient follows AI.md PART 12's abuse -> general -> admin
// recipient chain, with legacy config values retained as a migration fallback.
func abuseNotifyRecipient(cfg *config.ApplicationConfig) string {
	if cfg == nil {
		return ""
	}
	for _, candidate := range []string{
		cfg.Server.Contact.Abuse.Email,
		cfg.Server.Contact.General.Email,
		cfg.Server.Privacy.Contact.Abuse,
		cfg.Server.Privacy.Contact.General,
		cfg.Server.Contact.ResolveEmail("admin"),
		cfg.Web.Security.Admin,
	} {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}

// cleanupLoop removes stale limiters every 5 minutes.
func (rl *RateLimiter) cleanupLoop() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		rl.mu.Lock()
		for ip, entry := range rl.limiters {
			if time.Since(entry.lastSeen) > 10*time.Minute {
				delete(rl.limiters, ip)
			}
		}
		for ip, buckets := range rl.windows {
			for class, times := range buckets {
				window := time.Minute
				switch class {
				case "read":
					window = time.Duration(rl.read.Window) * time.Second
				case "write":
					window = time.Duration(rl.write.Window) * time.Second
				case "health":
					window = time.Duration(rl.health.Window) * time.Second
				case "strict":
					window = time.Duration(rl.strict.Window) * time.Second
				case "auth_failures":
					window = time.Duration(rl.authFailures.Window) * time.Second
				}
				buckets[class] = recentRateLimitTimes(times, time.Now().Add(-window))
				if len(buckets[class]) == 0 {
					delete(buckets, class)
				}
			}
			if len(buckets) == 0 {
				delete(rl.windows, ip)
			}
		}
		rl.mu.Unlock()
		rl.mu.Lock()
		database := rl.db
		rl.mu.Unlock()
		if database != nil {
			retention := time.Minute
			for _, seconds := range []int{rl.read.Window, rl.write.Window, rl.health.Window, rl.strict.Window, rl.authFailures.Window, 60} {
				if duration := time.Duration(seconds) * time.Second; duration > retention {
					retention = duration
				}
			}
			if err := cleanupRateLimitRows(database, time.Now().Add(-retention).Unix(), 500); err != nil {
				log.Printf("Warning: rate-limit stale-row cleanup failed (%s)", rateLimitStorageErrorKind(err))
			}
		}
	}
}

// Middleware returns an HTTP middleware that rate-limits by remote IP unless
// MiddlewareWithIdentity is used to provide a validated token identity.
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return rl.MiddlewareWithIdentity(next, nil)
}

// MiddlewareWithIdentity applies per-token buckets when identityResolver
// returns a validated, non-secret identity; otherwise it uses the client IP.
func (rl *RateLimiter) MiddlewareWithIdentity(next http.Handler, identityResolver func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/server/reports/") && !isReportRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		// Allowlisted IPs bypass rate limiting per AI.md PART 11 "IP Block
		// Management" allowlist-bypass table (monitoring/CI/load balancers).
		if IsAllowlisted(r.Context()) {
			next.ServeHTTP(w, r)
			return
		}

		ip := realIP(r)
		rateIdentity := ip
		var allowed bool
		limit, remaining := 0, 0
		var reset time.Time
		limitType := "per_ip"
		authLocked := false
		if locked, lockReset := rl.authFailureLocked(ip, time.Now()); locked {
			allowed, limit, remaining, reset, authLocked = false, rl.authFailures.Requests, 0, lockReset, true
		}
		if !authLocked && identityResolver != nil {
			if tokenIdentity := identityResolver(r); tokenIdentity != "" {
				rateIdentity = tokenIdentity
			}
		}
		if authLocked {
			// The failed-auth bucket is already at its threshold. Reject this
			// request without consuming another route-class attempt.
		} else if rl.windows != nil {
			var observeDB func(time.Duration)
			if timing := debugTimingFromContext(r.Context()); timing != nil {
				observeDB = timing.addDB
			}
			allowed, limit, remaining, reset, limitType = rl.allowConfiguredObserved(rateIdentity, r.Method, r.URL.Path, time.Now(), observeDB)
		} else {
			limiter := rl.getLimiter(rateIdentity)
			allowed = limiter.Allow()
			limit = int(rl.r * 60)
			remaining = int(limiter.Tokens())
			reset = time.Now().Add(time.Minute)
		}
		if rl.metrics != nil {
			rl.metrics.recordRateLimit(limitType, allowed)
		}
		if !allowed {
			rl.recordRejection(ip)
			resetUnix := reset.Unix()
			retryAfter := int(math.Ceil(time.Until(reset).Seconds()))
			if retryAfter < 1 {
				retryAfter = 1
			}
			w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
			w.Header().Set("X-RateLimit-Limit", fmt.Sprintf("%d", limit))
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprintf("%d", resetUnix))
			if isReportRequest(r) {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			lang := i18n.FromContext(r.Context())
			resp := ErrorResponse{
				OK:      false,
				Error:   "RATE_LIMITED",
				Message: i18n.TranslateText(lang, "errors.rate_limited"),
				Details: map[string]interface{}{},
			}
			if err := encodeJSON(w, resp); err != nil {
				log.Printf("RateLimiter.Middleware: encode failed: %v", err)
			}
			return
		}
		w.Header().Set("X-RateLimit-Limit", fmt.Sprintf("%d", limit))
		w.Header().Set("X-RateLimit-Remaining", fmt.Sprintf("%d", remaining))
		next.ServeHTTP(w, r)
	})
}

// realIP extracts the real client IP. It prefers the IP resolved by
// middleware.ClientIPFromXFF (walked back past trusted proxy hops per
// AI.md PART 12 "Trusted Proxies"); if the request context has no resolved
// value — meaning the request did not come through a recognized trusted
// proxy — it falls back to the raw TCP peer address (r.RemoteAddr), which
// IS the real client in that case. Proxy headers are never trusted
// directly here, since that would let any client spoof its IP and evade
// rate limiting.
func realIP(r *http.Request) string {
	if TorCircuitID(r) != "" {
		return TorClientIdentity(r)
	}
	if ip := middleware.GetClientIP(r.Context()); ip != "" {
		return ip
	}
	// Strip port from RemoteAddr, handling both IPv4 (1.2.3.4:5678) and
	// IPv6 bracket notation ([2001:db8::1]:1234)
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
