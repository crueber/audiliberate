package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"audiliberate/internal/schedule"
)

// newTestService builds an AppService backed by throwaway paths. It never
// touches the real database or config.
func newTestService(t *testing.T) *AppService {
	t.Helper()

	dir := t.TempDir()
	// configPath() and os.UserConfigDir() follow XDG on Linux; pointing it at a
	// temp dir keeps saves away from the real ~/.config/audiliberate.
	t.Setenv("XDG_CONFIG_HOME", dir)

	cfg := defaultConfig()
	cfg.DBPath = filepath.Join(dir, "audiliberate.db")
	cfg.LibraryDir = filepath.Join(dir, "Audiobooks")
	cfg.WorkDir = filepath.Join(dir, "work")
	cfg.StatePath = filepath.Join(cfg.WorkDir, "state.json")

	svc := NewAppService(cfg)
	if svc.db == nil {
		t.Fatalf("database not open: %s", svc.lastErr)
	}
	t.Cleanup(func() { _ = svc.db.Close() })
	return svc
}

func TestDefaultConfigSchedulesNightlyRun(t *testing.T) {
	cfg := defaultConfig()
	if !cfg.Schedule.Enabled {
		t.Error("schedule should default to enabled")
	}
	if cfg.Schedule.DailyAt != "03:30" {
		t.Errorf("dailyAt = %q, want 03:30", cfg.Schedule.DailyAt)
	}
	if cfg.Schedule.IntervalHours != 0 {
		t.Errorf("intervalHours = %d, want 0", cfg.Schedule.IntervalHours)
	}
	if !cfg.Schedule.RunOnLaunch || !cfg.Schedule.CatchUp {
		t.Error("runOnLaunch and catchUp should default to true")
	}
	if !cfg.CloseToTray {
		t.Error("closeToTray should default to true")
	}
	if cfg.Autostart {
		t.Error("autostart should default to false")
	}
}

func TestNormalizeSchedule(t *testing.T) {
	// Enabled but empty: fall back to the default clock so it still fires.
	got := normalizeSchedule(ScheduleConfig{Enabled: true})
	if got.DailyAt != "03:30" {
		t.Errorf("dailyAt = %q, want 03:30", got.DailyAt)
	}

	// Interval-only schedules keep an empty daily time.
	got = normalizeSchedule(ScheduleConfig{Enabled: true, IntervalHours: 6})
	if got.DailyAt != "" {
		t.Errorf("dailyAt = %q, want empty for interval-only", got.DailyAt)
	}

	// Disabled schedules are left alone.
	got = normalizeSchedule(ScheduleConfig{})
	if got.DailyAt != "" {
		t.Errorf("dailyAt = %q, want empty while disabled", got.DailyAt)
	}

	// Negative intervals are clamped.
	if got = normalizeSchedule(ScheduleConfig{IntervalHours: -3}); got.IntervalHours != 0 {
		t.Errorf("intervalHours = %d, want 0", got.IntervalHours)
	}
}

func TestLoadConfigFillsMissingScheduleDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	// An existing pre-scheduler config file.
	path := filepath.Join(dir, "audiliberate", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"dbPath":"/tmp/x.db","libraryDir":"/tmp/lib","prefer":"best"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := loadConfig()
	if !cfg.Schedule.Enabled || cfg.Schedule.DailyAt != "03:30" {
		t.Fatalf("schedule defaults not applied: %+v", cfg.Schedule)
	}
	if !cfg.CloseToTray {
		t.Fatal("closeToTray default not applied")
	}
}

func TestSaveSchedulePersistsAndValidates(t *testing.T) {
	svc := newTestService(t)

	st, err := svc.SaveSchedule(true, "4:5", 6, true, false)
	if err != nil {
		t.Fatalf("SaveSchedule: %v", err)
	}
	if st.DailyAt != "04:05" {
		t.Errorf("dailyAt = %q, want zero-padded 04:05", st.DailyAt)
	}
	if st.IntervalHours != 6 || !st.Enabled || !st.RunOnLaunch || st.CatchUp {
		t.Errorf("unexpected status: %+v", st)
	}

	raw, err := os.ReadFile(configPath())
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var onDisk Config
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	want := ScheduleConfig{Enabled: true, DailyAt: "04:05", IntervalHours: 6, RunOnLaunch: true, CatchUp: false}
	if onDisk.Schedule != want {
		t.Fatalf("persisted schedule = %+v, want %+v", onDisk.Schedule, want)
	}

	// An identical reload must see the same values.
	if reloaded := loadConfig(); reloaded.Schedule != want {
		t.Fatalf("reloaded schedule = %+v, want %+v", reloaded.Schedule, want)
	}

	// Validation failures must not touch the config.
	before, _ := os.ReadFile(configPath())
	for _, tc := range []struct {
		name     string
		enabled  bool
		dailyAt  string
		interval int
	}{
		{"empty enabled", true, "", 0},
		{"bad clock", true, "25:00", 0},
		{"bad minute", true, "03:99", 0},
		{"negative interval", true, "03:30", -1},
	} {
		if _, err := svc.SaveSchedule(tc.enabled, tc.dailyAt, tc.interval, true, true); err == nil {
			t.Errorf("%s: expected an error", tc.name)
		}
	}
	after, _ := os.ReadFile(configPath())
	if string(before) != string(after) {
		t.Error("config changed after a rejected save")
	}

	// Disabling needs no clock.
	if st, err = svc.SaveSchedule(false, "", 0, true, true); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if st.Enabled {
		t.Error("schedule should be disabled")
	}
}

