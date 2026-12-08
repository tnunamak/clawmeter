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

// benefitBalance is the Dec 7 reading: $79 of $93.06 is the prorated
// subscription benefit grant, which ends with the benefit period.
func benefitBalance(observed time.Time) (UsageAPICreditBalance, UsageCreditBenefit) {
	periodEnd := time.Date(2026, 12, 15, 17, 40, 8, 0, time.UTC)
	january := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	period := int64(20000)
	balance := UsageAPICreditBalance{Pool: "org", Currency: "USD", Balance: 9306, ObservedAt: observed, Grants: []APICreditExpiry{
		{Remaining: 7900, ExpiresAt: periodEnd, Granted: 7900, GrantedAt: time.Date(2026, 12, 3, 20, 59, 30, 0, time.UTC)},
		{Remaining: 406, ExpiresAt: january, Granted: 500, GrantedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		{Remaining: 1000, ExpiresAt: january, Granted: 1000, GrantedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
	}}
	benefit := UsageCreditBenefit{Pool: "org", LinkState: "linked", Eligibility: "ineligible", Currency: "USD", Cadence: "monthly",
		PeriodCredit: &period, ExpiresAt: periodEnd, ObservedAt: observed, LinkObservedAt: observed}
	return balance, benefit
}

func TestBalanceSaysHowMuchIsTheSubscriptionBenefit(t *testing.T) {
	now := time.Date(2026, 12, 7, 23, 47, 0, 0, time.UTC)
	loc := time.FixedZone("CST", -6*60*60)
	tests := []struct {
		name    string
		edit    func(*UsageAPICreditBalance, *UsageCreditBenefit)
		now     time.Time
		summary []string
		details []string
		absent  []string
	}{
		{name: "current", now: now,
			summary: []string{"$93.06 API credits left · $79.00 from your ChatGPT benefit expires "},
			details: []string{"$79.00 ChatGPT benefit credit remaining · grant expires Dec 15, 2026 at 11:40:08 CST", "$14.06 API credit remaining · 2 API credit grants expire"},
			absent:  []string{"next expiry"}},
		{name: "stale", now: now.Add(time.Hour),
			summary: []string{"last checked $93.06 · $79.00 from your ChatGPT benefit expires ", "not updated since"},
			absent:  []string{"next expiry"}},
		{name: "benefit not linked", now: now, edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.LinkState = "unknown" },
			summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "other organization", now: now, edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.Pool = "other" },
			summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "terms withheld", now: now, edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.ExpiresAt = time.Time{} },
			summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "expiry a second off", now: now, edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.ExpiresAt = b.ExpiresAt.Add(time.Second) },
			summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "unclaimed offer terms", now: now, edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.Eligibility = "eligible" },
			summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "grant larger than the period credit", now: now, edit: func(a *UsageAPICreditBalance, _ *UsageCreditBenefit) { a.Grants[0].Granted = 20001 },
			summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "grant older than the period", now: now, edit: func(a *UsageAPICreditBalance, _ *UsageCreditBenefit) {
			a.Grants[0].GrantedAt = a.Grants[0].ExpiresAt.Add(-40 * 24 * time.Hour)
		}, summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "grant time unknown", now: now, edit: func(a *UsageAPICreditBalance, _ *UsageCreditBenefit) { a.Grants[0].GrantedAt = time.Time{} },
			summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "full first period", now: now, edit: func(a *UsageAPICreditBalance, _ *UsageCreditBenefit) {
			a.Grants[0].Granted, a.Grants[0].GrantedAt = 20000, a.Grants[0].ExpiresAt.AddDate(0, -1, 0)
		}, summary: []string{"$79.00 from your ChatGPT benefit expires "}},
		{name: "spent benefit credit", now: now, edit: func(a *UsageAPICreditBalance, _ *UsageCreditBenefit) { a.Grants[0].Remaining = 0 },
			summary: []string{"next expiry "}, absent: []string{"ChatGPT benefit"}},
		{name: "other grant expires sooner", now: now, edit: func(a *UsageAPICreditBalance, _ *UsageCreditBenefit) {
			a.Grants = append(a.Grants, APICreditExpiry{Remaining: 100, ExpiresAt: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)})
		}, summary: []string{"next expiry " + expiryTime(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), now) + " · $79.00 from your ChatGPT benefit expires "}},
		{name: "same instant as another grant", now: now, edit: func(a *UsageAPICreditBalance, _ *UsageCreditBenefit) {
			a.Grants = append(a.Grants, APICreditExpiry{Remaining: 500, ExpiresAt: a.Grants[0].ExpiresAt, Granted: 500, GrantedAt: a.Grants[0].GrantedAt})
		}, summary: []string{"next expiry "}, details: []string{"$84.00 API credit remaining · 2 API credit grants expire Dec 15"},
			absent: []string{"ChatGPT benefit"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			balance, benefit := benefitBalance(now.Add(-time.Minute))
			if tt.edit != nil {
				tt.edit(&balance, &benefit)
			}
			balances := []UsageAPICreditBalance{balance}
			MarkBenefitGrants(balances, []UsageCreditBenefit{benefit})
			summary := balances[0].Summary(tt.now)
			details := strings.Join(balances[0].ExpirySchedule(tt.now).Details(loc), " | ")
			for _, want := range tt.summary {
				if !strings.Contains(summary, want) {
					t.Errorf("summary %q lacks %q", summary, want)
				}
			}
			for _, want := range tt.details {
				if !strings.Contains(details, want) {
					t.Errorf("details %q lack %q", details, want)
				}
			}
			for _, unwanted := range tt.absent {
				if strings.Contains(summary, unwanted) || strings.Contains(details, unwanted) {
					t.Errorf("%q appears in %q | %q", unwanted, summary, details)
				}
			}
		})
	}
}

