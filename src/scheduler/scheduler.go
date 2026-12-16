// Package scheduler implements the always-running, database-backed task
// scheduler described in AI.md PART 18 "Scheduler" — persistent state in
// server.db, automatic catch-up of missed tasks after downtime, retry with
// exponential backoff, and graceful shutdown. External schedulers (cron,
// systemd timers, Task Scheduler, launchd, Kubernetes CronJob) are never
// used; Go's time.Ticker drives the in-process schedule loop.
package scheduler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Database is the SQL surface required by scheduler persistence.
type Database interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// TaskState is a scheduled task's persisted status, matching the
// server.db "Scheduler State (Persistent)" column table in AI.md PART 18.
type TaskState struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Schedule        string    `json:"schedule"`
	Enabled         bool      `json:"enabled"`
	LastRun         time.Time `json:"last_run,omitempty"`
	LastStatus      string    `json:"last_status,omitempty"`
	LastError       string    `json:"last_error,omitempty"`
	NextRun         time.Time `json:"next_run,omitempty"`
	RunCount        int       `json:"run_count"`
	FailCount       int       `json:"fail_count"`
	LockedBy        string    `json:"locked_by,omitempty"`
	LockedAt        time.Time `json:"locked_at,omitempty"`
	lastStatusValid bool
}

// HistoryEntry is one row of a task's execution history.
type HistoryEntry struct {
	RanAt      time.Time `json:"ran_at"`
	Status     string    `json:"status"`
	DurationMS int64     `json:"duration_ms"`
	Error      string    `json:"error,omitempty"`
}

// task is the in-process registration backing a TaskState row.
type task struct {
	id, name, schedule string
	handler            func() error
	contextHandler     func(context.Context) error
	parsedSchedule     *taskSchedule
	location           *time.Location
	enabled            bool
	nextRun            time.Time
	running            bool
	runCancel          context.CancelFunc

	retryOnFail bool
	retryDelay  time.Duration
	timeout     time.Duration

	mu            sync.Mutex
	retryAttempts int
	retryTimer    *time.Timer
	retryPending  bool
	retryRunning  bool
}

// maxRetries and the exponential backoff multiplier per AI.md PART 18
// "Retry Policy" (max_retries=3, backoff=exponential: 5m, 10m, 20m).
const maxRetries = 3

// Scheduler is the always-running, database-backed task scheduler.
type Scheduler struct {
	db           Database
	location     *time.Location
	tickInterval time.Duration
	started      bool
	stopped      bool
	stopCh       chan struct{}
	loopDone     chan struct{}

	catchUpWindow time.Duration
	metrics       *PrometheusMetrics
	logger        func(level, format string, args ...any)
	loggerMu      sync.RWMutex
	nodeID        string

	tasksMu sync.RWMutex
	tasks   map[string]*task
	order   []string

	// retryWG tracks retry goroutines scheduled via time.AfterFunc in
	// execute() so Stop() can wait for any already-fired retry to finish
	// instead of returning while one is still in flight.
	retryWG sync.WaitGroup
	runWG   sync.WaitGroup
}

// New creates a Scheduler backed by db (server.db) using the standard
// 5-field cron format (minute hour dom month dow). catchUpWindow controls
// how far in the past a missed next_run may be and still be caught up on
// startup (AI.md PART 18 default: 1h). Schedules evaluate in time.Local;
// use NewWithLocation to honor an explicit server.scheduler.timezone.
func NewScheduler(db Database, catchUpWindow time.Duration) *Scheduler {
	return NewSchedulerWithLocation(db, catchUpWindow, time.Local)
}

// NewWithLocation is New but evaluates cron schedules in loc (AI.md PART 18
// "timezone" config field) instead of time.Local. A nil loc falls back to
// time.Local.
func NewSchedulerWithLocation(db Database, catchUpWindow time.Duration, loc *time.Location) *Scheduler {
	if catchUpWindow <= 0 {
		catchUpWindow = time.Hour
	}
	if loc == nil {
		loc = time.Local
	}
	nodeID := newNodeID()
	return &Scheduler{
		db:            db,
		location:      loc,
		tickInterval:  100 * time.Millisecond,
		catchUpWindow: catchUpWindow,
		metrics:       NewPrometheusMetrics(),
		logger:        func(_ string, format string, args ...any) { log.Printf(format, args...) },
		nodeID:        nodeID,
		tasks:         make(map[string]*task),
	}
}

