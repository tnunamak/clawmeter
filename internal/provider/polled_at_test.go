package provider

import (
	"testing"
	"time"
)

// A status-line update that refreshes only the 7-day window must not make a
// 5-hour window observed before its reset look current, and must not count
// as a poll of the provider.
func TestPartialStatuslineUpdateKeepsPerWindowAge(t *testing.T) {
	now := time.Now()
	polled := now.Add(-10 * time.Minute)
	data := &UsageData{
		Provider: "claude", FetchedAt: now.Add(-10 * time.Second),
		Windows: []UsageWindow{
			{Name: "5h", Utilization: 100, ResetsAt: now.Add(-time.Minute), ObservedAt: polled, ObservationSource: "api"},
			{Name: "7d", Utilization: 40, ResetsAt: now.Add(72 * time.Hour), ObservedAt: now.Add(-10 * time.Second), ObservationSource: "statusline"},
		},
	}
	if !data.ResetPassedSinceFetch(now) {
		t.Fatal("5h window observed before its reset was treated as current")
	}
	if got := data.PolledAt(); !got.Equal(polled) {
		t.Fatalf("PolledAt = %s, want the polled window's time %s, not the status-line update", got, polled)
	}
}

// A reading with no window stamps, as most providers write, is polled when it
// was fetched; one with only status-line windows falls back to FetchedAt too.
func TestPolledAtFallsBackToFetchedAt(t *testing.T) {
	now := time.Now()
	plain := &UsageData{FetchedAt: now, Windows: []UsageWindow{{Name: "7d", ResetsAt: now.Add(time.Hour)}}}
	if !plain.PolledAt().Equal(now) {
		t.Fatalf("plain PolledAt = %s, want %s", plain.PolledAt(), now)
	}
	onlyStatusline := &UsageData{FetchedAt: now, Windows: []UsageWindow{{Name: "7d", ObservedAt: now, ObservationSource: "statusline"}}}
	if !onlyStatusline.PolledAt().Equal(now) {
		t.Fatalf("status-line-only PolledAt = %s, want FetchedAt %s", onlyStatusline.PolledAt(), now)
	}
	if plain.ResetPassedSinceFetch(now) {
		t.Fatal("future reset reported as passed")
	}
}
