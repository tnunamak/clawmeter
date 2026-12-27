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
