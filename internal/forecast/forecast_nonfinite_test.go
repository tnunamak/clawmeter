package forecast

import (
	"math"
	"testing"
	"time"
)

func TestProjectAtRejectsNonfiniteReadingsAndResults(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	for _, tc := range []struct {
		name string
		pct  float64
	}{
		{"NaN reading", math.NaN()},
		{"positive infinity reading", math.Inf(1)},
		{"negative infinity reading", math.Inf(-1)},
		{"finite reading overflows projection", math.MaxFloat64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ProjectAt(tc.pct, now.Add(2*time.Hour), 4*time.Hour, now)
			if want := (Projection{Unknown: true, WillLastToReset: true}); got != want {
				t.Fatalf("projection = %+v, want %+v", got, want)
			}
			if got.Indicator() != "unknown" {
				t.Fatalf("indicator = %q, want unknown", got.Indicator())
			}
		})
	}
}

func TestProjectAtKeepsFiniteOverage(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	got := ProjectAt(130, now.Add(time.Hour), 2*time.Hour, now)
	if got.Unknown || got.ProjectedPct != 260 || got.OnTrack || got.WillLastToReset {
		t.Fatalf("projection = %+v, want a finite 260%% projection from 130%% already used", got)
	}
}

func TestProjectAtNonpositiveElapsedIsUnknown(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	// A short duration has a zero integer minimum, isolating the elapsed check.
	for _, remaining := range []time.Duration{5 * time.Nanosecond, 6 * time.Nanosecond} {
		got := ProjectAt(130, now.Add(remaining), 5*time.Nanosecond, now)
		if want := (Projection{Unknown: true, WillLastToReset: true}); got != want {
			t.Fatalf("projection at %s remaining = %+v, want %+v", remaining, got, want)
		}
	}
}