// SetLogger installs the scheduler activity sink. The application configures
// this to write task events to log files without forwarding them to console.
func (s *Scheduler) SetLogger(logger func(level, format string, args ...any)) {
	if logger == nil {
		logger = func(_ string, format string, args ...any) { log.Printf(format, args...) }
	}
	s.loggerMu.Lock()
	s.logger = logger
	s.loggerMu.Unlock()
}

// SetNodeID overrides the persisted lock owner before a scheduler begins
// executing tasks. The CLI uses a cli:{pid} owner so operator runs share the
// same lock protocol as the server.
func (s *Scheduler) SetNodeID(id string) {
	if s == nil || id == "" {
		return
	}
	s.tasksMu.Lock()
	if !s.started {
		s.nodeID = id
	}
	s.tasksMu.Unlock()
}

func (s *Scheduler) logf(level, format string, args ...any) {
	s.loggerMu.RLock()
	logger := s.logger
	s.loggerMu.RUnlock()
	if logger != nil {
		logger(level, format, args...)
	}
}

// RegisteredTaskIDs returns task IDs in registration order.
func (s *Scheduler) RegisteredTaskIDs() []string {
	s.tasksMu.RLock()
	defer s.tasksMu.RUnlock()
	return append([]string(nil), s.order...)
}

// RegisterTask registers a named, persisted task. schedule is a five-field
// cron expression or a supported descriptor (e.g. "@every 15m"). The
// persisted `enabled` flag (loaded from server.db, defaulting to
// enabledDefault on first sight) governs whether the task is armed —
// operator-driven Enable/Disable calls survive restarts.
func (s *Scheduler) RegisterTask(id, name, schedule string, enabledDefault, retryOnFail bool, retryDelay time.Duration, handler func() error, timeout ...time.Duration) error {
	return s.registerTask(id, name, schedule, enabledDefault, retryOnFail, retryDelay, nil, handler, nil, taskTimeout(timeout))
}

// RegisterTaskContext registers a task handler that cooperates with the
// scheduler's configured execution deadline through ctx.
func (s *Scheduler) RegisterTaskContext(id, name, schedule string, enabledDefault, retryOnFail bool, retryDelay time.Duration, handler func(context.Context) error, timeout ...time.Duration) error {
	return s.registerTask(id, name, schedule, enabledDefault, retryOnFail, retryDelay, nil, nil, handler, taskTimeout(timeout))
}

// RegisterTaskWithLocation registers a task whose cron schedule uses loc
// instead of the scheduler-wide timezone.
func (s *Scheduler) RegisterTaskWithLocation(id, name, schedule string, enabledDefault, retryOnFail bool, retryDelay time.Duration, loc *time.Location, handler func() error, timeout ...time.Duration) error {
	if loc == nil {
		return fmt.Errorf("scheduler: task %q requires an explicit location", id)
	}
	return s.registerTask(id, name, schedule, enabledDefault, retryOnFail, retryDelay, loc, handler, nil, taskTimeout(timeout))
}

// RegisterTaskWithLocationContext is RegisterTaskContext with an explicit
// timezone for cron evaluation.
func (s *Scheduler) RegisterTaskWithLocationContext(id, name, schedule string, enabledDefault, retryOnFail bool, retryDelay time.Duration, loc *time.Location, handler func(context.Context) error, timeout ...time.Duration) error {
	if loc == nil {
		return fmt.Errorf("scheduler: task %q requires an explicit location", id)
	}
	return s.registerTask(id, name, schedule, enabledDefault, retryOnFail, retryDelay, loc, nil, handler, taskTimeout(timeout))
}

func taskTimeout(configured []time.Duration) time.Duration {
	if len(configured) > 0 && configured[0] > 0 {
		return configured[0]
	}
	return time.Hour
}

func taskLockLease(timeout time.Duration) time.Duration {
	lease := timeout * 2
	if lease < 10*time.Minute {
		return 10 * time.Minute
	}
	return lease
}

