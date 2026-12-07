package provider

import (
	"strings"
	"testing"
	"time"
)

func TestAPICreditExpiryScheduleGroupsKnownAndUnknownDates(t *testing.T) {
	now := time.Date(2026, 12, 4, 20, 41, 0, 0, time.UTC)
	first := now.Add(11 * 24 * time.Hour)
	second := now.Add(30 * 24 * time.Hour)
	balance := UsageAPICreditBalance{Currency: "USD", ObservedAt: now.Add(-time.Minute), Grants: []APICreditExpiry{
		{Remaining: 406, ExpiresAt: second},
		{Remaining: 1000},
		{Remaining: 7900, ExpiresAt: first},
		{Remaining: 100, ExpiresAt: first},
		{Remaining: 500, ExpiresAt: now.Add(-time.Second)},
		{Remaining: 0, ExpiresAt: second},
	}}
	schedule := balance.ExpirySchedule(now)
	if schedule.State != "expired_since_check" || !schedule.ObservedAt.Equal(balance.ObservedAt) {
		t.Fatalf("schedule omitted its reading context: %+v", schedule)
	}
	if len(schedule.Groups) != 2 || !schedule.Groups[0].ExpiresAt.Equal(first) || schedule.Groups[0].Remaining != 8000 || schedule.Groups[0].Count != 2 {
		t.Fatalf("first schedule group = %+v", schedule.Groups)
	}
	if !schedule.Groups[1].ExpiresAt.Equal(second) || schedule.Groups[1].Remaining != 406 || schedule.Groups[1].Count != 1 {
		t.Fatalf("second schedule group = %+v", schedule.Groups)
	}
	if schedule.UnknownCount != 1 || schedule.UnknownRemaining != 1000 {
		t.Fatalf("unknown-expiry totals = %+v", schedule)
	}
	expired, expiredCount := schedule.expiredTotals()
	if expired != 500 || expiredCount != 1 {
		t.Fatalf("expired grant totals = %d, %d", expired, expiredCount)
	}
	details := strings.Join(schedule.Details(time.UTC), " | ")
	for _, want := range []string{"$5.00 API credit remaining at last check", "grant expired since that check", "$80.00 API credit remaining", "2 API credit grants expire", "$4.06 API credit remaining", "$10.00 API credit remaining", "1 API credit grant expiry unknown"} {
		if !strings.Contains(details, want) {
			t.Fatalf("details missing %q: %s", want, details)
		}
	}
}

func TestAPICreditBalanceInvalidObservationCannotLookExpiredOrCurrent(t *testing.T) {
	now := time.Date(2026, 12, 4, 20, 41, 0, 0, time.UTC)
	for _, observed := range []time.Time{{}, now.Add(time.Minute)} {
		balance := UsageAPICreditBalance{Currency: "USD", Balance: 1000, ObservedAt: observed,
			Grants: []APICreditExpiry{{Remaining: 1000, ExpiresAt: now.Add(-time.Minute)}}}
		if got := balance.State(now); got != "stale" {
			t.Fatalf("observation %v state = %q", observed, got)
		}
		if schedule := balance.ExpirySchedule(now); len(schedule.Groups)+len(schedule.ExpiredGroups)+schedule.UnknownCount != 0 {
			t.Fatalf("invalid observation emitted a schedule: %+v", schedule)
		}
		if text := balance.Summary(now); strings.Contains(text, "not updated since") {
			t.Fatalf("invalid observation printed a timestamp: %s", text)
		}
	}
}

func TestExpiredAPICreditSummaryExplainsTheKnownExpiredAmount(t *testing.T) {
	now := time.Date(2026, 12, 4, 20, 41, 0, 0, time.UTC)
	observed := now.Add(-31 * time.Minute)
	balance := UsageAPICreditBalance{Name: "OpenAI organization", Currency: "USD", Balance: 9306, ObservedAt: observed,
		Grants: []APICreditExpiry{{Remaining: 7900, ExpiresAt: observed.Add(10 * time.Minute)}, {Remaining: 1406, ExpiresAt: now.Add(24 * time.Hour)}}}
	text := balance.Summary(now)
	for _, want := range []string{"API balance: last checked $93.06 at", "$79.00 in listed grants expired since last check", "Open OpenAI billing"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expired summary missing %q: %s", want, text)
		}
	}
}

func TestStaleAPICreditSummaryKeepsLastKnownBalanceAndNextExpiry(t *testing.T) {
	now := time.Date(2026, 12, 4, 20, 41, 0, 0, time.UTC)
	observed := now.Add(-31 * time.Minute)
	balance := UsageAPICreditBalance{Name: "OpenAI organization", Currency: "USD", Balance: 9306, ObservedAt: observed,
		Grants: []APICreditExpiry{{Remaining: 7900, ExpiresAt: now.Add(11 * 24 * time.Hour)}}}
	text := balance.Summary(now)
	for _, want := range []string{"API balance: last checked $93.06", "next expiry", "not updated since " + shortDate(observed, now), "Open OpenAI billing"} {
		if !strings.Contains(text, want) {
			t.Fatalf("stale summary missing %q: %s", want, text)
		}
	}
}
