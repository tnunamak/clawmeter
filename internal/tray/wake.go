//go:build tray

package tray

import (
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

const (
	// wakeCheckInterval is how often the tray looks for a pause in its own ticks.
	wakeCheckInterval = 20 * time.Second
	// wakeGap is the pause, by the wall clock, that means the computer slept.
	wakeGap = time.Minute
)

// watchWake calls woke after the computer slept. Tickers and timers follow
// Go's monotonic clock, which stops during sleep on Linux and macOS, so a pause
// shows only in the wall clock time between two ticks.
func watchWake(last time.Time, ticks <-chan time.Time, woke func()) {
	for now := range ticks {
		if now.Round(0).Sub(last.Round(0)) > wakeGap {
			woke()
		}
		last = now
	}
}

// afterSleep redraws and polls once the computer is awake again. The redraw
// comes first: the poll can take half a minute, and the menu holds text from
// before the sleep. Failures from before the sleep say nothing about the
// network now, so no source is left waiting on them.
func (r *usageRefresher) afterSleep(redraw func()) {
	redraw()
	r.mu.Lock()
	defer r.mu.Unlock()
	s.mu.Lock()
	s.failureGate = provider.NewFailureGate()
	s.mu.Unlock()
	r.run(false, nil)
}