func (s *Scheduler) registerTask(id, name, schedule string, enabledDefault, retryOnFail bool, retryDelay time.Duration, loc *time.Location, handler func() error, contextHandler func(context.Context) error, timeout time.Duration) error {
	if s.db != nil {
		if err := upsertTaskDefault(s.db, id, name, schedule, enabledDefault); err != nil {
			return fmt.Errorf("scheduler: persist task %q: %w", id, err)
		}
	}

	enabled := enabledDefault
	if s.db != nil {
		if st, err := loadTaskState(s.db, id); err == nil {
			enabled = st.Enabled
		}
	}

	t := &task{
		id:             id,
		name:           name,
		schedule:       schedule,
		handler:        handler,
		contextHandler: contextHandler,
		location:       loc,
		retryOnFail:    retryOnFail,
		retryDelay:     retryDelay,
		timeout:        timeout,
	}

	s.tasksMu.Lock()
	if _, exists := s.tasks[id]; !exists {
		s.order = append(s.order, id)
	}
	s.tasks[id] = t
	s.tasksMu.Unlock()

	if enabled {
		if err := s.arm(t); err != nil {
			s.logf("WARN", "scheduler: invalid schedule for %q (%q): %v — task skipped", id, schedule, err)
			if s.db != nil {
				if _, persistErr := setEnabled(s.db, id, false); persistErr != nil {
					s.logf("ERROR", "scheduler: failed to disable invalid task %q: %v", id, persistErr)
				}
			}
			return nil
		}
	}
	s.logf("DEBUG", "scheduler: registered %q (schedule: %s, enabled: %v)", id, schedule, enabled)
	return nil
}

// arm parses and arms a task schedule from the current time.
func (s *Scheduler) arm(t *task) error {
	parsed, err := parseTaskSchedule(t.schedule)
	if err != nil {
		return err
	}
	next := parsed.next(time.Now(), s.taskLocation(t))
	if next.IsZero() {
		return fmt.Errorf("schedule has no occurrence in the next six years")
	}
	t.mu.Lock()
	t.parsedSchedule = parsed
	t.enabled = true
	t.nextRun = next
	t.mu.Unlock()
	return nil
}

func (s *Scheduler) taskLocation(t *task) *time.Location {
	if t.location != nil {
		return t.location
	}
	return s.location
}

// disarm disables a task's schedule.
func (s *Scheduler) disarm(t *task) {
	t.mu.Lock()
	t.enabled = false
	t.nextRun = time.Time{}
	t.mu.Unlock()
}

