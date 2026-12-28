package forecast

import (
	"math"
	"testing"
	"time"
)

func TestWholePercentRange(t *testing.T) {
	for _, tc := range []struct {
		name            string
		used            float64
		length, elapsed time.Duration
		low, high       float64
		ok              bool
	}{
		{"weekly early", 12, 168 * time.Hour, 20 * time.Hour, 96.6, 105, true},
		{"just above step 3", 1, 168 * time.Hour, 56*time.Hour - time.Second, 1.50000744051, 4.50002232154, true},
		{"equal step 3", 12, 168 * time.Hour, 56 * time.Hour, 0, 0, false},
		{"just below step 3", 12, 168 * time.Hour, 56*time.Hour + time.Second, 0, 0, false},
		{"five hours", 20, 5 * time.Hour, time.Hour, 97.5, 102.5, true},
		{"zero", 0, 5 * time.Hour, time.Hour, 0, 2.5, true},
		{"negative", -1, 5 * time.Hour, time.Hour, 0, 0, false},
		{"at limit", 100, 5 * time.Hour, time.Hour, 0, 0, false},
		{"over limit", 105, 5 * time.Hour, time.Hour, 0, 0, false},
		{"fraction", 20.25, 5 * time.Hour, time.Hour, 0, 0, false},
		{"no length", 20, 0, time.Hour, 0, 0, false},
		{"warming", 20, 5 * time.Hour, time.Minute, 0, 0, false},
		{"nonfinite", math.NaN(), 5 * time.Hour, time.Hour, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			low, high, ok := WholePercentRange(tc.used, tc.length, tc.elapsed)
			if ok != tc.ok || math.Abs(low-tc.low) > 1e-5 || math.Abs(high-tc.high) > 1e-5 || ok && low < tc.used {
				t.Fatalf("range = (%v,%v,%v), want (%v,%v,%v)", low, high, ok, tc.low, tc.high, tc.ok)
			}
		})
	}
}

func TestPercentRangeRoundsOutward(t *testing.T) {
	for _, tc := range []struct {
		low, high float64
		want      string
	}{
		{96.6, 105, "96 to 105%"},
		{99.996, 104.004, "99 to 105%"},
		{89.4, 92.6, "89 to 93%"},
		{41.99999999, 51.00000001, "42 to 51%"},
	} {
		if got := PercentRange(tc.low, tc.high); got != tc.want {
			t.Errorf("PercentRange(%v, %v) = %q, want %q", tc.low, tc.high, got, tc.want)
		}
	}
}
