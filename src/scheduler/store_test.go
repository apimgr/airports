package scheduler

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestEnsureSchemaUsesCanonicalSchedulerColumns(t *testing.T) {
	db := testDB(t)
	for table, want := range map[string][]string{
		"scheduler_tasks":   {"id", "name", "schedule", "last_run", "next_run", "locked_by", "locked_at"},
		"scheduler_history": {"task_id", "started_at", "finished_at", "status", "duration_ms", "error"},
	} {
		rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			t.Fatalf("read %s schema: %v", table, err)
		}
		columns := map[string]bool{}
		for rows.Next() {
			var cid, notNull, primary int
			var name, kind string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primary); err != nil {
				_ = rows.Close()
				t.Fatalf("scan %s schema: %v", table, err)
			}
			columns[name] = true
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("close %s schema rows: %v", table, err)
		}
		for _, name := range want {
			if !columns[name] {
				t.Errorf("%s is missing canonical column %q", table, name)
			}
		}
	}
	for table, legacy := range map[string][]string{
		"scheduler_tasks":   {"task_id", "task_name"},
		"scheduler_history": {"ran_at"},
	} {
		rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			t.Fatalf("read %s schema: %v", table, err)
		}
		columns := map[string]bool{}
		for rows.Next() {
			var cid, notNull, primary int
			var name, kind string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primary); err != nil {
				_ = rows.Close()
				t.Fatalf("scan %s schema: %v", table, err)
			}
			columns[name] = true
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("close %s schema rows: %v", table, err)
		}
		for _, name := range legacy {
			if columns[name] {
				t.Errorf("%s unexpectedly creates legacy column %q", table, name)
			}
		}
	}
}

