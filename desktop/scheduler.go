package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"audiliberate/internal/schedule"
)

// Meta keys for the scheduler clock. They live in the SQLite meta table so the
// app and the headless daemon share one notion of "when did we last run" and a
// restart never runs the same slot twice.
const (
	metaScheduleLastRun = "schedule_last_run"
	metaScheduleNextRun = "schedule_next_run"
)

// catchUpDelay is how long after startup a missed slot fires, so the window is
// up and the user sees the run start rather than a frozen first frame.
const catchUpDelay = 5 * time.Second

// ScheduleStatus is the scheduler state the UI renders.
type ScheduleStatus struct {
	Enabled       bool   `json:"enabled"`
	DailyAt       string `json:"dailyAt"`
	IntervalHours int    `json:"intervalHours"`
	RunOnLaunch   bool   `json:"runOnLaunch"`
	CatchUp       bool   `json:"catchUp"`
	Running       bool   `json:"running"`
	LastRun       string `json:"lastRun"` // RFC3339, "" when it never ran
	NextRun       string `json:"nextRun"` // RFC3339, "" when nothing is scheduled
	NextIn        string `json:"nextIn"`  // "in 3h 12m" for display
	Note          string `json:"note"`
}

// Scheduler owns the timer that fires automatic runs. It never touches the
// pipeline directly: it asks AppService for an incremental sync plus an
// all-books run, which also covers the "already running" guard.
type Scheduler struct {
	app *AppService

	mu      sync.Mutex
	cancel  context.CancelFunc
	started bool
	kick    chan struct{}

	lastRun  time.Time
	nextRun  time.Time
	noteText string
}

// NewScheduler creates a scheduler bound to an app service.
func NewScheduler(app *AppService) *Scheduler {
	return &Scheduler{app: app, kick: make(chan struct{}, 1)}
}

// Start (re)starts the scheduling loop. Calling it twice is safe.
func (s *Scheduler) Start() {
	s.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.started = true
	s.mu.Unlock()

	go s.loop(ctx)
}

// Stop shuts the loop down without firing anything else.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.started = false
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Reload recomputes the next run after the schedule changed. It is a no-op
// when the scheduler is not running, so a change made before startup is picked
// up by the first loop iteration instead.
func (s *Scheduler) Reload() {
	s.mu.Lock()
	started := s.started
	s.mu.Unlock()
	if !started {
		return
	}
	select {
	case s.kick <- struct{}{}:
	default:
		// A recompute is already pending.
	}
}

// Status returns a snapshot for the UI.
func (s *Scheduler) Status() ScheduleStatus {
	s.mu.Lock()
	last, next, note := s.lastRun, s.nextRun, s.noteText
	s.mu.Unlock()

	st := ScheduleStatus{
		Running: s.app.IsRunning(),
		LastRun: formatMetaTime(last),
		NextRun: formatMetaTime(next),
		Note:    note,
	}
	if !next.IsZero() {
		st.NextIn = humanUntil(time.Until(next))
	}
	return st
}

// loop recomputes and waits, one slot at a time.
func (s *Scheduler) loop(ctx context.Context) {
	first := true
	for {
		cfg := s.app.configSnapshot()
		spec := specFromConfig(cfg)
		now := time.Now()

		last, _ := s.app.loadScheduleTimes()
		s.setClock(last, time.Time{})

		next, ok := spec.Next(now, last)
		note := ""
		if !ok {
			note = "schedule disabled"
			if cfg.Schedule.Enabled {
				note = "no daily time or interval configured"
			}
		}
		if first {
			first = false
			if cfg.Schedule.Enabled && cfg.Schedule.RunOnLaunch && cfg.Schedule.CatchUp && spec.Missed(now, last) {
				next = now.Add(catchUpDelay)
				ok = true
				note = "catching up on a missed run"
			}
		}

		if !ok {
			s.setClock(last, time.Time{})
			s.setNote(note)
			s.persistNext(time.Time{})
			emitScheduleNext(s.Status())
			select {
			case <-ctx.Done():
				return
			case <-s.kick:
				continue
			}
		}

		s.setClock(last, next)
		s.setNote(note)
		s.persistNext(next)
		emitScheduleNext(s.Status())

		// Never spin: a slot that is already due fires on the next tick.
		delay := time.Until(next)
		if delay < time.Second {
			delay = time.Second
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.kick:
			timer.Stop()
		case <-timer.C:
			s.fire(ctx)
		}
	}
}

// fire consumes the slot, then asks for an incremental sync followed by an
// all-books run. The slot is recorded before the run starts so a crash or a
// manual Stop cannot make the same slot fire twice.
func (s *Scheduler) fire(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}

	fired := time.Now()
	s.mu.Lock()
	s.lastRun = fired
	s.noteText = "scheduled run started"
	s.mu.Unlock()
	s.app.storeScheduleTimes(fired, time.Time{})

	emit("schedule:fired", map[string]any{"at": fired.Format(time.RFC3339)})
	s.app.logf("scheduler: fired automatic run at %s", fired.Format("15:04"))

	if err := s.app.RunScheduled(); err != nil {
		s.app.logf("scheduler: run not started: %v", err)
		s.setNote("scheduled run skipped: " + err.Error())
	}
}

// specFromConfig converts persisted config into scheduling math.
func specFromConfig(cfg Config) schedule.Spec {
	return schedule.Spec{
		Enabled:  cfg.Schedule.Enabled,
		DailyAt:  cfg.Schedule.DailyAt,
		Interval: time.Duration(cfg.Schedule.IntervalHours) * time.Hour,
	}
}

