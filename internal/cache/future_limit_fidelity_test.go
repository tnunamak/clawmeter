package cache

import (
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

func TestFutureProviderReadingIsStale(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	entry := Entry{FetchedAt: now, ProviderData: map[string]*provider.UsageData{"alpha": {FetchedAt: now.Add(time.Nanosecond)}}}
	if !entry.IsProviderStale("alpha", time.Minute, now) {
		t.Fatal("future provider reading reported fresh")
	}
	entry.FetchedAt = now.Add(time.Hour)
	if !entry.IsProviderStale("legacy", time.Minute, now) {
		t.Fatal("future aggregate fallback reported fresh")
	}
}

func TestClaudeFetchDropsAbsentFutureWindow(t *testing.T) {
	now := time.Now()
	prior := &provider.UsageData{Provider: "claude", FetchedAt: now.Add(time.Hour), Windows: []provider.UsageWindow{
		{Name: "7d All", Utilization: 12, ObservedAt: now.Add(time.Hour), ObservationSource: "api"},
	}}
	newRead := &provider.UsageData{Provider: "claude", FetchedAt: now, Windows: []provider.UsageWindow{{Name: "5h", Utilization: 80, ObservedAt: now, ObservationSource: "api"}}}
	got := mergeClaudeFetch(prior, newRead)
	if len(got.Windows) != 1 || findWindow(got.Windows, "7d All") >= 0 || !got.FetchedAt.Equal(now) {
		t.Fatalf("future absent window wasn't discarded: %+v, time %v", got.Windows, got.FetchedAt)
	}
	prior.FetchedAt = now.Add(-time.Minute)
	prior.Windows[0].ObservedAt = prior.FetchedAt
	got = mergeClaudeFetch(prior, newRead)
	if len(got.Windows) != 2 || findWindow(got.Windows, "7d All") < 0 || !got.FetchedAt.Equal(now) {
		t.Fatalf("valid absent saved window was lost: %+v", got.Windows)
	}
}