// execute runs a task's handler, persists the result, records history, and
// schedules a retry on failure per AI.md PART 18 "Retry Policy".
func (s *Scheduler) execute(t *task) error {
	s.logf("DEBUG", "scheduler: running %q", t.id)
	start := time.Now()
	timeout := t.timeout
	if timeout <= 0 {
		timeout = taskTimeout(nil)
	}
	if s.db != nil {
		acquired, err := acquireTaskLock(s.db, t.id, s.nodeID, start, taskLockLease(timeout))
		if err != nil {
			s.logf("ERROR", "scheduler: failed to acquire lock for %q: %v", t.id, err)
			return err
		}
		if !acquired {
			s.logf("DEBUG", "scheduler: task %q is already locked by another run", t.id)
			return fmt.Errorf("scheduler: task %q is already running", t.id)
		}
	}
	runContext, cancelRun := context.WithTimeout(context.Background(), timeout)
	t.mu.Lock()
	t.runCancel = cancelRun
	t.mu.Unlock()
	if s.isStopped() {
		cancelRun()
	}
	defer func() {
		cancelRun()
		t.mu.Lock()
		t.runCancel = nil
		t.mu.Unlock()
	}()
	if s.db != nil {
		defer s.maintainTaskLock(t, taskLockLease(timeout), cancelRun)()
	}
	s.metrics.recordTaskStart(t.name)
	var err error
	if t.contextHandler != nil {
		err = runTaskSafely(func() error { return t.contextHandler(runContext) })
	} else {
		err = runTaskSafely(t.handler)
	}
	interrupted := runContext.Err() != nil
	if interrupted {
		err = runContext.Err()
	}
	duration := time.Since(start)
	s.metrics.recordTaskEnd(t.name, duration, err)

	status := "success"
	errMsg := ""
	if interrupted {
		status = "interrupted"
		if errors.Is(runContext.Err(), context.DeadlineExceeded) {
			s.logf("WARN", "scheduler: task %q exceeded its %s timeout and was interrupted", t.id, timeout)
		} else {
			s.logf("INFO", "scheduler: task %q was interrupted during shutdown", t.id)
		}
	} else if err != nil {
		status = "failed"
		errMsg = err.Error()
		level := "WARN"
		if isNonRetryable(err) {
			level = "INFO"
		}
		s.logf(level, "scheduler: task %q failed: %v", t.id, err)
	} else {
		s.logf("DEBUG", "scheduler: task %q done (%s)", t.id, duration.Round(time.Millisecond))
	}

	next := s.nextRun(t)
	if s.db != nil {
		if dbErr := recordRun(s.db, t.id, s.nodeID, status, errMsg, start, next, duration.Milliseconds()); dbErr != nil {
			s.logf("ERROR", "scheduler: failed to persist run for %q: %v", t.id, dbErr)
			return dbErr
		}
	}

	stopping := s.isStopped()
	t.mu.Lock()
	if err != nil && !interrupted && t.retryOnFail && !isNonRetryable(err) {
		t.retryAttempts++
		if stopping {
			t.retryPending = true
		} else if t.retryAttempts <= maxRetries {
			delay := t.retryDelay
			if delay <= 0 {
				delay = 5 * time.Minute
			}
			// Exponential backoff: delay, 2x, 4x (e.g. 5m, 10m, 20m).
			for i := 1; i < t.retryAttempts; i++ {
				delay *= 2
			}
			s.logf("WARN", "scheduler: scheduling retry %d/%d for %q in %s", t.retryAttempts, maxRetries, t.id, delay)
			s.retryWG.Add(1)
			t.retryPending = true
			t.retryTimer = time.AfterFunc(delay, func() {
				defer s.retryWG.Done()
				s.tasksMu.RLock()
				t.mu.Lock()
				if s.stopped {
					t.mu.Unlock()
					s.tasksMu.RUnlock()
					return
				}
				t.retryPending = false
				t.retryRunning = true
				s.runWG.Add(1)
				t.mu.Unlock()
				s.tasksMu.RUnlock()
				defer s.runWG.Done()
				_ = s.execute(t)
				t.mu.Lock()
				t.retryRunning = false
				t.mu.Unlock()
			})
		} else {
			s.logf("ERROR", "scheduler: task %q exhausted %d retries", t.id, maxRetries)
			t.retryAttempts = 0
		}
	} else if err == nil {
		t.retryAttempts = 0
	} else if isNonRetryable(err) {
		t.retryAttempts = 0
	}
	t.mu.Unlock()
	return nil
}

// maintainTaskLock keeps an in-flight handler exclusive until it returns,
// including when a context-free dependency outlives the handler deadline.
func (s *Scheduler) maintainTaskLock(t *task, lease time.Duration, cancel context.CancelFunc) func() {
	interval := lease / 3
	if interval < time.Second {
		interval = time.Second
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-ticker.C:
				renewed, err := renewTaskLock(s.db, t.id, s.nodeID, now)
				if err != nil {
					s.logf("ERROR", "scheduler: failed to renew lock for %q: %v", t.id, err)
					continue
				}
				if !renewed {
					s.logf("ERROR", "scheduler: lost lock for %q", t.id)
					cancel()
					return
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func newNodeID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return fmt.Sprintf("node:%d", time.Now().UnixNano())
	}
	return "node:" + hex.EncodeToString(id[:])
}

func isNonRetryable(err error) bool {
	type nonRetryable interface{ NonRetryable() bool }
	var classified nonRetryable
	return errors.As(err, &classified) && classified.NonRetryable()
}

func (s *Scheduler) isStopped() bool {
	s.tasksMu.RLock()
	defer s.tasksMu.RUnlock()
	return s.stopped
}

func runTaskSafely(handler func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("task panicked: %v", recovered)
		}
	}()
	return handler()
}

// PrometheusCollector exposes scheduler metrics for registration by the server.
func (s *Scheduler) PrometheusCollector() prometheus.Collector {
	if s == nil {
		return nil
	}
	return s.metrics
}

