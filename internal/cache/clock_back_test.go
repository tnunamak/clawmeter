package cache

import (
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

// After the clock is set back, the saved window's time is in the future. A poll
// made now replaces it.
func TestClaudeFetchReplacesAWindowFromTheFuture(t *testing.T) {
	now := time.Now()
	reset := now.Add(48 * time.Hour)
	reading := func(at time.Time, used float64) *provider.UsageData {
		return &provider.UsageData{Provider: "claude", FetchedAt: at, PolledAt: at, Windows: []provider.UsageWindow{
			{Name: "7d All", Utilization: used, ResetsAt: reset, ObservedAt: at, ObservationSource: "api"},
		}}
	}
	got := mergeClaudeFetch(reading(now.Add(6*time.Hour), 12), reading(now, 95))
	if got.Windows[0].Utilization != 95 || !got.FetchedAt.Equal(now) {
		t.Fatalf("after a poll that found 95%%: %v%%, dated %v ahead", got.Windows[0].Utilization, got.FetchedAt.Sub(now))
	}
	// A status-line window that is newer than the poll, but not ahead of the clock, stays.
	got = mergeClaudeFetch(reading(now.Add(-time.Second), 40), reading(now.Add(-time.Minute), 30))
	if got.Windows[0].Utilization != 40 {
		t.Fatalf("a newer saved window was lost: %v%%", got.Windows[0].Utilization)
	}
}
