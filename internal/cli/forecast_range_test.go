package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/meter"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/tray"
)

func TestLongForecastRangeOnly(t *testing.T) {
	now := time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)
	data := &provider.UsageData{Provider: "claude", FetchedAt: now, Windows: []provider.UsageWindow{{Name: "7d", Utilization: 12, ResetsAt: now.Add(148 * time.Hour)}}}
	output := MultiProviderOutput{Providers: []ProviderFormatter{{Name: "claude", Display: "Fixture", Data: data}}}
	v := output.buildView(now)
	plain, table := v.plainLine(0), strings.Join(v.colorTable(), "\n")
	if !strings.Contains(plain, "est. 97 to 105% at reset (average since reset)") || !strings.Contains(table, "97 to 105%") {
		t.Errorf("early long output lacks range: plain=%q table=%q", plain, table)
	}
	for name, tc := range map[string]struct{ got, want string }{
		"tray":       {strings.Join(tray.MenuRows(v.snap, 8)["claude"], "\n"), "7d    █┃▒▒▒▒▒▒▒▒▒    \u200712% used    100.8% at reset    resets in 6d 4h    runs out in 6d 2h; forecasts: average since reset"},
		"statusline": {v.statusLine(), "CM! Fixture 7d est. 100.8% (average since reset) reset 6d4h out 6d2h"},
		"agent":      {v.agentLine(), "Quota: worst=Fixture 7d; current=12%; projected_at_reset=100.8%; reset_in_seconds=532800; reset_in=6d4h; status=at_risk; forecast_basis=average_since_reset; runs_out_in_seconds=528000; runs_out_in=6d2h; runs_out_early_by_seconds=4800; runs_out_early_by=1h20m; quotas=[Fixture 7d(current=12%,projected_at_reset=100.8%,reset_in=6d4h,status=at_risk,forecast_basis=average_since_reset,runs_out_in_seconds=528000,runs_out_in=6d2h,runs_out_early_by_seconds=4800,runs_out_early_by=1h20m)]."},
	} {
		if tc.got != tc.want {
			t.Errorf("%s changed from baseline: got %q want %q", name, tc.got, tc.want)
		}
	}
	layout := newTableLayout()
	for _, e := range v.entries {
		layout.provider = max(layout.provider, cellWidth(v.display(e.key)))
		for _, row := range shownRows(v.account(e.key)) {
			layout.fit(rowCells(row))
		}
	}
	width := cellWidth(layout.line(tableHeader, meter.BarCells+1, nil))
	if narrow := strings.Join(v.colorTableWidth(width), "\n"); strings.Contains(narrow, "97 to 105%") || !strings.Contains(narrow, "100.8%") {
		t.Errorf("table at single-forecast width widened: %q", narrow)
	}
	if wide := strings.Join(v.colorTableWidth(width+8), "\n"); !strings.Contains(wide, "97 to 105%") {
		t.Errorf("table with room lost range: %q", wide)
	}
	data.Windows[0].ResetsAt = now.Add(100 * time.Hour)
	v = output.buildView(now)
	if plain := v.plainLine(0); !strings.Contains(plain, "est. 30% at reset") || strings.Contains(plain, " to ") {
		t.Errorf("later forecast is not a single number: %q", plain)
	}
}