func TestScheduleClockRoundTrip(t *testing.T) {
	svc := newTestService(t)

	last := time.Date(2026, 5, 12, 3, 30, 0, 0, time.Local)
	next := last.Add(24 * time.Hour)
	svc.storeScheduleTimes(last, next)

	gotLast, gotNext := svc.loadScheduleTimes()
	if !gotLast.Equal(last.Truncate(time.Second)) {
		t.Errorf("last = %s, want %s", gotLast, last)
	}
	if !gotNext.Equal(next.Truncate(time.Second)) {
		t.Errorf("next = %s, want %s", gotNext, next)
	}

	// Clearing the next slot keeps the last-run record.
	svc.storeScheduleTimes(last, time.Time{})
	if _, gotNext = svc.loadScheduleTimes(); !gotNext.IsZero() {
		t.Errorf("next = %s, want zero", gotNext)
	}

	if got := svc.getMeta(metaScheduleNextRun); got != "" {
		t.Errorf("stored next = %q, want empty", got)
	}
	if got := svc.getMeta(metaScheduleLastRun); got == "" {
		t.Error("last run should still be stored")
	}
}

func TestSpecFromConfig(t *testing.T) {
	cfg := Config{Schedule: ScheduleConfig{Enabled: true, DailyAt: "03:30", IntervalHours: 6}}
	spec := specFromConfig(cfg)
	if !spec.Enabled || spec.DailyAt != "03:30" || spec.Interval != 6*time.Hour {
		t.Fatalf("spec = %+v", spec)
	}
	// The spec the scheduler builds must agree with the math package.
	if _, ok := spec.Next(time.Now(), time.Time{}); !ok {
		t.Fatal("enabled schedule produced no slot")
	}
	if _, ok := (schedule.Spec{Enabled: false}).Next(time.Now(), time.Time{}); ok {
		t.Fatal("disabled schedule produced a slot")
	}
}

func TestHumanUntil(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{-time.Minute, "now"},
		{10 * time.Second, "in under a minute"},
		{45 * time.Minute, "in 45m"},
		{90 * time.Minute, "in 1h 30m"},
		{3 * time.Hour, "in 3h"},
		{26 * time.Hour, "in 1d 2h"},
		{48 * time.Hour, "in 2d"},
	}
	for _, tc := range cases {
		if got := humanUntil(tc.in); got != tc.want {
			t.Errorf("humanUntil(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatMetaTime(t *testing.T) {
	if got := formatMetaTime(time.Time{}); got != "" {
		t.Errorf("zero time = %q, want empty", got)
	}
	when := time.Date(2026, 5, 12, 3, 30, 0, 0, time.UTC)
	if got := formatMetaTime(when); got != "2026-05-12T03:30:00Z" {
		t.Errorf("got %q", got)
	}
	if parsed := parseMetaTime("2026-05-12T03:30:00Z"); !parsed.Equal(when) {
		t.Errorf("parseMetaTime round trip = %s", parsed)
	}
	if parsed := parseMetaTime("not a time"); !parsed.IsZero() {
		t.Errorf("garbage parsed as %s", parsed)
	}
}

func TestCloseToTrayDefaultAndToggle(t *testing.T) {
	svc := newTestService(t)

	if !svc.closeToTray() {
		t.Fatal("close-to-tray should default to true")
	}
	if err := svc.SetCloseToTray(false); err != nil {
		t.Fatalf("SetCloseToTray: %v", err)
	}
	if svc.closeToTray() {
		t.Fatal("close-to-tray should be false after the toggle")
	}
	if st := svc.State(); st.CloseToTray {
		t.Error("State().CloseToTray not updated")
	}
	if reloaded := loadConfig(); reloaded.CloseToTray {
		t.Error("close-to-tray not persisted")
	}
}

func TestIsRunningIdle(t *testing.T) {
	svc := newTestService(t)
	if svc.IsRunning() {
		t.Fatal("a fresh service must not report a running pipeline")
	}
	if err := svc.RunScheduled(); err == nil {
		t.Fatal("RunScheduled must refuse without auth")
	}
}
