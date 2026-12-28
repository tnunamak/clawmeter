package contract

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/cli"
	"github.com/tnunamak/clawmeter/internal/provider"
)

// Real serializers, with only invented readings. No provider fetches or
// credential discovery: these cases test the externally visible output shape.
func TestMachineStatusMatrix(t *testing.T) {
	now := time.Now().UTC()
	schema := compileSchema(t, "status-v1.schema.json")
	reading := func(used float64, reset time.Time) *provider.UsageData {
		return &provider.UsageData{Provider: "fixture", FetchedAt: now, Windows: []provider.UsageWindow{{Name: "7d", Length: 7 * 24 * time.Hour, Utilization: used, ResetsAt: reset}}}
	}
	stale := reading(15, now.Add(3*24*time.Hour))
	stale.FetchedAt = now.Add(-45 * time.Minute)
	stale.Stale = true
	failed := &provider.UsageData{Provider: "fixture", FetchedAt: now, Error: "connection failed"}
	credits := &provider.UsageData{Provider: "fixture", FetchedAt: now, Balances: []provider.UsageBalance{{Name: "fixture balance", Remaining: 3, Total: 5, Used: 2}}}
	noUsage := &provider.UsageData{Provider: "fixture", FetchedAt: now}
	one := func(data *provider.UsageData) cli.ProviderFormatter {
		return cli.ProviderFormatter{Name: "fixture", Family: "fixture", SourceID: "default", DisplayName: "Fixture", SourceCount: 1, ExplicitlyEnabled: true, Data: data}
	}
	for _, tc := range []struct {
		name                                string
		data                                *provider.UsageData
		reading, forecast, exhausted, agent string
	}{
		{"no reading", nil, "unavailable", "", "", "state=unavailable"},
		{"fresh", reading(15, now.Add(3*24*time.Hour)), "fresh", "known", "lasts", "forecast_basis=average_since_reset"},
		{"stale", stale, "stale", "known", "", "data=stale"},
		{"failed", failed, "error", "", "", "state=error"},
		{"over limit", reading(110, now.Add(3*24*time.Hour)), "fresh", "known", "out", "runs_out=now"},
		{"credits only", credits, "fresh", "", "", "balances=["},
		{"no usage", noUsage, "fresh", "", "", "reason=\"no usage reported\""},
		{"reset passed", reading(80, now.Add(-time.Second)), "fresh", "stale", "unknown", "projected_at_reset=unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &cli.MultiProviderOutput{Providers: []cli.ProviderFormatter{one(tc.data)}}
			encoded, err := m.JSON(nil, now)
			if err != nil {
				t.Fatal(err)
			}
			doc := statusCoverageDocument(t, encoded)
			if err := schema.Validate(doc); err != nil {
				t.Fatalf("schema: %v\n%s", err, encoded)
			}
			var got cli.JSONOutput
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatal(err)
			}
			p := got.Providers["fixture"]
			if p == nil || p.View == nil || p.View.Reading.State != tc.reading {
				t.Fatalf("reading: %s", encoded)
			}
			if (p.Usage == nil) != (tc.data == nil) {
				t.Fatalf("usage presence: %s", encoded)
			}
			if tc.forecast != "" {
				w := p.View.Windows[0]
				if w.Forecast.State != tc.forecast || (tc.exhausted != "" && w.Exhaustion.State != tc.exhausted) {
					t.Fatalf("window states: %+v", w)
				}
				if (w.Forecast.Pct != nil) != (tc.forecast == "known") {
					t.Fatalf("pace number presence: %+v", w.Forecast)
				}
				if tc.name == "reset passed" && p.Forecast.Windows["7d"].Indicator != "stale" {
					t.Fatal("legacy pending indicator changed")
				}
			}
			if tc.agent != "" && !strings.Contains(m.AgentSummary(), tc.agent) {
				t.Errorf("agent lacks %q: %s", tc.agent, m.AgentSummary())
			}
		})
	}
	// Source-array order is ID order; view.accounts uses display order.
	var many cli.MultiProviderOutput
	var wantIDs, wantView []string
	for i := 19; i >= 0; i-- {
		id := fmt.Sprintf("source-%02d", i)
		pf := one(reading(float64(i+1), now.Add(3*24*time.Hour)))
		pf.Name = "fixture:" + id
		pf.SourceID = id
		pf.SourceLabel = fmt.Sprintf("Label-%02d", 19-i)
		pf.SourceCount = 20
		many.Providers = append(many.Providers, pf)
		wantView = append(wantView, pf.Name)
	}
	for i := 0; i < 20; i++ {
		wantIDs = append(wantIDs, fmt.Sprintf("source-%02d", i))
	}
	encoded, err := many.JSON(nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(statusCoverageDocument(t, encoded)); err != nil {
		t.Fatal(err)
	}
	var result cli.JSONOutput
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	family := result.Providers["fixture"]
	var ids []string
	for _, source := range family.Sources {
		ids = append(ids, source.Source.ID)
		if source.Usage == nil || source.View == nil {
			t.Fatal("lost individual source")
		}
	}
	if family.Usage != nil || family.View != nil || !reflect.DeepEqual(ids, wantIDs) || !reflect.DeepEqual(result.View.Accounts, wantView) {
		t.Fatalf("twenty-source shape/order: %s", encoded)
	}
	if result.View.Worst == nil || result.View.Worst.Account != "fixture:source-19" {
		t.Fatalf("worst is not separate from display order: %+v", result.View.Worst)
	}
}
