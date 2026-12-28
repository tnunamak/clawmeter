package cli

import (
	"fmt"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

var yearStatusLines []string
var yearAgentLine string

// BenchmarkYearStatusPresentation times the ordinary status and agent output
// renderers with no sources and with twenty invented latest readings.
// It does not run the CLI's fetch/cache/history-write path or contact providers.
func BenchmarkYearStatusPresentation(b *testing.B) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, n := range []int{0, 20} {
		out := &MultiProviderOutput{PollInterval: 60}
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("fixture-%02d", i)
			out.Providers = append(out.Providers, ProviderFormatter{
				Name: name, Display: name, DisplayName: name,
				Data: &provider.UsageData{
					Provider: "fixture", FetchedAt: now,
					Windows: []provider.UsageWindow{{
						Name: "7d", Length: 7 * 24 * time.Hour,
						Utilization: float64(35 + i), ResetsAt: now.Add(4 * 24 * time.Hour),
					}},
				},
			})
		}
		b.Run(fmt.Sprintf("Sources%d/Status", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				yearStatusLines = out.buildView(now).colorTableWidth(120)
			}
		})
		b.Run(fmt.Sprintf("Sources%d/Agent", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				yearAgentLine = out.buildView(now).agentLine()
			}
		})
	}
}
