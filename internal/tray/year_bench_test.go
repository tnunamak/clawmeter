package tray

import (
	"fmt"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/view"
)

var yearTrayTooltip string
var yearTrayRows map[string][]string

// BenchmarkYearTrayPresentation measures the pure first-view work with zero
// or twenty invented latest readings. It deliberately does not start the
// native tray, load a person's cache, or poll any real service.
func BenchmarkYearTrayPresentation(b *testing.B) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, n := range []int{0, 20} {
		in := view.Inputs{Results: make(map[string]*provider.UsageData)}
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("fixture-%02d", i)
			in.Results[name] = &provider.UsageData{
				Provider: "fixture", FetchedAt: now,
				Windows: []provider.UsageWindow{{
					Name: "7d", Length: 7 * 24 * time.Hour,
					Utilization: float64(35 + i), ResetsAt: now.Add(4 * 24 * time.Hour),
				}},
			}
		}
		b.Run(fmt.Sprintf("Sources%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				snap := view.Build(in, now)
				yearTrayTooltip = Tooltip(snap, nil)
				yearTrayRows = MenuRows(snap, 8)
			}
		})
	}
}