func TestEnsureSchemaPreservesExistingSchedulerState(t *testing.T) {
	db, err := sql.Open("sqlite", "file:scheduler_legacy_state?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE scheduler_tasks (task_id TEXT PRIMARY KEY, task_name TEXT NOT NULL, schedule TEXT NOT NULL, last_run TEXT, last_status TEXT, last_error TEXT, next_run TEXT, run_count INTEGER NOT NULL DEFAULT 0, fail_count INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 1)`,
		`INSERT INTO scheduler_tasks (task_id, task_name, schedule, last_run, last_status, last_error, next_run, run_count, fail_count, enabled) VALUES ('legacy-task', 'Legacy task', '@daily', '2026-11-20T02:00:00Z', 'success', '', '2026-11-21T02:00:00Z', 4, 1, 0)`,
		`CREATE TABLE scheduler_history (id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL, ran_at TEXT NOT NULL, status TEXT NOT NULL, duration_ms INTEGER NOT NULL, error TEXT NOT NULL DEFAULT '')`,
		`INSERT INTO scheduler_history (task_id, ran_at, status, duration_ms, error) VALUES ('legacy-task', '2026-11-20T02:00:00Z', 'success', 1200, '')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("prepare legacy scheduler state: %v", err)
		}
	}
	if err := EnsureSchema(db); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	state, err := loadTaskState(db, "legacy-task")
	if err != nil {
		t.Fatalf("load migrated task state: %v", err)
	}
	if state.Name != "Legacy task" || state.RunCount != 4 || state.FailCount != 1 || state.Enabled {
		t.Errorf("task state was not preserved: %+v", state)
	}
	if state.LastRun.Unix() != 1795140000 || state.NextRun.Unix() != 1795226400 {
		t.Errorf("task timestamps were not converted to Unix seconds: last=%v next=%v", state.LastRun, state.NextRun)
	}
	for table, legacy := range map[string][]string{
		"scheduler_tasks":   {"task_id", "task_name"},
		"scheduler_history": {"ran_at"},
	} {
		columns, err := schedulerTableColumns(context.Background(), db, table)
		if err != nil {
			t.Fatalf("read migrated %s schema: %v", table, err)
		}
		for _, name := range legacy {
			if columns[name] {
				t.Errorf("migrated %s still has legacy column %q", table, name)
			}
		}
	}
	history, err := listHistory(db, "legacy-task", 10)
	if err != nil {
		t.Fatalf("list migrated history: %v", err)
	}
	if len(history) != 1 || history[0].RanAt.Unix() != 1795140000 || history[0].DurationMS != 1200 {
		t.Errorf("history was not preserved: %+v", history)
	}
	var finishedAt int64
	if err := db.QueryRow(`SELECT finished_at FROM scheduler_history WHERE task_id = ?`, "legacy-task").Scan(&finishedAt); err != nil {
		t.Fatalf("read migrated history finish time: %v", err)
	}
	if finishedAt != 1795140001 {
		t.Errorf("finished_at = %d, want %d", finishedAt, 1795140001)
	}
}

// TestQueryTimeoutTiers guards the store.go timeout constants against drift
// from the AI.md PART 10 "Query Timeouts" table: Simple SELECT 5s,
// INSERT/UPDATE/DELETE 10s, Migrations 5m.
func TestQueryTimeoutTiers(t *testing.T) {
	if simpleSelectTimeout != 5*time.Second {
		t.Errorf("simpleSelectTimeout = %v, want 5s per AI.md PART 10", simpleSelectTimeout)
	}
	if writeTimeout != 10*time.Second {
		t.Errorf("writeTimeout = %v, want 10s per AI.md PART 10", writeTimeout)
	}
	if migrationTimeout != 5*time.Minute {
		t.Errorf("migrationTimeout = %v, want 5m per AI.md PART 10", migrationTimeout)
	}
}

// TestStoreFunctions_RespectContextTimeouts exercises every store.go
// function end-to-end to confirm the *Context query variants introduced for
// AI.md PART 10 compliance still behave correctly under normal operation
// (no regression from adding bounded contexts).
func TestStoreFunctions_RespectContextTimeouts(t *testing.T) {
	db := testDB(t)

	if err := upsertTaskDefault(db, "t1", "Task One", "@every 1h", true); err != nil {
		t.Fatalf("upsertTaskDefault: %v", err)
	}

	st, err := loadTaskState(db, "t1")
	if err != nil {
		t.Fatalf("loadTaskState: %v", err)
	}
	if st.ID != "t1" || st.Name != "Task One" {
		t.Fatalf("loadTaskState returned unexpected state: %+v", st)
	}

	if err := updateNextRun(db, "t1", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("updateNextRun: %v", err)
	}

	acquired, err := acquireTaskLock(db, "t1", "node:test", time.Now(), 10*time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquireTaskLock() = %t, %v; want lock acquired", acquired, err)
	}
	if err := recordRun(db, "t1", "node:test", "success", "", time.Now(), time.Now().Add(time.Hour), 42); err != nil {
		t.Fatalf("recordRun: %v", err)
	}
	state, err := loadTaskState(db, "t1")
	if err != nil || state.LockedBy != "" || !state.LockedAt.IsZero() {
		t.Fatalf("task lock after recordRun = %q at %v, %v; want released", state.LockedBy, state.LockedAt, err)
	}

	states, err := listTaskStates(db)
	if err != nil {
		t.Fatalf("listTaskStates: %v", err)
	}
	if len(states) != 1 {
		t.Fatalf("listTaskStates returned %d states, want 1", len(states))
	}

	if _, err := setEnabled(db, "t1", false); err != nil {
		t.Fatalf("setEnabled: %v", err)
	}

	history, err := listHistory(db, "t1", 10)
	if err != nil {
		t.Fatalf("listHistory: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("listHistory returned %d entries, want 1", len(history))
	}
}

func TestTaskLockExcludesLiveRunsAndReclaimsExpiredLease(t *testing.T) {
	db := testDB(t)
	if err := upsertTaskDefault(db, "locked", "Locked", "@daily", true); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC().Truncate(time.Second)
	lease := 10 * time.Minute
	if acquired, err := acquireTaskLock(db, "locked", "node:first", started, lease); err != nil || !acquired {
		t.Fatalf("first acquire = %t, %v; want acquired", acquired, err)
	}
	if acquired, err := acquireTaskLock(db, "locked", "node:second", started.Add(lease/2), lease); err != nil || acquired {
		t.Fatalf("live-lock acquire = %t, %v; want not acquired", acquired, err)
	}
	if acquired, err := acquireTaskLock(db, "locked", "node:second", started.Add(lease+time.Second), lease); err != nil || !acquired {
		t.Fatalf("expired-lock acquire = %t, %v; want acquired", acquired, err)
	}
	state, err := loadTaskState(db, "locked")
	if err != nil {
		t.Fatal(err)
	}
	if state.LockedBy != "node:second" || state.LastStatus != "running" || state.FailCount != 0 {
		t.Fatalf("reclaimed task state = %+v; want second owner, running, and no failure", state)
	}
}

func TestAcquireTaskLockRollsBackPartialClaim(t *testing.T) {
	db := testDB(t)
	if err := upsertTaskDefault(db, "rollback", "Rollback", "@daily", true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_running_status BEFORE UPDATE OF last_status ON scheduler_tasks
		WHEN NEW.last_status = 'running' BEGIN SELECT RAISE(ABORT, 'test status failure'); END`); err != nil {
		t.Fatal(err)
	}
	if acquired, err := acquireTaskLock(db, "rollback", "node:test", time.Now(), time.Hour); err == nil || acquired {
		t.Fatalf("failed status transition acquire = %t, %v; want rolled-back error", acquired, err)
	}
	state, err := loadTaskState(db, "rollback")
	if err != nil {
		t.Fatal(err)
	}
	if state.LockedBy != "" || state.LastStatus != "skipped" {
		t.Fatalf("partial lock claim was retained: %+v", state)
	}
}

