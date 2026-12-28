package tray

import (
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/view"
)

func TestMixedWindowAgeIsVisibleInTray(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	snap := view.Snapshot{At: now, Selected: &view.Target{AccountKey: "sample", Window: "old"}, Accounts: []view.Account{{
		Key: "sample", Label: "Sample", Reading: view.Reading{State: view.ReadingFresh, ObservedAt: now},
		Windows: []view.Window{
			{Name: "new", Code: "A", Used: 10, ObservedAt: now},
			{Name: "old", Code: "B", Used: 99.6, Stale: true, ObservedAt: now.Add(-8 * time.Hour), Forecast: view.Forecast{State: view.ForecastStale}},
		}, Shown: []string{"new", "old"},
	}}}
	rows := MenuRows(snap, 8)["sample"]
	if len(rows) != 2 || strings.Contains(rows[0], "stale window") || !strings.Contains(rows[1], "stale window") {
		t.Fatalf("mixed-age rows = %q", rows)
	}
	if got := Tooltip(snap, nil); !strings.Contains(got, "Last known 99.6% used") || !strings.Contains(got, "Window reading is stale") {
		t.Fatalf("stale selected window tooltip = %q", got)
	}
}

func TestFutureReadingIsNotQuietOrAnAgoTime(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	a := &view.Account{Reading: view.Reading{State: view.ReadingStale, ObservedAt: future}}
	if staleLevelFor(future, now, nil) != staleRisky || staleStatusText(future, now) != "Usage reading time is in the future" || retainedNote(a, now) != " (stale)" {
		t.Fatalf("future reading presented as recent: %v / %q / %q", staleLevelFor(future, now, nil), staleStatusText(future, now), retainedNote(a, now))
	}
}
