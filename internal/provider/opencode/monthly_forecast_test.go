package opencode

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/forecast"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/view"
)

// A monthly window with a reset 2027-01-15 12:00 UTC, so the month before it is
// 2026-12-15 12:00 UTC: 31 days, not the 30 that a fixed guess would give.
const monthlyReset = "2027-01-15T12:00:00Z"

// monthlyPayload is a service response observed 20 days before the monthly reset:
// the 5-hour window resets in an hour, the weekly one in three days.
func monthlyPayload(reset time.Time) string {
	at := reset.Add(-20 * 24 * time.Hour)
	ms := func(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }
	return servicePayload(`"go":{"rolling":{"percent":10,"limited":false,"resetsAt":` + ms(at.Add(time.Hour)) + `},` +
		`"weekly":{"percent":20,"limited":false,"resetsAt":` + ms(at.Add(72*time.Hour)) + `},` +
		`"monthly":{"percent":30,"limited":false,"resetsAt":` + ms(reset) + `}}`)
}

func monthlyView(t *testing.T) (provider.UsageWindow, view.Snapshot) {
	t.Helper()
	reset, err := time.Parse(time.RFC3339, monthlyReset)
	if err != nil {
		t.Fatal(err)
	}
	at := reset.Add(-20 * 24 * time.Hour) // 11 of 31 days in
	p, _ := serve(t, 200, "application/json", monthlyPayload(reset))
	p.now = func() time.Time { return at }
	data, err := p.FetchUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var monthly provider.UsageWindow
	for _, w := range data.Windows {
		if w.Name == "monthly" {
			monthly = w
		}
	}
	snap := view.Build(view.Inputs{
		MaxReadingAge: time.Hour,
		Results:       map[string]*provider.UsageData{"oc": data},
	}, at)
	return monthly, snap
}

func TestMonthlyWindowIsForecastWithAnAssumedMonth(t *testing.T) {
	monthly, snap := monthlyView(t)
	reset, _ := time.Parse(time.RFC3339, monthlyReset)

	// (a) known length: the calendar month before the reset, marked assumed.
	if want := reset.Sub(reset.AddDate(0, -1, 0)); monthly.Length != want || want != 31*24*time.Hour {
		t.Errorf("monthly length = %v, want the calendar month before the reset (%v)", monthly.Length, want)
	}
	if monthly.LengthUnknown || !monthly.AssumedLength {
		t.Errorf("monthly unknown=%v assumed=%v; want a known length marked assumed", monthly.LengthUnknown, monthly.AssumedLength)
	}
	if forecast.WindowLength(monthly) != monthly.Length {
		t.Errorf("forecast reads length %v, want %v", forecast.WindowLength(monthly), monthly.Length)
	}

	windows := map[string]view.Window{}
	for _, w := range snap.Accounts[0].Windows {
		windows[w.Name] = w
	}
	// (b) an estimate.
	m := windows["monthly"]
	if m.Forecast.State != view.ForecastKnown {
		t.Fatalf("monthly forecast state = %q, want known", m.Forecast.State)
	}
	// (c) the printed words carry the assumed-window basis.
	got := m.ForecastWords()
	if !strings.HasPrefix(got, "est. ") || !strings.HasSuffix(got, " at reset (average since reset, assumes a one-month window)") {
		t.Errorf("monthly words = %q, want est. N%% at reset (average since reset, assumes a one-month window)", got)
	}
	// (d) the weekly line is unchanged.
	if w := windows["7d"].ForecastWords(); !strings.HasSuffix(w, " at reset (average since reset)") {
		t.Errorf("weekly words = %q, want the plain basis", w)
	}
}

// The month before a reset on the 29th to 31st has no same day, so the window
// length is the number of days in the calendar month before the reset's month.
func TestMonthLengthAtMonthEnds(t *testing.T) {
	day := 24 * time.Hour
	for _, c := range []struct {
		reset string
		want  time.Duration
	}{
		{"2027-03-31T12:00:00Z", 28 * day},
		{"2028-03-31T12:00:00Z", 29 * day}, // leap year
		{"2027-01-31T12:00:00Z", 31 * day},
		{"2027-05-31T12:00:00Z", 30 * day},
		{"2027-03-01T00:00:00Z", 28 * day},
		{"2027-01-15T12:00:00Z", 31 * day},
	} {
		reset, err := time.Parse(time.RFC3339, c.reset)
		if err != nil {
			t.Fatal(err)
		}
		if got := monthLength(reset); got != c.want {
			t.Errorf("monthLength(%s) = %v, want %v", c.reset, got, c.want)
		}
	}
}