// nextRun returns a task's next scheduled invocation, or the zero time if
// the task is disabled.
func (s *Scheduler) nextRun(t *task) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.enabled {
		return time.Time{}
	}
	return t.nextRun
}

// NextRun returns id's next scheduled invocation, or the zero time if the
// task is unknown or disabled. Safe to call from within a
// task's own handler (e.g. to report the upcoming retry time in a
// scheduler_error notification, AI.md PART 17).
func (s *Scheduler) NextRun(id string) time.Time {
	s.tasksMu.RLock()
	t, ok := s.tasks[id]
	s.tasksMu.RUnlock()
	if !ok {
		return time.Time{}
	}
	return s.nextRun(t)
}

// StartScheduler begins the scheduler: it first runs any tasks whose persisted
// next_run fell within catchUpWindow of now (AI.md PART 18 "Startup
// Behavior"), in ascending order of their original scheduled time, then
// starts the live ticker loop.
func (s *Scheduler) StartScheduler() {
	s.tasksMu.Lock()
	if s.started || s.stopped {
		s.tasksMu.Unlock()
		return
	}
	s.started = true
	s.stopCh = make(chan struct{})
	s.loopDone = make(chan struct{})
	s.tasksMu.Unlock()

	s.catchUp()

	s.tasksMu.RLock()
	if s.db != nil {
		for _, id := range s.order {
			t := s.tasks[id]
			if next := s.nextRun(t); !next.IsZero() {
				if err := updateNextRun(s.db, id, next); err != nil {
					s.logf("ERROR", "scheduler: failed to persist next_run for %q: %v", id, err)
				}
			}
		}
	}
	s.tasksMu.RUnlock()
	go s.runLoop()
}

func (s *Scheduler) runLoop() {
	defer close(s.loopDone)
	ticker := time.NewTicker(s.tickInterval)
	defer ticker.Stop()
	for {
		select {
		case now := <-ticker.C:
			select {
			case <-s.stopCh:
				return
			default:
			}
			s.runDue(now)
		case <-s.stopCh:
			return
		}
	}
}

func (s *Scheduler) runDue(now time.Time) {
	type dueTask struct {
		task *task
		next time.Time
	}
	due := make([]dueTask, 0)
	s.tasksMu.RLock()
	select {
	case <-s.stopCh:
		s.tasksMu.RUnlock()
		return
	default:
	}
	for _, id := range s.order {
		t := s.tasks[id]
		t.mu.Lock()
		if t.enabled && !t.running && !t.nextRun.IsZero() && !t.nextRun.After(now) {
			t.running = true
			t.nextRun = t.parsedSchedule.next(now, s.taskLocation(t))
			due = append(due, dueTask{task: t, next: t.nextRun})
			s.runWG.Add(1)
		}
		t.mu.Unlock()
	}
	s.tasksMu.RUnlock()
	for _, item := range due {
		if s.db != nil && !item.next.IsZero() {
			if err := updateNextRun(s.db, item.task.id, item.next); err != nil {
				s.logf("ERROR", "scheduler: failed to persist next_run for %q: %v", item.task.id, err)
			}
		}
		go func(t *task) {
			defer s.runWG.Done()
			_ = s.execute(t)
			t.mu.Lock()
			t.running = false
			t.mu.Unlock()
		}(item.task)
	}
}

