package scheduler

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/airports/src/common/diagnostics"
	"github.com/apimgr/airports/src/paths"
)

var queryObserver func(string, string, time.Time, error)

func SetQueryObserver(observer func(string, string, time.Time, error)) {
	queryObserver = observer
}

func observeQuery(operation, table string, started time.Time, err error) {
	if queryObserver != nil {
		queryObserver(operation, table, started, err)
	}
}

// Query timeout tiers per AI.md PART 10 "Query Timeouts" — this package has
// no request-scoped context to thread through (the scheduler runs on
// background ticks), so each query derives its own bounded context from
// context.Background() at the point of use, matching the AI.md
// "use parent context or create new" guidance.
const (
	simpleSelectTimeout = 5 * time.Second
	writeTimeout        = 10 * time.Second
	migrationTimeout    = 5 * time.Minute
)

// EnsureSchema creates the scheduler's persistent-state tables per AI.md
// PART 18 "Scheduler State (Persistent)" and applies idempotent schema
// updates without a migrations table.
func EnsureSchema(database Database) error {
	ctx, cancel := context.WithTimeout(context.Background(), migrationTimeout)
	defer cancel()

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS scheduler_tasks (
			id          TEXT PRIMARY KEY,
			name        TEXT NOT NULL,
			schedule    TEXT NOT NULL,
			last_run    INTEGER,
			last_status TEXT NOT NULL DEFAULT '',
			last_error  TEXT NOT NULL DEFAULT '',
			next_run    INTEGER,
			run_count   INTEGER NOT NULL DEFAULT 0,
			fail_count  INTEGER NOT NULL DEFAULT 0,
			enabled     INTEGER NOT NULL DEFAULT 1,
			locked_by   TEXT,
			locked_at   INTEGER
		)`,
		`CREATE TABLE IF NOT EXISTS scheduler_history (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id     TEXT NOT NULL,
			started_at  INTEGER NOT NULL,
			finished_at INTEGER,
			status      TEXT NOT NULL,
			error       TEXT,
			duration_ms INTEGER
		)`,
	}
	for _, stmt := range stmts {
		started := time.Now()
		result, err := database.ExecContext(ctx, stmt)
		logExecQuery(stmt, nil, started, result, err)
		if err != nil {
			return fmt.Errorf("scheduler: ensure schema: %w", err)
		}
	}
	for table, renames := range map[string][][2]string{
		"scheduler_tasks":   {{"task_id", "id"}, {"task_name", "name"}},
		"scheduler_history": {{"ran_at", "started_at"}},
	} {
		columns, err := schedulerTableColumns(ctx, database, table)
		if err != nil {
			return err
		}
		for _, rename := range renames {
			if columns[rename[0]] && !columns[rename[1]] {
				stmt := `ALTER TABLE ` + table + ` RENAME COLUMN ` + rename[0] + ` TO ` + rename[1]
				if _, err := database.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("scheduler: rename %s.%s to %s: %w", table, rename[0], rename[1], err)
				}
				delete(columns, rename[0])
				columns[rename[1]] = true
			}
		}
		for _, column := range []struct{ name, definition string }{
			{"id", "id TEXT"},
			{"name", "name TEXT NOT NULL DEFAULT ''"},
			{"started_at", "started_at INTEGER NOT NULL DEFAULT 0"},
			{"finished_at", "finished_at INTEGER"},
			{"locked_by", "locked_by TEXT"},
			{"locked_at", "locked_at INTEGER"},
		} {
			if columns[column.name] {
				continue
			}
			if table == "scheduler_tasks" && column.name != "id" && column.name != "name" && column.name != "locked_by" && column.name != "locked_at" {
				continue
			}
			if table == "scheduler_history" && column.name != "started_at" && column.name != "finished_at" {
				continue
			}
			stmt := `ALTER TABLE ` + table + ` ADD COLUMN ` + column.definition
			if _, err := database.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("scheduler: add %s.%s: %w", table, column.name, err)
			}
		}
	}
	for _, stmt := range []string{
		`UPDATE scheduler_history SET started_at = CAST(strftime('%s', started_at) AS INTEGER) WHERE typeof(started_at) = 'text' AND instr(started_at, '-') > 0`,
		`UPDATE scheduler_history SET finished_at = started_at + COALESCE(duration_ms, 0) / 1000 WHERE finished_at IS NULL AND duration_ms IS NOT NULL`,
		`UPDATE scheduler_tasks SET last_run = CAST(strftime('%s', last_run) AS INTEGER) WHERE last_run IS NOT NULL AND instr(last_run, '-') > 0`,
		`UPDATE scheduler_tasks SET next_run = CAST(strftime('%s', next_run) AS INTEGER) WHERE next_run IS NOT NULL AND instr(next_run, '-') > 0`,
		`CREATE INDEX IF NOT EXISTS idx_scheduler_history_task ON scheduler_history(task_id)`,
		`CREATE INDEX IF NOT EXISTS idx_scheduler_history_started ON scheduler_history(started_at)`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func schedulerTableColumns(ctx context.Context, database Database, table string) (map[string]bool, error) {
	rows, err := database.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primary int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primary); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return columns, rows.Close()
}

// upsertTaskDefault inserts a task's row on first sight, leaving the
// persisted `enabled` flag untouched on subsequent starts so CLI-driven
// enable/disable survives restarts.
func upsertTaskDefault(database Database, id, name, schedule string, enabledDefault bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()

	started := time.Now()
	query := `INSERT INTO scheduler_tasks (id, name, schedule, enabled, last_status) VALUES (?, ?, ?, ?, 'skipped')
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, schedule = excluded.schedule`
	args := []any{id, name, schedule, boolToInt(enabledDefault)}
	result, err := database.ExecContext(ctx, query, args...)
	logExecQuery(query, args, started, result, err)
	observeQuery("insert", "scheduler_tasks", started, err)
	return err
}

func loadTaskState(database Database, id string) (TaskState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), simpleSelectTimeout)
	defer cancel()

	started := time.Now()
	query := `SELECT id, name, schedule, last_run, last_status, last_error,
	        next_run, run_count, fail_count, enabled, locked_by, locked_at
		 FROM scheduler_tasks WHERE id = ?`
	row := database.QueryRowContext(ctx, query, id)
	state, err := scanTaskState(row)
	rows := int64(0)
	if err == nil {
		rows = 1
	}
	diagnostics.LogQuery(query, 1, started, rows, err)
	observeQuery("select", "scheduler_tasks", started, err)
	return state, err
}

func listTaskStates(database Database) ([]TaskState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), simpleSelectTimeout)
	defer cancel()

	started := time.Now()
	query := `SELECT id, name, schedule, last_run, last_status, last_error,
	        next_run, run_count, fail_count, enabled, locked_by, locked_at
		 FROM scheduler_tasks ORDER BY id`
	rows, err := database.QueryContext(ctx, query)
	if err != nil {
		diagnostics.LogQuery(query, 0, started, 0, err)
		observeQuery("select", "scheduler_tasks", started, err)
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []TaskState
	for rows.Next() {
		st, err := scanTaskState(rows)
		if err != nil {
			diagnostics.LogQuery(query, 0, started, int64(len(out)), err)
			observeQuery("select", "scheduler_tasks", started, err)
			return nil, err
		}
		out = append(out, st)
	}
	err = rows.Err()
	diagnostics.LogQuery(query, 0, started, int64(len(out)), err)
	observeQuery("select", "scheduler_tasks", started, err)
	return out, err
}

// rowScanner abstracts *sql.Row and *sql.Rows so scanTaskState works for both.
type rowScanner interface {
	Scan(dest ...interface{}) error
}

func scanTaskState(row rowScanner) (TaskState, error) {
	var (
		st         TaskState
		lastRun    sql.NullInt64
		nextRun    sql.NullInt64
		enabledInt int
		lastStatus sql.NullString
		lastError  string
		lockedBy   sql.NullString
		lockedAt   sql.NullInt64
	)
	if err := row.Scan(&st.ID, &st.Name, &st.Schedule, &lastRun, &lastStatus, &lastError,
		&nextRun, &st.RunCount, &st.FailCount, &enabledInt, &lockedBy, &lockedAt); err != nil {
		return TaskState{}, err
	}
	if lastStatus.Valid {
		st.LastStatus = lastStatus.String
		st.lastStatusValid = true
	}
	st.LastError = lastError
	st.Enabled = enabledInt != 0
	if lockedBy.Valid {
		st.LockedBy = lockedBy.String
	}
	if lockedAt.Valid {
		st.LockedAt = time.Unix(lockedAt.Int64, 0).UTC()
	}
	if lastRun.Valid {
		st.LastRun = time.Unix(lastRun.Int64, 0).UTC()
	}
	if nextRun.Valid {
		st.NextRun = time.Unix(nextRun.Int64, 0).UTC()
	}
	return st, nil
}

func updateNextRun(database Database, id string, next time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()

	started := time.Now()
	query := `UPDATE scheduler_tasks SET next_run = ? WHERE id = ?`
	args := []any{next.Unix(), id}
	result, err := database.ExecContext(ctx, query, args...)
	logExecQuery(query, args, started, result, err)
	observeQuery("update", "scheduler_tasks", started, err)
	return err
}

func renewTaskLock(database Database, id, owner string, now time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	started := time.Now()
	query := `UPDATE scheduler_tasks SET locked_at = ? WHERE id = ? AND locked_by = ?`
	args := []any{now.Unix(), id, owner}
	result, err := database.ExecContext(ctx, query, args...)
	logExecQuery(query, args, started, result, err)
	observeQuery("update", "scheduler_tasks", started, err)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

// recordRun performs three related writes (task-row update, history insert,
// history trim) — bounded by a single write-tier context shared across all
// three, per AI.md PART 10's INSERT/UPDATE/DELETE timeout tier.
func recordRun(database Database, id, owner, status, errMsg string, ranAt time.Time, next time.Time, durationMS int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	run := func(tx *sql.Tx, mapQuery func(string) string) error {
		started := time.Now()
		query := `UPDATE scheduler_tasks
			 SET last_run = ?, last_status = ?, last_error = CASE WHEN ? = 'interrupted' THEN last_error ELSE ? END, next_run = ?, locked_by = NULL, locked_at = NULL,
			     run_count = run_count + CASE WHEN ? = 'success' THEN 1 ELSE 0 END,
			     fail_count = fail_count + CASE WHEN ? = 'failed' THEN 1 ELSE 0 END
			 WHERE id = ? AND locked_by = ?`
		args := []any{ranAt.Unix(), status, status, errMsg, next.Unix(), status, status, id, owner}
		result, err := tx.ExecContext(ctx, mapQuery(query), args...)
		logExecQuery(query, args, started, result, err)
		observeQuery("update", "scheduler_tasks", started, err)
		if err != nil {
			return err
		}
		if affected, rowsErr := result.RowsAffected(); rowsErr != nil {
			return rowsErr
		} else if affected != 1 {
			return fmt.Errorf("scheduler: task %q lock is no longer owned by this run", id)
		}
		started = time.Now()
		query = `INSERT INTO scheduler_history (task_id, started_at, finished_at, status, duration_ms, error) VALUES (?, ?, ?, ?, ?, ?)`
		args = []any{id, ranAt.Unix(), ranAt.Add(time.Duration(durationMS) * time.Millisecond).Unix(), status, durationMS, errMsg}
		result, err = tx.ExecContext(ctx, mapQuery(query), args...)
		logExecQuery(query, args, started, result, err)
		observeQuery("insert", "scheduler_history", started, err)
		if err != nil {
			return err
		}
		started = time.Now()
		query = `DELETE FROM scheduler_history WHERE task_id = ? AND id NOT IN (
			SELECT id FROM scheduler_history WHERE task_id = ? ORDER BY started_at DESC LIMIT 100
		)`
		args = []any{id, id}
		result, err = tx.ExecContext(ctx, mapQuery(query), args...)
		logExecQuery(query, args, started, result, err)
		observeQuery("delete", "scheduler_history", started, err)
		return err
	}
	if writer, ok := database.(interface {
		WriteMapped(context.Context, func(*sql.Tx, func(string) string) error) error
	}); ok {
		return writer.WriteMapped(ctx, run)
	}
	transactional, ok := database.(interface {
		BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	})
	if !ok {
		return fmt.Errorf("scheduler: database does not support transactions")
	}
	tx, err := transactional.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := run(tx, func(query string) string { return query }); err != nil {
		return err
	}
	return tx.Commit()
}

// acquireTaskLock atomically claims a task unless another run holds a live
// lease. Stale locks are taken over and their previous running status is
// recorded as interrupted without changing failure counters.
func acquireTaskLock(database Database, id, owner string, now time.Time, lease time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	acquired := false
	run := func(tx *sql.Tx, mapQuery func(string) string) error {
		started := time.Now()
		query := `UPDATE scheduler_tasks
			 SET last_status = CASE WHEN locked_by IS NOT NULL OR last_status = 'running' THEN 'interrupted' ELSE last_status END,
			     locked_by = ?, locked_at = ?
			 WHERE id = ? AND (locked_by IS NULL OR locked_at IS NULL OR locked_at < ? - ?)`
		args := []any{owner, now.Unix(), id, now.Unix(), int64(lease.Seconds())}
		result, err := tx.ExecContext(ctx, mapQuery(query), args...)
		logExecQuery(query, args, started, result, err)
		observeQuery("update", "scheduler_tasks", started, err)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil || affected != 1 {
			return err
		}
		started = time.Now()
		query = `UPDATE scheduler_tasks SET last_status = 'running' WHERE id = ? AND locked_by = ?`
		args = []any{id, owner}
		result, err = tx.ExecContext(ctx, mapQuery(query), args...)
		logExecQuery(query, args, started, result, err)
		observeQuery("update", "scheduler_tasks", started, err)
		if err != nil {
			return err
		}
		affected, err = result.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("scheduler: lock claim for task %q changed before status update", id)
		}
		acquired = true
		return nil
	}
	if writer, ok := database.(interface {
		WriteMapped(context.Context, func(*sql.Tx, func(string) string) error) error
	}); ok {
		err := writer.WriteMapped(ctx, run)
		return acquired, err
	}
	transactional, ok := database.(interface {
		BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	})
	if !ok {
		return false, fmt.Errorf("scheduler: database does not support transactions")
	}
	tx, err := transactional.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := run(tx, func(query string) string { return query }); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return acquired, nil
}

func markTaskInterrupted(database Database, id, owner string, next time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	started := time.Now()
	query := `UPDATE scheduler_tasks
		 SET last_status = 'interrupted', next_run = ?, locked_by = NULL, locked_at = NULL
		 WHERE id = ? AND (locked_by IS NULL OR locked_by = ?)`
	args := []any{next.Unix(), id, owner}
	result, err := database.ExecContext(ctx, query, args...)
	logExecQuery(query, args, started, result, err)
	observeQuery("update", "scheduler_tasks", started, err)
	return err
}

func recoverTaskState(database Database, id, owner string, now time.Time, lease time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	state, err := loadTaskState(database, id)
	if err != nil {
		return err
	}
	if !state.lastStatusValid || state.LastStatus == "success" || state.LastStatus == "failed" || state.LastStatus == "skipped" {
		return nil
	}
	if state.LockedBy != "" && state.LockedBy != owner && !state.LockedAt.IsZero() && now.Sub(state.LockedAt) < lease {
		if strings.HasPrefix(state.LockedBy, "cli:") {
			pid, parseErr := strconv.Atoi(strings.TrimPrefix(state.LockedBy, "cli:"))
			if parseErr == nil && paths.IsProcessRunning(pid) {
				return nil
			}
		} else {
			return nil
		}
	}
	started := time.Now()
	query := `UPDATE scheduler_tasks
		 SET last_status = 'interrupted', next_run = ?, locked_by = NULL, locked_at = NULL
		 WHERE id = ? AND last_status = ?`
	args := []any{now.Unix(), id, state.LastStatus}
	if state.LockedBy == "" {
		query += ` AND locked_by IS NULL`
	} else if state.LockedAt.IsZero() {
		query += ` AND locked_by = ? AND locked_at IS NULL`
		args = append(args, state.LockedBy)
	} else {
		query += ` AND locked_by = ? AND locked_at = ?`
		args = append(args, state.LockedBy, state.LockedAt.Unix())
	}
	result, err := database.ExecContext(ctx, query, args...)
	logExecQuery(query, args, started, result, err)
	observeQuery("update", "scheduler_tasks", started, err)
	return err
}

func setEnabled(database Database, id string, enabled bool) (sql.Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()

	started := time.Now()
	query := `UPDATE scheduler_tasks SET enabled = ? WHERE id = ?`
	args := []any{boolToInt(enabled), id}
	result, err := database.ExecContext(ctx, query, args...)
	logExecQuery(query, args, started, result, err)
	observeQuery("update", "scheduler_tasks", started, err)
	return result, err
}

func listHistory(database Database, id string, limit int) ([]HistoryEntry, error) {
	if limit <= 0 {
		limit = 20
	}
	ctx, cancel := context.WithTimeout(context.Background(), simpleSelectTimeout)
	defer cancel()

	started := time.Now()
	query := `SELECT started_at, status, duration_ms, error FROM scheduler_history
		 WHERE task_id = ? ORDER BY started_at DESC LIMIT ?`
	args := []any{id, limit}
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		diagnostics.LogQuery(query, len(args), started, 0, err)
		observeQuery("select", "scheduler_history", started, err)
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []HistoryEntry
	for rows.Next() {
		var (
			h      HistoryEntry
			ranAt  int64
			errMsg string
		)
		if err := rows.Scan(&ranAt, &h.Status, &h.DurationMS, &errMsg); err != nil {
			diagnostics.LogQuery(query, len(args), started, int64(len(out)), err)
			observeQuery("select", "scheduler_history", started, err)
			return nil, err
		}
		h.Error = errMsg
		h.RanAt = time.Unix(ranAt, 0).UTC()
		out = append(out, h)
	}
	err = rows.Err()
	diagnostics.LogQuery(query, len(args), started, int64(len(out)), err)
	observeQuery("select", "scheduler_history", started, err)
	return out, err
}

func logExecQuery(query string, args []any, started time.Time, result sql.Result, err error) {
	rows := int64(0)
	if result != nil {
		if affected, resultErr := result.RowsAffected(); resultErr == nil {
			rows = affected
		}
	}
	diagnostics.LogQuery(query, len(args), started, rows, err)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
