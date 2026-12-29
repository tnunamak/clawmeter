package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

func TestAgentAndJSONDistinguishNoReadingFromNoLimits(t *testing.T) {
	now := time.Now()
	out := &MultiProviderOutput{Providers: []ProviderFormatter{
		{Name: "alpha", DisplayName: "Alpha", ExplicitlyEnabled: true},
		{Name: "beta", DisplayName: "Beta", ExplicitlyEnabled: true, Data: &provider.UsageData{Provider: "beta", FetchedAt: now}},
		{Name: "gamma", DisplayName: "Gamma", ExplicitlyEnabled: true, Data: &provider.UsageData{Provider: "gamma", FetchedAt: now.Add(time.Hour)}},
		{Name: "delta", DisplayName: "Delta", ExplicitlyEnabled: true, Data: &provider.UsageData{Provider: "delta", FetchedAt: now, Balances: []provider.UsageBalance{{Name: "credit", DisplayName: "Credits", Total: 10}}}},
		{Name: "epsilon", DisplayName: "Epsilon"},
	}}
	agent := out.buildView(now).agentLine()
	for _, want := range []string{`Alpha(state=unavailable,reason="no reading yet")`, `Beta(state=fresh,reason="no usage reported")`, `Gamma(state=stale,reason="observation time in future")`, "balances=[Delta"} {
		if !strings.Contains(agent, want) {
			t.Errorf("missing %q in %s", want, agent)
		}
	}
	if strings.Contains(agent, "Delta(state=") || strings.Contains(agent, "Epsilon") {
		t.Errorf("unexpected unavailable source: %s", agent)
	}
	raw, err := out.JSON(nil, now)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][2]string{"alpha": {"unavailable", "no reading yet"}, "beta": {"fresh", "no usage reported"}, "gamma": {"stale", "observation time in future"}} {
		reading := jpath(t, doc, "providers", name, "view", "reading").(map[string]any)
		if reading["state"] != want[0] || reading["reason"] != want[1] {
			t.Errorf("%s reading = %v, want %v", name, reading, want)
		}
	}
}

func TestJSONExplainsExpiredWithoutErrorAndFutureWindow(t *testing.T) {
	at := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	out := &MultiProviderOutput{Providers: []ProviderFormatter{
		{Name: "alpha", DisplayName: "Alpha", ExplicitlyEnabled: true, Data: &provider.UsageData{
			Provider: "alpha", IsExpired: true, FetchedAt: at,
		}},
		{Name: "beta", DisplayName: "Beta", ExplicitlyEnabled: true, Data: &provider.UsageData{
			Provider: "beta", FetchedAt: at,
			Windows: []provider.UsageWindow{
				{Name: "5h", Utilization: 20, ResetsAt: at.Add(4 * time.Hour), Length: 5 * time.Hour, ObservedAt: at.Add(time.Hour)},
			},
		}},
	}}
	raw, err := out.JSON(nil, at)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	expired := jpath(t, doc, "providers", "alpha", "view", "reading").(map[string]any)
	if expired["state"] != "expired" || expired["reason"] != "login expired" {
		t.Errorf("expired reading = %v", expired)
	}
	beta := jpath(t, doc, "providers", "beta", "view", "reading").(map[string]any)
	w := jpath(t, doc, "providers", "beta", "view", "windows", 0, "reading").(map[string]any)
	if beta["state"] != "fresh" || w["state"] != "stale" || w["reason"] != "observation time in future" ||
		w["observed_at"] != at.Add(time.Hour).Format(time.RFC3339) {
		t.Errorf("account=%v window=%v", beta, w)
	}
}

func TestColorStatusNamesEmptyQuotaSources(t *testing.T) {
	at := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	out := &MultiProviderOutput{Providers: []ProviderFormatter{
		{Name: "beta", DisplayName: "Beta", ExplicitlyEnabled: true, Data: &provider.UsageData{Provider: "beta", FetchedAt: at}},
		{Name: "gamma", DisplayName: "Gamma", ExplicitlyEnabled: true, Data: &provider.UsageData{Provider: "gamma", FetchedAt: at.Add(time.Hour)}},
	}}
	v := out.buildView(at)
	table := strings.Join(v.colorTable(), "\n")
	for _, want := range []string{"Beta", "Gamma", "no usage reported", "observation time in future"} {
		if !strings.Contains(table, want) {
			t.Errorf("missing %q in %s", want, table)
		}
	}
	for _, key := range []string{"beta", "gamma"} {
		if got := v.summaryTier(key); got != 5 {
			t.Errorf("%s tier=%d; empty reading is not a healthy quota", key, got)
		}
	}
}

func TestCompactStatusLabelsNoncurrentWindow(t *testing.T) {
	at := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		w    provider.UsageWindow
		want string
	}{
		{"future observation", provider.UsageWindow{Name: "5h", Utilization: 20, Length: 5 * time.Hour, ResetsAt: at.Add(4 * time.Hour), ObservedAt: at.Add(time.Hour)}, "forecast stale"},
		{"weekly reset passed", provider.UsageWindow{Name: "7d", Utilization: 100, Length: 7 * 24 * time.Hour, ResetsAt: at.Add(-time.Second), ObservedAt: at}, "forecast pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := &MultiProviderOutput{Providers: []ProviderFormatter{{Name: "beta", DisplayName: "Beta", Data: &provider.UsageData{Provider: "beta", FetchedAt: at, Windows: []provider.UsageWindow{tc.w}}}}}
			line := out.buildView(at).statusLine()
			if strings.Contains(line, "current") || !strings.Contains(line, "last ") || !strings.Contains(line, tc.want) || strings.Contains(line, "out now") {
				t.Errorf("status=%s; want last observed, %s", line, tc.want)
			}
		})
	}
}