// catchUp runs any enabled task whose persisted next_run is in the past
// but within catchUpWindow, in ascending order of scheduled time.
func (s *Scheduler) catchUp() {
	if s.db == nil {
		return
	}
	states, err := listTaskStates(s.db)
	if err != nil {
		s.logf("ERROR", "scheduler: catch-up: failed to load state: %v", err)
		return
	}

	now := time.Now()
	s.tasksMu.RLock()
	timeouts := make(map[string]time.Duration, len(s.tasks))
	for id, t := range s.tasks {
		timeouts[id] = t.timeout
	}
	s.tasksMu.RUnlock()
	for _, state := range states {
		if err := recoverTaskState(s.db, state.ID, s.nodeID, now, taskLockLease(timeouts[state.ID])); err != nil {
			s.logf("ERROR", "scheduler: failed to recover persisted task %q: %v", state.ID, err)
		}
	}
	states, err = listTaskStates(s.db)
	if err != nil {
		s.logf("ERROR", "scheduler: catch-up: failed to reload recovered state: %v", err)
		return
	}
	type missed struct {
		id  string
		due time.Time
	}
	var due []missed
	for _, st := range states {
		if !st.Enabled {
			continue
		}
		if st.LastStatus == "interrupted" {
			if st.LockedBy != "" {
				continue
			}
			due = append(due, missed{id: st.ID, due: now})
			continue
		}
		if st.NextRun.IsZero() {
			continue
		}
		if st.NextRun.Before(now) && now.Sub(st.NextRun) <= s.catchUpWindow {
			due = append(due, missed{id: st.ID, due: st.NextRun})
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].due.Before(due[j].due) })

	// Snapshot the tasks to run under the read lock, then release it before
	// executing handlers. A handler may call back into the scheduler (e.g.
	// NextRun for a scheduler_error notification), which takes tasksMu.RLock
	// again — recursive read-locking deadlocks if an operator Enable/Disable
	// is blocked waiting on tasksMu.Lock in between (see sync.RWMutex docs).
	type dueTask struct {
		t   *task
		due time.Time
	}
	s.tasksMu.RLock()
	toRun := make([]dueTask, 0, len(due))
	for _, m := range due {
		if t, ok := s.tasks[m.id]; ok {
			t.mu.Lock()
			armed := t.enabled && t.parsedSchedule != nil
			t.mu.Unlock()
			if armed {
				toRun = append(toRun, dueTask{t: t, due: m.due})
			}
		}
	}
	s.tasksMu.RUnlock()

	for _, m := range toRun {
		s.tasksMu.RLock()
		stopping := s.stopped
		if !stopping {
			s.runWG.Add(1)
		}
		s.tasksMu.RUnlock()
		if stopping {
			continue
		}
		s.logf("INFO", "scheduler: catching up missed task %q (was due %s)", m.t.id, m.due.Format(time.RFC3339))
		func() {
			defer s.runWG.Done()
			_ = s.execute(m.t)
		}()
	}
}

// List returns every registered task's current persisted state, in
// registration order. Falls back to in-memory-only state when no database
// is configured.
func (s *Scheduler) List() []TaskState {
	s.tasksMu.RLock()
	defer s.tasksMu.RUnlock()

	if s.db != nil {
		if states, err := listTaskStates(s.db); err == nil {
			byID := make(map[string]TaskState, len(states))
			for _, st := range states {
				byID[st.ID] = st
			}
			out := make([]TaskState, 0, len(s.order))
			for _, id := range s.order {
				if st, ok := byID[id]; ok {
					out = append(out, st)
				}
			}
			return out
		}
	}

	out := make([]TaskState, 0, len(s.order))
	for _, id := range s.order {
		t := s.tasks[id]
		t.mu.Lock()
		enabled := t.enabled
		t.mu.Unlock()
		out = append(out, TaskState{ID: t.id, Name: t.name, Schedule: t.schedule, Enabled: enabled})
	}
	return out
}

// GetScheduledTaskState returns a single task's current persisted state.
func (s *Scheduler) GetScheduledTaskState(id string) (TaskState, bool) {
	s.tasksMu.RLock()
	_, ok := s.tasks[id]
	s.tasksMu.RUnlock()
	if !ok {
		return TaskState{}, false
	}
	if s.db == nil {
		return TaskState{}, false
	}
	st, err := loadTaskState(s.db, id)
	if err != nil {
		return TaskState{}, false
	}
	return st, true
}

// RunNow executes a task immediately, outside its normal schedule.
func (s *Scheduler) RunNow(id string) error {
	s.tasksMu.RLock()
	t, ok := s.tasks[id]
	if ok && !s.stopped {
		s.runWG.Add(1)
	} else if s.stopped {
		s.tasksMu.RUnlock()
		return fmt.Errorf("scheduler: cannot run task %q after shutdown", id)
	}
	s.tasksMu.RUnlock()
	if !ok {
		return fmt.Errorf("scheduler: unknown task %q", id)
	}
	defer s.runWG.Done()
	return s.execute(t)
}

