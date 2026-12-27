package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

// An agent chooses between accounts by --agent, so an account that could not be
// read must be named there. Plain output already names it.
func TestAgentNamesAccountsWithNoReading(t *testing.T) {
	now := time.Now()
	good := ProviderFormatter{Name: "beta", DisplayName: "Beta", Data: &provider.UsageData{Provider: "beta", FetchedAt: now, Windows: []provider.UsageWindow{
		{Name: "5h", Utilization: 20, Length: 5 * time.Hour, ResetsAt: now.Add(2 * time.Hour)},
	}}}
	source := func(id string, data *provider.UsageData) ProviderFormatter {
		return ProviderFormatter{Name: "alpha:" + id, Family: "alpha", DisplayName: "Alpha", SourceID: id, SourceLabel: id, SourceCount: 3, ExplicitlyEnabled: true, Data: data}
	}
	failed := []ProviderFormatter{
		source("one", &provider.UsageData{Provider: "alpha", FetchedAt: now, IsExpired: true, Error: "login expired"}),
		source("two", &provider.UsageData{Provider: "alpha", FetchedAt: now, Error: "connection failed"}),
		source("three", nil),
	}
	for name, providers := range map[string][]ProviderFormatter{
		"beside a good account": append([]ProviderFormatter{good}, failed...),
		"alone":                 failed,
	} {
		t.Run(name, func(t *testing.T) {
			got := (&MultiProviderOutput{Providers: providers}).AgentSummary()
			for _, want := range []string{"Alpha · one(state=expired", "Alpha · two(state=error", "Alpha · three(state=unavailable"} {
				if !strings.Contains(got, want) {
					t.Errorf("agent output lacks %q: %s", want, got)
				}
			}
			if strings.Contains(got, "Beta(state=") {
				t.Errorf("agent output calls a read account failed: %s", got)
			}
		})
	}
	// --all lists sources the user never set up. Those are not failures.
	unset := &MultiProviderOutput{Providers: []ProviderFormatter{good, {Name: "gamma", DisplayName: "Gamma"}}}
	if got := unset.AgentSummary(); strings.Contains(got, "Gamma") {
		t.Errorf("agent output calls a source that is not set up failed: %s", got)
	}
}

// The status line refreshes some windows of an account and leaves the others.
// A window whose own reading is old must say so in machine output, as plain does.
func TestMachineOutputMarksAWindowOlderThanItsAccount(t *testing.T) {
	now := time.Now()
	output := &MultiProviderOutput{Providers: []ProviderFormatter{{Name: "alpha", DisplayName: "Alpha", Data: &provider.UsageData{
		Provider: "alpha", FetchedAt: now, Windows: []provider.UsageWindow{
			{Name: "5h", Utilization: 10, Length: 5 * time.Hour, ResetsAt: now.Add(2 * time.Hour), ObservedAt: now},
			{Name: "7d", Utilization: 30, Length: 7 * 24 * time.Hour, ResetsAt: now.Add(48 * time.Hour), ObservedAt: now.Add(-45 * time.Minute)},
		},
	}}}}
	if plain := output.Providers[0].FormatPlain(); !strings.Contains(plain, "7d 45m ago") {
		t.Fatalf("control: plain output does not give the window's age: %s", plain)
	}
	agent := output.AgentSummary()
	_, quotas, _ := strings.Cut(agent, "quotas=[")
	fresh, old, ok := strings.Cut(quotas, " | ")
	if !ok || !strings.Contains(old, "status=stale") || !strings.Contains(old, "data=stale") {
		t.Errorf("agent output shows a 45-minute-old window as current: %s", old)
	}
	if !strings.Contains(fresh, "status=on_track") || strings.Contains(fresh, "data=") {
		t.Errorf("agent output marks a current window: %s", fresh)
	}
	raw, err := output.JSON(nil, now)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	windows := jpath(t, doc, "providers", "alpha", "view", "windows").([]any)
	if reading, _ := windows[1].(map[string]any)["reading"].(map[string]any); reading["state"] != "stale" || reading["observed_at"] != now.Add(-45*time.Minute).Format(time.RFC3339) {
		t.Errorf("JSON view does not mark the old window: %v", windows[1])
	}
	if hasKey(windows[0].(map[string]any), "reading") {
		t.Errorf("JSON view marks a current window: %v", windows[0])
	}
}