func (s *Scheduler) setClock(last, next time.Time) {
	s.mu.Lock()
	s.lastRun = last
	s.nextRun = next
	s.mu.Unlock()
}

func (s *Scheduler) setNote(note string) {
	s.mu.Lock()
	s.noteText = note
	s.mu.Unlock()
}

func (s *Scheduler) persistNext(next time.Time) {
	if next.IsZero() {
		_ = s.app.setMeta(metaScheduleNextRun, "")
		return
	}
	_ = s.app.setMeta(metaScheduleNextRun, next.Format(time.RFC3339))
}

// emitScheduleNext pushes the clock to the frontend.
func emitScheduleNext(st ScheduleStatus) {
	emit("schedule:next", st)
}

// formatMetaTime renders a time for JSON, or "" when unset.
func formatMetaTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// humanUntil renders a duration the way the UI reads it best.
func humanUntil(d time.Duration) string {
	if d <= 0 {
		return "now"
	}
	d = d.Round(time.Minute)
	if d < time.Minute {
		return "in under a minute"
	}
	days := int(d / (24 * time.Hour))
	d -= time.Duration(days) * 24 * time.Hour
	hours := int(d / time.Hour)
	minutes := int((d - time.Duration(hours)*time.Hour) / time.Minute)

	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("in %dd %dh", days, hours)
	case days > 0:
		return fmt.Sprintf("in %dd", days)
	case hours > 0 && minutes > 0:
		return fmt.Sprintf("in %dh %dm", hours, minutes)
	case hours > 0:
		return fmt.Sprintf("in %dh", hours)
	default:
		return fmt.Sprintf("in %dm", minutes)
	}
}

// --- AppService schedule API (bound to the frontend) -----------------------

// ScheduleStatus reports the scheduler clock and settings for the UI.
func (s *AppService) ScheduleStatus() ScheduleStatus {
	cfg := s.configSnapshot()
	st := ScheduleStatus{
		Enabled:       cfg.Schedule.Enabled,
		DailyAt:       cfg.Schedule.DailyAt,
		IntervalHours: cfg.Schedule.IntervalHours,
		RunOnLaunch:   cfg.Schedule.RunOnLaunch,
		CatchUp:       cfg.Schedule.CatchUp,
	}
	if sched := s.scheduler(); sched != nil {
		live := sched.Status()
		st.Running = live.Running
		st.LastRun = live.LastRun
		st.NextRun = live.NextRun
		st.NextIn = live.NextIn
		st.Note = live.Note
	} else {
		st.Running = s.IsRunning()
	}
	// Before the scheduler has started (or after a daemon run) the stored
	// clock is the best answer.
	if st.LastRun == "" {
		st.LastRun = s.getMeta(metaScheduleLastRun)
	}
	if st.NextRun == "" {
		st.NextRun = s.getMeta(metaScheduleNextRun)
	}
	return st
}

// SaveSchedule validates, persists, and applies the run schedule.
func (s *AppService) SaveSchedule(enabled bool, dailyAt string, intervalHours int, runOnLaunch, catchUp bool) (ScheduleStatus, error) {
	clock := ""
	if strings.TrimSpace(dailyAt) != "" {
		normalized, err := schedule.NormalizeClock(dailyAt)
		if err != nil {
			return s.ScheduleStatus(), err
		}
		clock = normalized
	}
	if intervalHours < 0 {
		return s.ScheduleStatus(), fmt.Errorf("interval hours must be zero or more")
	}
	if enabled && clock == "" && intervalHours == 0 {
		return s.ScheduleStatus(), fmt.Errorf("set a daily time, an interval, or both")
	}

	s.mu.Lock()
	s.cfg.Schedule = ScheduleConfig{
		Enabled:       enabled,
		DailyAt:       clock,
		IntervalHours: intervalHours,
		RunOnLaunch:   runOnLaunch,
		CatchUp:       catchUp,
	}
	s.mu.Unlock()

	if err := s.saveConfig(); err != nil {
		return s.ScheduleStatus(), err
	}
	if sched := s.scheduler(); sched != nil {
		sched.Reload()
	}
	st := s.ScheduleStatus()
	emitScheduleNext(st)
	return st, nil
}

// scheduler returns the attached scheduler, if any.
func (s *AppService) scheduler() *Scheduler {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sched
}

// loadScheduleTimes reads the persisted scheduler clock.
func (s *AppService) loadScheduleTimes() (last, next time.Time) {
	return parseMetaTime(s.getMeta(metaScheduleLastRun)), parseMetaTime(s.getMeta(metaScheduleNextRun))
}

// storeScheduleTimes persists the scheduler clock so a restart, or the headless
// daemon sharing the same database, does not repeat a slot.
func (s *AppService) storeScheduleTimes(last, next time.Time) {
	_ = s.setMeta(metaScheduleLastRun, formatMetaTime(last))
	_ = s.setMeta(metaScheduleNextRun, formatMetaTime(next))
}

func (s *AppService) getMeta(key string) string {
	s.mu.Lock()
	db := s.db
	s.mu.Unlock()
	if db == nil {
		return ""
	}
	return db.GetMeta(key)
}

func (s *AppService) setMeta(key, value string) error {
	s.mu.Lock()
	db := s.db
	s.mu.Unlock()
	if db == nil {
		return fmt.Errorf("database not open")
	}
	return db.SetMeta(key, value)
}

func parseMetaTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return t
}