// Enable arms a task's cron entry and persists enabled=true.
func (s *Scheduler) Enable(id string) error {
	s.tasksMu.Lock()
	defer s.tasksMu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return fmt.Errorf("scheduler: unknown task %q", id)
	}
	t.mu.Lock()
	enabled := t.enabled
	t.mu.Unlock()
	if !enabled {
		if err := s.arm(t); err != nil {
			return fmt.Errorf("scheduler: re-arm %q: %w", id, err)
		}
	}
	if s.db != nil {
		if _, err := setEnabled(s.db, id, true); err != nil {
			s.disarm(t)
			return fmt.Errorf("scheduler: persist enable %q: %w", id, err)
		}
		if err := updateNextRun(s.db, id, s.nextRun(t)); err != nil {
			s.disarm(t)
			_, _ = setEnabled(s.db, id, false)
			return fmt.Errorf("scheduler: persist next run for %q: %w", id, err)
		}
	}
	return nil
}

// Disable disarms a task and persists enabled=false.
func (s *Scheduler) Disable(id string) error {
	s.tasksMu.Lock()
	defer s.tasksMu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return fmt.Errorf("scheduler: unknown task %q", id)
	}
	if s.db != nil {
		if _, err := setEnabled(s.db, id, false); err != nil {
			return fmt.Errorf("scheduler: persist disable %q: %w", id, err)
		}
	}
	s.disarm(t)
	return nil
}

// History returns the most recent execution history for a task, newest
// first, capped at limit rows (0 defaults to 20).
func (s *Scheduler) History(id string, limit int) ([]HistoryEntry, error) {
	if s.db == nil {
		return nil, nil
	}
	return listHistory(s.db, id, limit)
}

// StopScheduler gracefully halts the scheduler, waiting up to 30 seconds for any
// in-progress job to complete before returning, per AI.md PART 18
// "Shutdown Behavior". Pending and interrupted retries are persisted as
// immediately due so the next process start catches them up.
func (s *Scheduler) StopScheduler() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s.tasksMu.Lock()
	if s.stopped {
		s.tasksMu.Unlock()
	} else if !s.started {
		s.stopped = true
		s.tasksMu.Unlock()
	} else {
		s.stopped = true
		close(s.stopCh)
		done := s.loopDone
		s.tasksMu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			s.logf("WARN", "scheduler: shutdown timed out waiting for scheduler loop")
		}
	}
	s.tasksMu.RLock()
	for _, t := range s.tasks {
		t.mu.Lock()
		if t.runCancel != nil {
			t.runCancel()
		}
		t.mu.Unlock()
	}
	s.tasksMu.RUnlock()
	runDone := make(chan struct{})
	go func() { s.runWG.Wait(); close(runDone) }()
	runsFinished := false
	select {
	case <-runDone:
		runsFinished = true
	case <-ctx.Done():
		s.logf("WARN", "scheduler: shutdown timed out waiting for running tasks")
	}

	interrupted := make([]*task, 0)
	now := time.Now()
	s.tasksMu.RLock()
	for _, t := range s.tasks {
		t.mu.Lock()
		wasRunning := (t.running && !runsFinished) || t.runCancel != nil || t.retryPending || t.retryRunning || (s.stopped && t.retryAttempts > 0)
		if t.runCancel != nil {
			t.runCancel()
		}
		if t.retryTimer != nil {
			// Stop returns true only if it prevented the timer from firing —
			// in that case the AfterFunc goroutine (and its retryWG.Done())
			// will never run, so compensate for the earlier retryWG.Add(1)
			// here. If it returns false the timer already fired and the
			// goroutine itself owns the Done() call.
			if t.retryTimer.Stop() {
				t.retryPending = false
				s.retryWG.Done()
				wasRunning = true
			}
		}
		if wasRunning && t.enabled {
			t.nextRun = now
			interrupted = append(interrupted, t)
		}
		t.mu.Unlock()
	}
	s.tasksMu.RUnlock()
	if s.db != nil {
		for _, t := range interrupted {
			if err := markTaskInterrupted(s.db, t.id, s.nodeID, now); err != nil {
				s.logf("ERROR", "scheduler: failed to persist interrupted task %q: %v", t.id, err)
			}
		}
	}

	waitDone := make(chan struct{})
	go func() {
		s.retryWG.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-ctx.Done():
		s.logf("WARN", "scheduler: shutdown timed out waiting for in-flight retries")
	}
}
