package provider

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// A status-line update that refreshes only the 7-day window must not make a
// 5-hour window observed before its reset look current, and must not count
// as a poll of the provider.
func TestPartialStatuslineUpdateKeepsPerWindowAge(t *testing.T) {
	now := time.Now()
	polled := now.Add(-3 * time.Minute)
	data := &UsageData{
		Provider: "claude", FetchedAt: now.Add(-10 * time.Second), PolledAt: polled,
		Windows: []UsageWindow{
			{Name: "5h", Utilization: 100, ResetsAt: now.Add(-time.Minute), ObservedAt: polled, ObservationSource: "api"},
			{Name: "7d", Utilization: 40, ResetsAt: now.Add(72 * time.Hour), ObservedAt: now.Add(-10 * time.Second), ObservationSource: "statusline"},
		},
	}
	if !data.ResetPassedSinceFetch(now) {
		t.Fatal("5h window observed before its reset was treated as current")
	}
	if got := data.LastPolled(); !got.Equal(polled) {
		t.Fatalf("LastPolled = %s, want the poll time %s, not the status-line update", got, polled)
	}
}

// A poll whose extra-usage window is stamped at the response, after the
// subscription windows stamped at the request start, still counts the
// subscription windows as part of that poll.
func TestResetCheckCountsWindowsStampedDuringThePoll(t *testing.T) {
	now := time.Now()
	start := now.Add(-2 * time.Minute)
	data := &UsageData{
		Provider: "claude", FetchedAt: start.Add(3 * time.Second), PolledAt: start,
		Windows: []UsageWindow{
			{Name: "5h", Utilization: 100, ResetsAt: now.Add(-time.Minute), ObservedAt: start, ObservationSource: "api"},
			{Name: "Extra usage", Utilization: 10},
		},
	}
	if !data.ResetPassedSinceFetch(now) {
		t.Fatal("a window from the last poll whose reset passed was treated as current")
	}
}

// A window the last poll did not return, kept only by a merge, cannot be
// refreshed by polling again, so its passed reset must not trigger a poll on
// every run. This holds when the poll returned only credit grants too, and
// when the kept window was observed only seconds before that poll.
func TestResetCheckIgnoresWindowsTheLastPollOmitted(t *testing.T) {
	now := time.Now()
	poll := now.Add(-time.Minute)
	data := &UsageData{
		Provider: "claude", FetchedAt: poll.Add(time.Second), PolledAt: poll,
		Windows: []UsageWindow{
			{Name: "5h", Utilization: 100, ResetsAt: poll.Add(-time.Second), ObservedAt: poll.Add(-11 * time.Second), ObservationSource: "api"},
		},
	}
	if data.ResetPassedSinceFetch(now) {
		t.Fatal("a window the last poll omitted made the reading look pre-reset")
	}
	if got := data.LastPolled(); !got.Equal(now.Add(-time.Minute)) {
		t.Fatalf("LastPolled = %s, want the last successful poll", got)
	}
}

// Legacy API-only readings without a poll stamp fall back to FetchedAt.
func TestLastPolledFallsBackToFetchedAt(t *testing.T) {
	now := time.Now()
	plain := &UsageData{FetchedAt: now}
	if !plain.LastPolled().Equal(now) {
		t.Fatalf("LastPolled = %s, want FetchedAt %s", plain.LastPolled(), now)
	}
}

type polledStub struct{ data *UsageData }

func (p polledStub) Name() string         { return "polledstub" }
func (p polledStub) DisplayName() string  { return "polledstub" }
func (p polledStub) Description() string  { return "" }
func (p polledStub) DashboardURL() string { return "" }
func (p polledStub) IsConfigured() bool   { return true }
func (p polledStub) FetchUsage(context.Context) (*UsageData, error) {
	return p.data, nil
}

// A successful fetch is stamped with the time its request started, and the
// stamp survives the cache's JSON round trip.
func TestFetchSourceStampsPolledAt(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	before := time.Now()
	data, err := FetchSource(context.Background(), polledStub{data: &UsageData{Provider: "polledstub", FetchedAt: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	if data.PolledAt.Before(before) || data.PolledAt.After(time.Now()) {
		t.Fatalf("PolledAt = %s, want the request start", data.PolledAt)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var back UsageData
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !back.PolledAt.Equal(data.PolledAt) {
		t.Fatalf("PolledAt after JSON = %s, want %s", back.PolledAt, data.PolledAt)
	}
}

func TestStatuslineOnlyClaudeReadingWasNeverPolled(t *testing.T) {
	now := time.Now().UTC()
	data := &UsageData{Provider: "claude", FetchedAt: now, Windows: []UsageWindow{
		{Name: "5h", ObservationSource: "statusline", ObservedAt: now, ResetsAt: now.Add(time.Hour)},
	}}
	if got := data.LastPolled(); !got.IsZero() {
		t.Fatalf("statusline-only LastPolled = %s, want zero", got)
	}
}
