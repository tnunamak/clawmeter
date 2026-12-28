//go:build tray

package tray

import (
	"testing"
	"time"
	"unsafe"

	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/view"
)

// sleptThrough turns a time.Now() value into what it is after the computer
// slept for d since it was taken. Linux and macOS stop Go's monotonic clock
// during sleep, so the wall clock has moved d further from it: here the wall
// half is moved back by d and the monotonic half is left alone. A time.Date
// value has no monotonic half and cannot show this.
func sleptThrough(t *testing.T, taken time.Time, d time.Duration) time.Time {
	t.Helper()
	moved := taken
	// time.Time starts with its wall word: the seconds sit above 30 bits of
	// nanoseconds.
	*(*uint64)(unsafe.Pointer(&moved)) -= uint64(d/time.Second) << 30
	if awake, wall := taken.Sub(moved), taken.Round(0).Sub(moved.Round(0)); awake != 0 || wall != d {
		t.Fatalf("cannot simulate sleep with this Go version: monotonic %v, wall %v", awake, wall)
	}
	return moved
}

func TestReadingTakenBeforeSleepCountsAsOld(t *testing.T) {
	fetched := sleptThrough(t, time.Now(), 8*time.Hour)
	snap := view.Build(view.Inputs{
		MaxReadingAge: 10 * time.Minute,
		Results: map[string]*provider.UsageData{"openai": {
			Provider: "openai", FetchedAt: fetched,
			Windows: []provider.UsageWindow{{Name: "7d", Utilization: 40, ResetsAt: time.Now().Add(72 * time.Hour)}},
		}},
	}, time.Now())
	if got := snap.Accounts[0].Reading.State; got != view.ReadingStale {
		t.Fatalf("an eight-hour-old reading is %q, want %q", got, view.ReadingStale)
	}
}

// The menu's "last read ... ago" line takes its time from the render.
func TestMenuSaysHowOldAReadingFromBeforeSleepIs(t *testing.T) {
	fetched := sleptThrough(t, time.Now(), 8*time.Hour)
	if got := staleLevelFor(fetched, wallNow(), nil); got != staleRisky {
		t.Fatalf("an eight-hour-old reading has stale level %d, want %d", got, staleRisky)
	}
}

// A window that was below 100% before a sleep and full after it ran out at a
// time nobody saw.
func TestNoRunOutTimeAcrossASleep(t *testing.T) {
	var tr exhaustionTracker
	reset := time.Now().Add(72 * time.Hour)
	before := sleptThrough(t, time.Now(), 8*time.Hour)
	observeReading(&tr, "openai", "account", 80, reset, before)
	observeReading(&tr, "openai", "account", 100, reset, time.Now())
	if at := tr.ranOutAt("openai", windowAt(100, reset), time.Now()); !at.IsZero() {
		t.Fatalf("run-out time %v given for readings eight hours apart", at)
	}
}

func TestNoQuotaAvailableNoticeAcrossASleep(t *testing.T) {
	var watch recoveryWatch
	reset := time.Now().Add(72 * time.Hour)
	identities := map[string]string{"openai": "account"}
	read := func(used float64, at time.Time) []string {
		data := readingAt(used, reset)
		return watch.observe(map[string]*provider.UsageData{"openai": data}, nil, identities, at, 10*time.Minute)
	}
	read(100, sleptThrough(t, time.Now(), 8*time.Hour))
	if got := read(20, time.Now()); len(got) != 0 {
		t.Fatalf("recovery %v reported across an eight-hour sleep", got)
	}
}
