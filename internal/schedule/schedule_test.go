package schedule

import (
	"testing"
	"time"

	// Embed the IANA database so the DST tests pass on machines without
	// /usr/share/zoneinfo (minimal containers, CI images).
	_ "time/tzdata"
)

func mustLoad(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

func TestParseClock(t *testing.T) {
	cases := []struct {
		in     string
		hour   int
		minute int
		ok     bool
	}{
		{"03:30", 3, 30, true},
		{"3:30", 3, 30, true},
		{"23:59", 23, 59, true},
		{"00:00", 0, 0, true},
		{" 07:05 ", 7, 5, true},
		{"24:00", 0, 0, false},
		{"12:60", 0, 0, false},
		{"-1:10", 0, 0, false},
		{"03", 0, 0, false},
		{"", 0, 0, false},
		{"aa:bb", 0, 0, false},
	}
	for _, tc := range cases {
		hour, minute, err := ParseClock(tc.in)
		if tc.ok {
			if err != nil {
				t.Errorf("ParseClock(%q) unexpected error: %v", tc.in, err)
				continue
			}
			if hour != tc.hour || minute != tc.minute {
				t.Errorf("ParseClock(%q) = %d:%d, want %d:%d", tc.in, hour, minute, tc.hour, tc.minute)
			}
			continue
		}
		if err == nil {
			t.Errorf("ParseClock(%q) = %d:%d, want error", tc.in, hour, minute)
		}
	}
}

func TestNormalizeClock(t *testing.T) {
	got, err := NormalizeClock("3:5")
	if err != nil {
		t.Fatalf("NormalizeClock: %v", err)
	}
	if got != "03:05" {
		t.Fatalf("NormalizeClock(3:5) = %q, want 03:05", got)
	}
	if _, err := NormalizeClock("25:00"); err == nil {
		t.Fatal("NormalizeClock(25:00) should fail")
	}
}

func TestNextDailyBeforeToday(t *testing.T) {
	now := time.Date(2026, 5, 12, 2, 0, 0, 0, time.UTC)
	got, ok := Spec{Enabled: true, DailyAt: "03:30"}.Next(now, time.Time{})
	if !ok {
		t.Fatal("expected a slot")
	}
	want := time.Date(2026, 5, 12, 3, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestNextDailyAfterToday(t *testing.T) {
	now := time.Date(2026, 5, 12, 4, 0, 0, 0, time.UTC)
	got, _ := Spec{Enabled: true, DailyAt: "03:30"}.Next(now, time.Time{})
	want := time.Date(2026, 5, 13, 3, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestNextDailyExactlyNowGoesToTomorrow(t *testing.T) {
	now := time.Date(2026, 5, 12, 3, 30, 0, 0, time.UTC)
	got, _ := Spec{Enabled: true, DailyAt: "03:30"}.Next(now, time.Time{})
	want := time.Date(2026, 5, 13, 3, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s (next slot must be strictly after now)", got, want)
	}
}

func TestNextDailyAcrossMonthEnd(t *testing.T) {
	now := time.Date(2026, 1, 31, 23, 0, 0, 0, time.UTC)
	got, _ := Spec{Enabled: true, DailyAt: "03:30"}.Next(now, time.Time{})
	want := time.Date(2026, 2, 1, 3, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestNextDailyAcrossLeapDay(t *testing.T) {
	now := time.Date(2028, 2, 28, 23, 0, 0, 0, time.UTC)
	got, _ := Spec{Enabled: true, DailyAt: "03:30"}.Next(now, time.Time{})
	want := time.Date(2028, 2, 29, 3, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestNextInterval(t *testing.T) {
	last := time.Date(2026, 5, 12, 10, 0, 0, 0, time.UTC)
	now := time.Date(2026, 5, 12, 12, 0, 0, 0, time.UTC)

	got, ok := Spec{Enabled: true, Interval: 6 * time.Hour}.Next(now, last)
	if !ok {
		t.Fatal("expected a slot")
	}
	want := time.Date(2026, 5, 12, 16, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestNextIntervalOverdueCollapsesToNow(t *testing.T) {
	last := time.Date(2026, 5, 12, 10, 0, 0, 0, time.UTC)
	now := time.Date(2026, 5, 12, 18, 0, 0, 0, time.UTC)

	got, _ := Spec{Enabled: true, Interval: 6 * time.Hour}.Next(now, last)
	if !got.Equal(now) {
		t.Fatalf("got %s, want overdue slot to collapse to now (%s)", got, now)
	}
}

func TestNextIntervalWithoutHistoryAnchorsAtNow(t *testing.T) {
	now := time.Date(2026, 5, 12, 18, 0, 0, 0, time.UTC)
	got, _ := Spec{Enabled: true, Interval: 24 * time.Hour}.Next(now, time.Time{})
	want := now.Add(24 * time.Hour)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestNextEarliestOfDailyAndInterval(t *testing.T) {
	now := time.Date(2026, 5, 12, 2, 0, 0, 0, time.UTC)
	last := time.Date(2026, 5, 12, 1, 0, 0, 0, time.UTC)
	spec := Spec{Enabled: true, DailyAt: "03:30", Interval: 6 * time.Hour}

	got, _ := spec.Next(now, last)
	// Interval slot is 07:00, daily slot is 03:30; daily wins.
	want := time.Date(2026, 5, 12, 3, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}

	// Nudge the interval earlier than the daily slot.
	spec.Interval = 90 * time.Minute
	got, _ = spec.Next(now, last)
	want = time.Date(2026, 5, 12, 2, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestNextDisabled(t *testing.T) {
	now := time.Date(2026, 5, 12, 2, 0, 0, 0, time.UTC)
	if _, ok := (Spec{DailyAt: "03:30"}).Next(now, time.Time{}); ok {
		t.Fatal("disabled schedule must not produce a slot")
	}
	if _, ok := (Spec{Enabled: true}).Next(now, time.Time{}); ok {
		t.Fatal("schedule without daily time or interval must not produce a slot")
	}
	if (Spec{Enabled: true}).Valid() {
		t.Fatal("empty schedule must not be valid")
	}
}

func TestNextSpringForward(t *testing.T) {
	ny := mustLoad(t, "America/New_York")

	// 2026-03-08: 02:00 EST jumps to 03:00 EDT, so 02:30 does not exist.
	now := time.Date(2026, 3, 8, 1, 0, 0, 0, ny)
	got, ok := Spec{Enabled: true, DailyAt: "02:30"}.Next(now, time.Time{})
	if !ok {
		t.Fatal("expected a slot")
	}
	if !got.After(now) {
		t.Fatalf("next %s is not after now %s", got, now)
	}
	if got.Location() != ny {
		t.Fatalf("location %s, want %s", got.Location(), ny)
	}
	if y, m, d := got.Date(); y != 2026 || m != time.March || d != 8 {
		t.Fatalf("date %s, want 2026-03-08 (the gap must not skip the day)", got)
	}
	// 02:30 never happens; the run lands at the end of the gap (03:00 EDT),
	// one hour of real time after 01:00 EST.
	if delta := got.Sub(now); delta != time.Hour {
		t.Fatalf("delta %s, want 1h", delta)
	}
	if name, offset := got.Zone(); name != "EDT" || offset != -4*3600 {
		t.Fatalf("zone %s (%d), want EDT (-14400)", name, offset)
	}

	// Yesterday's schedule must also land on the gap day, not two days out.
	prev := time.Date(2026, 3, 7, 4, 0, 0, 0, ny)
	got, _ = Spec{Enabled: true, DailyAt: "02:30"}.Next(prev, time.Time{})
	if y, m, d := got.Date(); y != 2026 || m != time.March || d != 8 {
		t.Fatalf("next after %s = %s, want 2026-03-08", prev, got)
	}
}

func TestNextFallBack(t *testing.T) {
	ny := mustLoad(t, "America/New_York")

	// 2026-11-01: 02:00 EDT falls back to 01:00 EST, so 01:30 happens twice.
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, ny)
	got, ok := Spec{Enabled: true, DailyAt: "01:30"}.Next(now, time.Time{})
	if !ok {
		t.Fatal("expected a slot")
	}
	if !got.After(now) {
		t.Fatalf("next %s is not after now %s", got, now)
	}
	if y, m, d := got.Date(); y != 2026 || m != time.November || d != 1 {
		t.Fatalf("date %s, want 2026-11-01", got)
	}
	if hour, minute, _ := got.Clock(); hour != 1 || minute != 30 {
		t.Fatalf("clock %02d:%02d, want 01:30", hour, minute)
	}
	if delta := got.Sub(now); delta != 90*time.Minute {
		t.Fatalf("delta %s, want 1h30m", delta)
	}

	// After the first 01:30 has passed, the next slot is the following day.
	after := time.Date(2026, 11, 1, 1, 45, 0, 0, ny)
	got, _ = Spec{Enabled: true, DailyAt: "01:30"}.Next(after, time.Time{})
	if y, m, d := got.Date(); y != 2026 || m != time.November || d != 2 {
		t.Fatalf("next after 01:45 = %s, want 2026-11-02", got)
	}
}

func TestNextDailyDSTDoesNotDrift(t *testing.T) {
	ny := mustLoad(t, "America/New_York")

	// Walk a week across the spring-forward boundary; every slot must be
	// strictly increasing, at most 25h away, and never before now.
	spec := Spec{Enabled: true, DailyAt: "02:30"}
	now := time.Date(2026, 3, 5, 12, 0, 0, 0, ny)
	for i := 0; i < 8; i++ {
		next, ok := spec.Next(now, time.Time{})
		if !ok {
			t.Fatalf("day %d: no slot", i)
		}
		if !next.After(now) {
			t.Fatalf("day %d: next %s is not after %s", i, next, now)
		}
		if gap := next.Sub(now); gap <= 0 || gap > 25*time.Hour {
			t.Fatalf("day %d: gap %s out of range", i, gap)
		}
		now = next
	}
}

func TestMissed(t *testing.T) {
	daily := Spec{Enabled: true, DailyAt: "03:30"}

	// Never ran: nothing was missed.
	if daily.Missed(time.Date(2026, 5, 12, 4, 0, 0, 0, time.UTC), time.Time{}) {
		t.Fatal("no history must not count as missed")
	}

	// Ran yesterday at 03:30, now 04:00 today: today's 03:30 was missed.
	if !daily.Missed(
		time.Date(2026, 5, 12, 4, 0, 0, 0, time.UTC),
		time.Date(2026, 5, 11, 3, 30, 0, 0, time.UTC),
	) {
		t.Fatal("expected a missed slot")
	}

	// Already ran today: tomorrow's slot is still ahead.
	if daily.Missed(
		time.Date(2026, 5, 12, 4, 0, 0, 0, time.UTC),
		time.Date(2026, 5, 12, 3, 30, 0, 0, time.UTC),
	) {
		t.Fatal("slot already consumed must not be reported as missed")
	}

	// Interval: 6h elapsed since the last run is not missed, 6h01m is.
	interval := Spec{Enabled: true, Interval: 6 * time.Hour}
	last := time.Date(2026, 5, 12, 10, 0, 0, 0, time.UTC)
	if interval.Missed(time.Date(2026, 5, 12, 15, 59, 0, 0, time.UTC), last) {
		t.Fatal("slot before 16:00 must not be missed")
	}
	if !interval.Missed(time.Date(2026, 5, 12, 16, 0, 0, 0, time.UTC), last) {
		t.Fatal("expected the 6h slot to be missed once it is due")
	}
	if !interval.Missed(time.Date(2026, 5, 12, 17, 0, 0, 0, time.UTC), last) {
		t.Fatal("expected the 6h slot to be missed")
	}

	// Disabled schedules never report a miss.
	if (Spec{DailyAt: "03:30"}).Missed(
		time.Date(2026, 5, 12, 4, 0, 0, 0, time.UTC),
		time.Date(2026, 5, 1, 3, 30, 0, 0, time.UTC),
	) {
		t.Fatal("disabled schedule must not report a miss")
	}
}
