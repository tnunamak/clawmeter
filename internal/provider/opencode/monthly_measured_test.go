package opencode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/view"
)

const day = 24 * time.Hour

var measuredBase = time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)

// fetchMonthly fetches once with the monthly window resetting at reset, 20 days
// before it, and returns the monthly window and its forecast words.
func fetchMonthly(t *testing.T, p *Provider, reset time.Time) (provider.UsageWindow, string) {
	t.Helper()
	at := reset.Add(-20 * day)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(monthlyPayload(reset)))
	}))
	defer srv.Close()
	p.baseURL = srv.URL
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
	snap := view.Build(view.Inputs{MaxReadingAge: time.Hour, Results: map[string]*provider.UsageData{"oc": data}}, at)
	for _, w := range snap.Accounts[0].Windows {
		if w.Name == "monthly" {
			return monthly, w.ForecastWords()
		}
	}
	t.Fatal("no monthly window in view")
	return monthly, ""
}

const assumesLabel = "assumes a one-month window"

func wantAssumed(t *testing.T, w provider.UsageWindow, words string, reset time.Time) {
	t.Helper()
	if !w.AssumedLength || w.Length != reset.Sub(reset.AddDate(0, -1, 0)) {
		t.Errorf("length %v assumed=%v; want the assumed calendar month", w.Length, w.AssumedLength)
	}
	if !strings.Contains(words, assumesLabel) {
		t.Errorf("words %q lack the %q label", words, assumesLabel)
	}
}

// (1) one instant: today's behaviour.
func TestOneInstantKeepsAssumedMonth(t *testing.T) {
	p := newTestProvider(t, "http://127.0.0.1:1")
	w, words := fetchMonthly(t, p, measuredBase)
	wantAssumed(t, w, words, measuredBase)
}

// (2) two consecutive instants 30 days apart: the measured gap, no label.
func TestTwoInstantsUseMeasuredGap(t *testing.T) {
	p := newTestProvider(t, "http://127.0.0.1:1")
	fetchMonthly(t, p, measuredBase)
	next := measuredBase.Add(30 * day)
	w, words := fetchMonthly(t, p, next)
	if w.AssumedLength || w.LengthUnknown || w.Length != 30*day {
		t.Errorf("length %v assumed=%v unknown=%v; want measured 30 days", w.Length, w.AssumedLength, w.LengthUnknown)
	}
	if strings.Contains(words, assumesLabel) || !strings.HasPrefix(words, "est. ") {
		t.Errorf("words %q: want an estimate without %q", words, assumesLabel)
	}
}

// (3) a gap outside 25 to 35 days, zero, or backwards is ignored.
func TestOutOfBandGapsAreIgnored(t *testing.T) {
	for name, gap := range map[string]time.Duration{
		"40 days": 40 * day, "10 days": 10 * day, "zero": 0, "backwards": -30 * day,
	} {
		t.Run(name, func(t *testing.T) {
			p := newTestProvider(t, "http://127.0.0.1:1")
			fetchMonthly(t, p, measuredBase)
			next := measuredBase.Add(gap)
			w, words := fetchMonthly(t, p, next)
			wantAssumed(t, w, words, next)
		})
	}
}

// (4) the same instant again, or 30 seconds of jitter, adds nothing: the next
// real reset still measures against the first instant.
func TestSameOrJitteredInstantAddsNothing(t *testing.T) {
	p := newTestProvider(t, "http://127.0.0.1:1")
	fetchMonthly(t, p, measuredBase)
	for _, r := range []time.Time{measuredBase, measuredBase.Add(30 * time.Second), measuredBase.Add(-30 * time.Second)} {
		w, words := fetchMonthly(t, p, r)
		wantAssumed(t, w, words, r)
	}
	w, _ := fetchMonthly(t, p, measuredBase.Add(31*day))
	if w.AssumedLength || w.Length != 31*day {
		t.Errorf("length %v assumed=%v; want measured 31 days from the first instant", w.Length, w.AssumedLength)
	}
}

// (5) a failed fetch keeps the stored instants.
func TestFailedFetchKeepsInstants(t *testing.T) {
	p := newTestProvider(t, "http://127.0.0.1:1")
	fetchMonthly(t, p, measuredBase)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer bad.Close()
	p.baseURL = bad.URL
	if _, err := p.FetchUsage(context.Background()); err == nil {
		t.Fatal("want a failed fetch")
	}
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(servicePayload(`"go":null`)))
	}))
	defer empty.Close()
	p.baseURL = empty.URL
	_, _ = p.FetchUsage(context.Background())
	w, _ := fetchMonthly(t, p, measuredBase.Add(30*day))
	if w.AssumedLength || w.Length != 30*day {
		t.Errorf("length %v assumed=%v; want measured 30 days after failures", w.Length, w.AssumedLength)
	}
}

// (6) the answer survives a reload from disk by a new provider.
func TestInstantsPersistAcrossProviders(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state", "resets.json")
	a := newTestProvider(t, "http://127.0.0.1:1")
	a.resetsFile = file
	fetchMonthly(t, a, measuredBase)
	b := newTestProvider(t, "http://127.0.0.1:1")
	b.resetsFile = file
	w, words := fetchMonthly(t, b, measuredBase.Add(30*day))
	if w.AssumedLength || w.Length != 30*day || strings.Contains(words, assumesLabel) {
		t.Errorf("reloaded: length %v assumed=%v words %q; want measured 30 days", w.Length, w.AssumedLength, words)
	}
}

// A backwards reset is not stored, so the next forward reset still measures
// against the real latest instant.
func TestBackwardsResetIsNotStored(t *testing.T) {
	p := newTestProvider(t, "http://127.0.0.1:1")
	fetchMonthly(t, p, measuredBase)
	fetchMonthly(t, p, measuredBase.Add(-30*day))
	w, _ := fetchMonthly(t, p, measuredBase.Add(31*day))
	if w.AssumedLength || w.Length != 31*day {
		t.Errorf("length %v assumed=%v; want measured 31 days", w.Length, w.AssumedLength)
	}
}

// (7) a provider that now reports a reset EARLIER than the latest stored one has
// moved the billing date: the stored gap is about another window, so the forecast
// goes back to the assumed month until the reset is steady again.
func TestAnEarlierResetKeepsTheAssumedMonth(t *testing.T) {
	p := newTestProvider(t, "http://127.0.0.1:1")
	fetchMonthly(t, p, measuredBase)
	fetchMonthly(t, p, measuredBase.Add(30*day))
	moved := measuredBase.Add(21 * day)
	w, words := fetchMonthly(t, p, moved)
	wantAssumed(t, w, words, moved)
	// the original reset comes back: the measured gap applies again
	w, _ = fetchMonthly(t, p, measuredBase.Add(30*day))
	if w.AssumedLength || w.Length != 30*day {
		t.Errorf("length %v assumed=%v; want the measured 30 days once the reset is back", w.Length, w.AssumedLength)
	}
}
