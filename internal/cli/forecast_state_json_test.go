package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tnunamak/clawmeter/internal/view"
)

// The published v1 forecast enum has no pending value, so machine output reports
// a window whose reset has passed as stale, as the legacy indicator always has.
func TestJSONForecastStateReportsPendingAsStale(t *testing.T) {
	want := map[view.ForecastState]string{
		view.ForecastKnown:   "known",
		view.ForecastWarming: "warming",
		view.ForecastStale:   "stale",
		view.ForecastPending: "stale",
		view.ForecastNone:    "none",
	}
	for state, expected := range want {
		if got := jsonForecastState(state); got != expected {
			t.Errorf("jsonForecastState(%q) = %q, want %q", state, got, expected)
		}
	}
}

// A forecast built on an assumed window length says so in the machine output too,
// next to the estimate; a plain forecast carries no such field.
func TestJSONForecastMarksAnAssumedWindowLength(t *testing.T) {
	known := func(assumed bool) view.Window {
		return view.Window{
			Reset:    view.Reset{Known: true},
			Forecast: view.Forecast{State: view.ForecastKnown, Pct: 278, Assumed: assumed},
		}
	}
	monthly, weekly := known(true), known(false)
	monthly.Name, weekly.Name = "monthly", "7d"
	got := forecastFor(&view.Account{Windows: []view.Window{monthly, weekly}})
	if got == nil {
		t.Fatal("no forecast")
	}
	if !got.Windows["monthly"].WindowLengthAssumed {
		t.Errorf("monthly forecast %+v: want window_length_assumed", got.Windows["monthly"])
	}
	if got.Windows["7d"].WindowLengthAssumed {
		t.Errorf("weekly forecast %+v: must not be marked assumed", got.Windows["7d"])
	}
	raw, err := json.Marshal(got.Windows)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), "window_length_assumed"); n != 1 {
		t.Errorf("json %s has window_length_assumed %d times, want once (omitted when false)", raw, n)
	}
}