func TestMarkTaskInterruptedReleasesOwnedLockWithoutFailure(t *testing.T) {
	db := testDB(t)
	if err := upsertTaskDefault(db, "interrupted", "Interrupted", "@daily", true); err != nil {
		t.Fatal(err)
	}
	if acquired, err := acquireTaskLock(db, "interrupted", "node:test", time.Now(), time.Hour); err != nil || !acquired {
		t.Fatalf("acquireTaskLock() = %t, %v; want acquired", acquired, err)
	}
	if _, err := db.Exec(`UPDATE scheduler_tasks SET last_error = 'previous error', fail_count = 3 WHERE id = 'interrupted'`); err != nil {
		t.Fatal(err)
	}
	next := time.Now().Add(-time.Second)
	if err := markTaskInterrupted(db, "interrupted", "node:test", next); err != nil {
		t.Fatalf("markTaskInterrupted: %v", err)
	}
	state, err := loadTaskState(db, "interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if state.LastStatus != "interrupted" || state.LastError != "previous error" || state.FailCount != 3 || state.LockedBy != "" || !state.LockedAt.IsZero() {
		t.Fatalf("interrupted task state = %+v; want released lock and unchanged failure data", state)
	}
	if state.NextRun.Before(next.Add(-time.Second)) {
		t.Fatalf("interrupted next_run = %v, want immediate retry at %v", state.NextRun, next)
	}
}

func TestRecoverTaskStateRespectsLiveAndDeadCLIProcesses(t *testing.T) {
	db := testDB(t)
	if err := upsertTaskDefault(db, "cli-lock", "CLI Lock", "@daily", true); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC().Truncate(time.Second)
	if _, err := db.Exec(`UPDATE scheduler_tasks SET last_status = 'running', locked_by = ?, locked_at = ? WHERE id = ?`, fmt.Sprintf("cli:%d", os.Getpid()), started.Unix(), "cli-lock"); err != nil {
		t.Fatal(err)
	}
	if err := recoverTaskState(db, "cli-lock", "node:server", started.Add(time.Minute), time.Hour); err != nil {
		t.Fatal(err)
	}
	state, err := loadTaskState(db, "cli-lock")
	if err != nil {
		t.Fatal(err)
	}
	if state.LastStatus != "running" || state.LockedBy != fmt.Sprintf("cli:%d", os.Getpid()) {
		t.Fatalf("live CLI task was recovered: %+v", state)
	}
	if _, err := db.Exec(`UPDATE scheduler_tasks SET locked_by = 'cli:999999', locked_at = ? WHERE id = ?`, started.Unix(), "cli-lock"); err != nil {
		t.Fatal(err)
	}
	if err := recoverTaskState(db, "cli-lock", "node:server", started.Add(time.Minute), time.Hour); err != nil {
		t.Fatal(err)
	}
	state, err = loadTaskState(db, "cli-lock")
	if err != nil {
		t.Fatal(err)
	}
	if state.LastStatus != "interrupted" || state.LockedBy != "" {
		t.Fatalf("dead CLI task state = %+v; want interrupted with its lock cleared", state)
	}
}