func TestMarkingBenefitGrantsLeavesTheCallersGrantsAlone(t *testing.T) {
	balance, benefit := benefitBalance(time.Now())
	original := balance.Grants
	balances := []UsageAPICreditBalance{balance}
	MarkBenefitGrants(balances, []UsageCreditBenefit{benefit})
	if original[0].SubscriptionBenefit || !balances[0].Grants[0].SubscriptionBenefit {
		t.Fatalf("marking shared the grant slice: original %+v, marked %+v", original[0], balances[0].Grants[0])
	}
}

// One line says what is left, how much of it is this period's benefit credit,
// and what the next period adds, when the benefit has nothing to act on and
// its reading is as recent as the balance.
func TestBalanceLineSaysTheNextBenefitCredit(t *testing.T) {
	observed := time.Date(2026, 12, 8, 12, 55, 0, 0, time.UTC)
	tests := []struct {
		name string
		edit func(*UsageAPICreditBalance, *UsageCreditBenefit)
		now  time.Time
		want func(UsageAPICreditBalance, UsageCreditBenefit, time.Time) string
	}{
		{name: "current", now: observed.Add(time.Minute),
			want: func(a UsageAPICreditBalance, b UsageCreditBenefit, now time.Time) string {
				return "API balance: $93.06 API credits left · $79.00 from your ChatGPT benefit expires " + expiryTime(b.ExpiresAt, now) + " · next $200.00 expected then"
			}},
		{name: "both read in one visit, now stale", now: observed.Add(6 * time.Hour),
			want: func(a UsageAPICreditBalance, b UsageCreditBenefit, now time.Time) string {
				return "API balance: last checked $93.06 · $79.00 from your ChatGPT benefit expires " + expiryTime(b.ExpiresAt, now) +
					" · next $200.00 expected then · not updated since " + shortDate(observed, now) + " · Open OpenAI billing…"
			}},
		{name: "fresh benefit poll beside a stale balance", now: observed.Add(6 * time.Hour),
			edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) {
				b.ObservedAt, b.LinkObservedAt = observed.Add(6*time.Hour-time.Minute), observed.Add(6*time.Hour-time.Minute)
				b.FreshUntil = observed.Add(7 * time.Hour)
			}},
		{name: "stale benefit read minutes after the balance", now: observed.Add(6 * time.Hour),
			edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) {
				b.ObservedAt, b.LinkObservedAt = observed.Add(3*time.Minute), observed.Add(3*time.Minute)
			}},
		{name: "grant expired since the balance check", now: observed.Add(10 * time.Minute),
			edit: func(a *UsageAPICreditBalance, b *UsageCreditBenefit) {
				a.Grants[1].ExpiresAt = observed.Add(5 * time.Minute)
				b.ObservedAt, b.LinkObservedAt = observed.Add(time.Minute), observed.Add(time.Minute)
			}},
		{name: "benefit grant spent", now: observed.Add(time.Minute),
			edit: func(a *UsageAPICreditBalance, _ *UsageCreditBenefit) { a.Grants[0].Remaining, a.Balance = 0, 1406 },
			want: func(a UsageAPICreditBalance, b UsageCreditBenefit, now time.Time) string {
				return "API balance: $14.06 API credits left · next expiry " + expiryTime(a.Grants[1].ExpiresAt, now) +
					" · next $200.00 ChatGPT benefit credit expected " + expiryTime(b.ExpiresAt, now)
			}},
		{name: "benefit reading older than the balance", now: observed.Add(6 * time.Hour),
			edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) {
				b.ObservedAt, b.LinkObservedAt = observed.Add(-time.Minute), observed.Add(-time.Minute)
			}},
		{name: "other organization", now: observed.Add(time.Minute),
			edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.Pool = "other" }},
		{name: "unclaimed offer", now: observed.Add(time.Minute),
			edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.Eligibility = "eligible" }},
		{name: "not linked", now: observed.Add(time.Minute),
			edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.LinkState = "unlinked" }},
		{name: "period ended", now: time.Date(2026, 12, 15, 17, 40, 8, 0, time.UTC),
			edit: func(a *UsageAPICreditBalance, b *UsageCreditBenefit) {
				a.ObservedAt, b.ObservedAt, b.LinkObservedAt = b.ExpiresAt.Add(-time.Minute), b.ExpiresAt.Add(-time.Minute), b.ExpiresAt.Add(-time.Minute)
			}},
		{name: "terms withheld", now: observed.Add(time.Minute),
			edit: func(_ *UsageAPICreditBalance, b *UsageCreditBenefit) { b.PeriodCredit = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			balance, benefit := benefitBalance(observed)
			if tt.edit != nil {
				tt.edit(&balance, &benefit)
			}
			balances := []UsageAPICreditBalance{balance}
			MarkBenefitGrants(balances, []UsageCreditBenefit{benefit})
			got, ok := balances[0].SummaryWithRenewal(benefit, tt.now)
			if tt.want == nil {
				if ok {
					t.Fatalf("benefit folded into the balance line: %q", got)
				}
				return
			}
			if want := tt.want(balances[0], benefit, tt.now); !ok || got != want {
				t.Fatalf("line = %q (ok %v)\n want %q", got, ok, want)
			}
		})
	}
}

