package tray

import (
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/view"
)

func TestStaleLevelFor(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	low := []view.Window{{Used: 40, Forecast: view.Forecast{State: view.ForecastKnown, Pct: 80}}}
	for _, tc := range []struct {
		name string
		at   time.Time
		wins []view.Window
		want staleLevel
	}{
		{"29m59s is quiet", ago(29*time.Minute + 59*time.Second), low, staleQuiet},
		{"30m is notice", ago(30 * time.Minute), low, staleNotice},
		{"1h59m is notice", ago(time.Hour + 59*time.Minute), low, staleNotice},
		{"2h is risky", ago(2 * time.Hour), low, staleRisky},
		{"young but near limit stays quiet", ago(10 * time.Minute), []view.Window{{Used: 99}}, staleQuiet},
		{"90% used past 30m is risky", ago(31 * time.Minute), []view.Window{{Used: 90}}, staleRisky},
		{"89% used past 30m is notice", ago(31 * time.Minute), []view.Window{{Used: 89}}, staleNotice},
		{"forecast 100% past 30m is risky", ago(31 * time.Minute), []view.Window{{Used: 50, Forecast: view.Forecast{State: view.ForecastKnown, Pct: 100}}}, staleRisky},
		{"forecast 99% past 30m is notice", ago(31 * time.Minute), []view.Window{{Used: 50, Forecast: view.Forecast{State: view.ForecastKnown, Pct: 99}}}, staleNotice},
		{"withheld forecast is ignored", ago(31 * time.Minute), []view.Window{{Used: 50, Forecast: view.Forecast{State: view.ForecastStale, Pct: 150}}}, staleNotice},
		{"zero ObservedAt is risky", time.Time{}, low, staleRisky},
	} {
		if got := staleLevelFor(tc.at, now, tc.wins); got != tc.want {
			t.Errorf("%s: level = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestStaleStatusText(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		name string
		at   time.Time
		want string
	}{
		{"unknown time", time.Time{}, "Usage reading is old (time unknown)"},
		{"ordinary time", now.Add(-45 * time.Minute), "Usage last read 11:15 (45m ago)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := staleStatusText(tc.at, now); got != tc.want {
				t.Errorf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRetainedNoteText(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	acct := func(at time.Time, used float64) *view.Account {
		return &view.Account{
			Reading: view.Reading{State: view.ReadingStale, ObservedAt: at},
			Windows: []view.Window{{Name: "5h", Used: used}},
			Shown:   []string{"5h"},
		}
	}
	for _, tc := range []struct {
		name string
		a    *view.Account
		want string
	}{
		{"recent", acct(now.Add(-5*time.Minute), 10), " (as of 11:55)"},
		{"old", acct(now.Add(-time.Hour), 10), " (last good 11:00)"},
		{"unknown time", acct(time.Time{}, 10), " (stale)"},
		{"fresh", &view.Account{Reading: view.Reading{State: view.ReadingFresh}}, ""},
	} {
		if got := retainedNote(tc.a, now); got != tc.want {
			t.Errorf("%s: note = %q, want %q", tc.name, got, tc.want)
		}
	}
}
