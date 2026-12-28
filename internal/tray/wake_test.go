//go:build tray

package tray

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/status"
)

func TestWakeIsSeenByTheWallClock(t *testing.T) {
	start := time.Now()
	next := start.Add(wakeCheckInterval)
	for _, tc := range []struct {
		name       string
		last, tick time.Time
		want       int
	}{
		{"a tick on time", start, next, 0},
		// The wall clock saw eight hours more than the monotonic clock did.
		{"a night asleep", sleptThrough(t, start, 8*time.Hour), next, 1},
		{"the clock set back", start, start.Round(0).Add(-time.Hour), 0},
	} {
		ticks := make(chan time.Time, 1)
		ticks <- tc.tick
		close(ticks)
		woke := 0
		watchWake(tc.last, ticks, func() { woke++ })
		if woke != tc.want {
			t.Errorf("%s: woke %d times, want %d", tc.name, woke, tc.want)
		}
	}
}

// After a sleep the menu is drawn again at once, and a source left waiting by
// failures before the sleep is asked again.
func TestAfterSleepRedrawsAndAsksAgain(t *testing.T) {
	var fetches atomic.Int32
	stub := resetPollStub{name: "alpha", fetches: &fetches}
	last := &provider.UsageData{Provider: "alpha", FetchedAt: time.Now().Add(-8 * time.Hour),
		Windows: []provider.UsageWindow{{Name: "7d", Utilization: 40, ResetsAt: time.Now().Add(72 * time.Hour)}}}
	r := newResetPollFixture(t, newFakeClock(time.Now()), map[string]*provider.UsageData{"alpha": last}, stub)
	var draws []int32
	r.render = func(map[string]*provider.UsageData, map[string]*status.ProviderStatus) {
		draws = append(draws, fetches.Load())
	}
	s.mu.Lock()
	for range 3 {
		s.failureGate.ShouldSurfaceError("alpha", true)
	}
	s.mu.Unlock()

	r.afterSleep(func() { draws = append(draws, fetches.Load()) })

	if fetches.Load() != 1 {
		t.Fatalf("asked %d times after waking, want once", fetches.Load())
	}
	if len(draws) != 2 || draws[0] != 0 || draws[1] != 1 {
		t.Fatalf("drawn after %v fetches, want at once and again after the answer", draws)
	}
}