func TestOrganizationHeadingNamesOnlyWhatItCan(t *testing.T) {
	for _, tt := range []struct {
		name          string
		organizations int
		want          string
	}{
		{"Personal", 1, "Personal"},
		{"", 1, ""},
		{UnnamedOpenAIOrganization, 1, ""},
		{"", 2, UnnamedOpenAIOrganization},
	} {
		if got := OrganizationHeading(tt.name, tt.organizations); got != tt.want {
			t.Errorf("OrganizationHeading(%q, %d) = %q, want %q", tt.name, tt.organizations, got, tt.want)
		}
	}
}

// An organization whose schedule has nothing to show doesn't make a lone
// unnamed schedule need a heading.
func TestOrganizationsWithSchedulesCountsWhatIsShown(t *testing.T) {
	now := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	withGrant := UsageAPICreditBalance{Pool: "a", Currency: "USD", Balance: 500, ObservedAt: now,
		Grants: []APICreditExpiry{{Remaining: 500, ExpiresAt: now.Add(24 * time.Hour)}}}
	empty := UsageAPICreditBalance{Pool: "b", Currency: "USD", ObservedAt: now}
	if got := OrganizationsWithSchedules([]UsageAPICreditBalance{withGrant, empty}, now); got != 1 {
		t.Fatalf("schedules shown = %d, want 1", got)
	}
	if got := OrganizationHeading("", OrganizationsWithSchedules([]UsageAPICreditBalance{withGrant, empty}, now)); got != "" {
		t.Fatalf("lone shown schedule heading = %q", got)
	}
}
