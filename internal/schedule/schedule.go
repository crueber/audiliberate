// Package schedule implements the pure, time-zone aware arithmetic behind
// Audiliberate's scheduled runs.
//
// It performs no I/O and holds no state: the desktop app and the headless
// daemon both hand it "now" plus the last run time and get the next run back.
// That keeps the clock testable, including across daylight-saving changes.
//
// Two kinds of slots exist:
//
//   - Daily: a wall-clock time "HH:MM" in the caller's location, recomputed
//     every day with time.Date so DST transitions cannot shift or drop it.
//   - Interval: last run + N hours of absolute time, which is what "every 6
//     hours" means even when the clock jumps.
//
// Both may be configured at once; the earliest slot wins.
package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Spec is a parsed schedule.
type Spec struct {
	// Enabled is false when the user turned scheduling off. A disabled spec
	// never produces a slot.
	Enabled bool

	// DailyAt is a 24-hour "HH:MM" wall-clock time in the location of the
	// time passed to Next. Empty disables the daily slot.
	DailyAt string

	// Interval additionally runs every Interval. Zero disables it.
	Interval time.Duration
}

// ParseClock parses a 24-hour "HH:MM" time of day.
func ParseClock(value string) (hour, minute int, err error) {
	s := strings.TrimSpace(value)
	if s == "" {
		return 0, 0, fmt.Errorf("schedule: empty time of day")
	}
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("schedule: %q is not HH:MM", value)
	}
	hour, err = strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return 0, 0, fmt.Errorf("schedule: %q has a non-numeric hour", value)
	}
	minute, err = strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return 0, 0, fmt.Errorf("schedule: %q has a non-numeric minute", value)
	}
	if hour < 0 || hour > 23 {
		return 0, 0, fmt.Errorf("schedule: %q hour must be 0-23", value)
	}
	if minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("schedule: %q minute must be 0-59", value)
	}
	return hour, minute, nil
}

// NormalizeClock validates value and returns it zero-padded as "HH:MM".
func NormalizeClock(value string) (string, error) {
	hour, minute, err := ParseClock(value)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%02d:%02d", hour, minute), nil
}

// Valid reports whether the spec can produce at least one slot.
func (s Spec) Valid() bool {
	if !s.Enabled {
		return false
	}
	if s.DailyAt != "" {
		if _, _, err := ParseClock(s.DailyAt); err == nil {
			return true
		}
	}
	return s.Interval > 0
}

// NextAfter returns the first slot strictly after t, in t's location.
//
// The daily slot is the next occurrence of the wall-clock time; the interval
// slot is t plus the interval, because callers pass the last run time as t.
func (s Spec) NextAfter(t time.Time) (time.Time, bool) {
	next := time.Time{}
	ok := false

	if hour, minute, err := ParseClock(s.DailyAt); err == nil {
		next = nextDaily(t, hour, minute)
		ok = true
	}

	if s.Interval > 0 {
		candidate := t.Add(s.Interval)
		if !ok || candidate.Before(next) {
			next, ok = candidate, true
		}
	}

	return next, ok
}

// Next returns the next time the spec should fire, given the current time and
// the last time a scheduled run happened.
//
// A zero lastRun means "never ran":
//
//   - the daily slot is unaffected;
//   - the interval clock is anchored at now, so the first interval run happens
//     one interval from now rather than immediately.
//
// An interval slot that is already overdue collapses to now so the caller can
// run immediately instead of waiting a full extra interval.
func (s Spec) Next(now, lastRun time.Time) (time.Time, bool) {
	if !s.Enabled {
		return time.Time{}, false
	}

	next := time.Time{}
	ok := false

	if hour, minute, err := ParseClock(s.DailyAt); err == nil {
		next = nextDaily(now, hour, minute)
		ok = true
	}

	if s.Interval > 0 {
		anchor := lastRun
		if anchor.IsZero() {
			anchor = now
		}
		due := anchor.Add(s.Interval)
		if due.Before(now) {
			// Missed while the app was closed: due now.
			due = now
		}
		if !ok || due.Before(next) {
			next, ok = due, true
		}
	}

	return next, ok
}

// Missed reports whether at least one slot elapsed between lastRun and now,
// which is what "catch up after startup" needs to know.
func (s Spec) Missed(now, lastRun time.Time) bool {
	if !s.Valid() || lastRun.IsZero() || !lastRun.Before(now) {
		return false
	}
	next, ok := s.NextAfter(lastRun)
	if !ok {
		return false
	}
	return !next.After(now)
}

// nextDaily returns the next occurrence of hour:minute strictly after t.
//
// The day offset is fed back through time.Date so month end, leap days and
// year rollover all normalize for free.
func nextDaily(t time.Time, hour, minute int) time.Time {
	year, month, day := t.Date()
	loc := t.Location()

	if candidate := dailySlot(year, month, day, hour, minute, loc); candidate.After(t) {
		return candidate
	}
	return dailySlot(year, month, day+1, hour, minute, loc)
}

// dailySlot returns the instant on the given calendar day whose wall clock
// reads hour:minute, in loc.
//
// On the spring-forward day the requested time may not exist (e.g. 02:30 in a
// zone that jumps 02:00 -> 03:00). time.Date then answers with the instant
// that shares the pre-transition offset, which reads an hour early, so the
// wall clock no longer matches. In that case walk forward to the first instant
// whose clock has passed the requested time, which lands just after the gap
// instead of an hour before it — the same thing cron does.
func dailySlot(year int, month time.Month, day, hour, minute int, loc *time.Location) time.Time {
	slot := time.Date(year, month, day, hour, minute, 0, 0, loc)
	if h, m, _ := slot.Clock(); h == hour && m == minute {
		return slot
	}

	// At most a couple of hours; DST gaps are 30 or 60 minutes in practice.
	for i := 1; i <= 180; i++ {
		candidate := slot.Add(time.Duration(i) * time.Minute)
		if h, m, _ := candidate.Clock(); h > hour || (h == hour && m >= minute) {
			return candidate
		}
	}
	return slot
}
