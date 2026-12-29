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

func TestSavedReadingClockRollbackAcrossSurfaces(t *testing.T) {
	at := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	data := &provider.UsageData{Provider: "alpha", FetchedAt: at, Windows: []provider.UsageWindow{
		{Name: "5h", Utilization: 10, Length: 5 * time.Hour, ResetsAt: at.Add(4 * time.Hour), ObservedAt: at},
	}}
	entry := &cache.Entry{FetchedAt: at, ProviderData: map[string]*provider.UsageData{"alpha": data}}
	registry := provider.NewRegistry()
	if err := registry.Register(cliStubProvider{name: "alpha"}); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	for _, step := range []struct {
		name  string
		now   time.Time
		stale bool
	}{
		{"before", at, false}, {"back", at.Add(-time.Hour), true}, {"forward", at, false},
	} {
		t.Run(step.name, func(t *testing.T) {
			output := buildOutputFromCache(registry, cfg, entry, step.now)
			v := output.buildView(step.now)
			line := v.statusLine()
			table := strings.Join(v.colorTable(), "\n")
			agent := v.agentLine()
			for name, text := range map[string]string{"bar": line, "table": table, "agent": agent} {
				if strings.Contains(text, "stale") != step.stale {
					t.Errorf("%s = %q, stale=%v", name, text, step.stale)
				}
			}
			raw, err := v.jsonDocument(entry, step.now)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err = json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			wantState, wantForecast := "fresh", "known"
			if step.stale {
				wantState, wantForecast = "stale", "stale"
			}
			reading := jpath(t, doc, "providers", "alpha", "view", "reading").(map[string]any)
			forecast := jpath(t, doc, "providers", "alpha", "view", "windows", 0, "forecast").(map[string]any)
			if reading["state"] != wantState || forecast["state"] != wantForecast {
				t.Errorf("reading=%v forecast=%v", reading, forecast)
			}
			if data.Stale || !data.FetchedAt.Equal(at) {
				t.Fatal("render mutated saved data")
			}
		})
	}
}
