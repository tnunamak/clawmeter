package view

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

// This measures accuracy, not a statistical confidence interval. The shown
// range accounts for reading precision; future work may depart from the rate.
func TestForecastSyntheticWeeks(t *testing.T) {
	const weeks = 12
	poll := config.PollInterval(config.MinimumPollIntervalSeconds)
	const week = 7 * 24 * time.Hour
	const day = 24 * time.Hour
	steps := int(week / poll)
	stepsDay := int(day / poll)
	patterns := []string{"steady", "workdays", "bursts", "asleep", "reset", "whole", "half", "clock"}
	type score struct {
		hits, ranges, estimates, absent int
		absError                        float64
	}
	for _, pattern := range patterns {
		var daily [7]score
		for n := 0; n < weeks; n++ {
			rng := rand.New(rand.NewSource(int64(269 + n)))
			end := 30 + 60*rng.Float64()
			if pattern == "whole" {
				end = 1 + 30*rng.Float64()
			}
			if pattern == "half" {
				end /= 2
			}
			// A separate true-use trace, not a forecast-generated target.
			weights := make([]float64, steps)
			var total float64
			for i := range weights {
				weight := 1.0
				switch pattern {
				case "workdays":
					if i/stepsDay >= 5 {
						weight = 0
					}
				case "bursts":
					if (i/12)%24 != n%24 {
						weight = 0
					} else {
						weight = 1 + 4*rng.Float64()
					}
				}
				weights[i] = weight
				total += weight
			}
			start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * week)
			var used float64
			for i, weight := range weights {
				dayScore := &daily[i/stepsDay]
				length, reset, truth := week, start.Add(week), end
				if pattern == "reset" {
					length = week / 2
					truth = end / 2
					if i < steps/2 {
						reset = start.Add(length)
					} else if i == steps/2 {
						used = 0
					}
				}
				used += weight * end / total
				if pattern == "asleep" && i/stepsDay >= 2 && i/stepsDay < 4 {
					dayScore.absent++
					continue
				}
				observed := start.Add(time.Duration(i+1) * poll)
				if pattern == "clock" && i >= steps/2 {
					observed = observed.In(time.FixedZone("fixture-clock", 3600))
				}
				// A reading at its reset belongs to the old window; the next poll starts fresh.
				if !observed.Before(reset) {
					dayScore.absent++
					continue
				}
				reported := math.Round(used)
				w := buildWindow(Inputs{}, "fixture", provider.UsageWindow{Name: "fixture", Length: length, Utilization: reported, ResetsAt: reset}, true, true, observed, observed)
				if w.Forecast.State != ForecastKnown {
					dayScore.absent++
					continue
				}
				dayScore.estimates++
				dayScore.absError += math.Abs(w.Forecast.Pct - truth)
				if words := w.ForecastRangePercent(); words != "" {
					var low, high float64
					if _, err := fmt.Sscanf(words, "%f to %f%%", &low, &high); err != nil {
						t.Fatal(err)
					}
					dayScore.ranges++
					if low <= truth+1e-9 && high >= truth-1e-9 {
						dayScore.hits++
					}
				}
			}
		}
		cells := make([]string, 0, 7)
		for d, s := range daily {
			coverage, mae := "-", "-"
			if s.ranges > 0 {
				coverage = fmt.Sprintf("%.1f", 100*float64(s.hits)/float64(s.ranges))
			}
			if s.estimates > 0 {
				mae = fmt.Sprintf("%.2f", s.absError/float64(s.estimates))
			}
			cells = append(cells, fmt.Sprintf("D%d %s%%/%s (%d/%d,%d missing)", d+1, coverage, mae, s.ranges, s.estimates, s.absent))
			// With constant true use, the range for a rounded reading must contain the end.
			if pattern == "whole" {
				if d < 2 && s.ranges != s.estimates {
					t.Errorf("%s day %d: only %d/%d early estimates show a range", pattern, d+1, s.ranges, s.estimates)
				}
				if s.hits != s.ranges {
					t.Errorf("%s day %d: only %d/%d ranges contain the end", pattern, d+1, s.hits, s.ranges)
				}
			}
		}
		t.Logf("%s | %s", pattern, strings.Join(cells, " | "))
	}
}

func TestZeroRangePresentation(t *testing.T) {
	at := time.Date(2026, 1, 6, 0, 0, 0, 0, time.UTC)
	w := buildWindow(Inputs{}, "fixture", provider.UsageWindow{Name: "7d", Length: 7 * 24 * time.Hour, ResetsAt: at.Add(6 * 24 * time.Hour)}, true, true, at, at)
	if got := w.ForecastRangePercent(); got != "0 to 4%" {
		t.Fatalf("zero range: %q", got)
	}
	if got := w.ForecastWords(); got != "est. 0% at reset (average since reset)" {
		t.Fatalf("compact forecast changed: %q", got)
	}
}