// A credit grant that arrived beside a failed usage reading does not make the
// account healthy.
func TestCheckFailsWhenOnlyCreditsCouldBeRead(t *testing.T) {
	remaining := 50.0
	grant := []provider.UsageCreditGrant{{Name: "bonus", DisplayName: "Bonus", Currency: "USD", Limit: &remaining, ExpiresAt: time.Now().Add(24 * time.Hour)}}
	benefit := []provider.UsageCreditBenefit{{Name: "Example", Eligibility: "eligible"}}
	for name, tc := range map[string]struct {
		data provider.UsageData
		want int
	}{
		"grant, usage failed":     {provider.UsageData{CreditGrants: grant, Error: "usage unavailable"}, 2},
		"benefit, usage failed":   {provider.UsageData{CreditBenefits: benefit, Error: "usage unavailable"}, 2},
		"benefit, login expired":  {provider.UsageData{CreditBenefits: benefit, IsExpired: true}, 2},
		"grant, nothing failed":   {provider.UsageData{CreditGrants: grant}, 0},
		"benefit, nothing failed": {provider.UsageData{CreditBenefits: benefit}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			data := tc.data
			data.Provider, data.FetchedAt = "alpha", time.Now()
			output := &MultiProviderOutput{Providers: []ProviderFormatter{{Name: "alpha", DisplayName: "Alpha", Data: &data}}}
			if got := statusCheckExitCode(output); got != tc.want {
				t.Errorf("exit = %d, want %d; plain says %q", got, tc.want, output.Providers[0].FormatPlain())
			}
		})
	}
}

// A prepaid balance is the only limit some accounts have.
func TestAgentShowsPrepaidBalances(t *testing.T) {
	balance := func(age time.Duration, failure string) *MultiProviderOutput {
		data := &provider.UsageData{Provider: "alpha", FetchedAt: time.Now().Add(-age), Error: failure, Balances: []provider.UsageBalance{{Name: "credits", DisplayName: "Credits", Total: 10, Used: 10}}}
		if age > 0 {
			data.MarkStale("connection failed")
		}
		return &MultiProviderOutput{Providers: []ProviderFormatter{{Name: "alpha", DisplayName: "Alpha", ExplicitlyEnabled: true, Data: data}}}
	}
	current := balance(0, "")
	if plain := current.Providers[0].FormatPlain(); !strings.Contains(plain, "Credits: 0.00 remaining") {
		t.Fatalf("control: plain = %s", plain)
	}
	if got := current.AgentSummary(); !strings.Contains(got, "balances=[Alpha · Credits remaining=0.00 ") || strings.Contains(got, "data=stale") {
		t.Errorf("agent output leaves out an empty balance: %s", got)
	}
	if got := balance(time.Hour, "").AgentSummary(); !strings.Contains(got, "remaining=0.00") || !strings.Contains(got, "data=stale") {
		t.Errorf("agent output does not mark an old balance: %s", got)
	}
	if got := balance(0, "connection failed").AgentSummary(); strings.Contains(got, "remaining=") {
		t.Errorf("agent output offers the balance of a failed reading: %s", got)
	}
}

// After the clock is set back, a saved reading's time is in the future. It must
// not keep every command from asking again until the clock catches up.
func TestCacheFromTheFutureIsNotServed(t *testing.T) {
	useUsageCacheTestDir(t, time.Second)
	ahead := time.Now().Add(6 * time.Hour)
	saved := &provider.UsageData{Provider: "alpha", FetchedAt: ahead, Windows: []provider.UsageWindow{
		{Name: "7d", Utilization: 12, Length: 7 * 24 * time.Hour, ResetsAt: ahead.Add(24 * time.Hour)},
	}}
	seedSharedCache(t, ahead, map[string]*provider.UsageData{"alpha": saved}, nil)
	stub := cliStubProvider{name: "alpha"}
	registry := provider.NewRegistry()
	if err := registry.Register(stub); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	if servableUsageCache(registry, cfg) != nil {
		t.Error("status answers from a cache dated six hours ahead")
	}
	entry, err := cache.Read()
	if err != nil {
		t.Fatal(err)
	}
	if freshCachedReading(entry, stub, cfg, time.Now()) != nil {
		t.Error("the single-provider command answers from a reading dated six hours ahead")
	}
}
