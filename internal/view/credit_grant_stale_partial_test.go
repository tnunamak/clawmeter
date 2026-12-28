package view

import (
	"strings"
	"testing"
)

func TestStalePartialGrantStatesThatNumbersAreHistorical(t *testing.T) {
	n := 42.0
	for _, g := range []CreditGrant{
		{Label: "Usage", State: "stale", Currency: "USD", Used: &n},
		{Label: "Grant", State: "stale", Currency: "USD", Limit: &n},
		{Label: "Percent", State: "stale", Utilization: &n},
	} {
		if got := g.Summary(); !strings.Contains(got, ": last known ") {
			t.Fatalf("partial stale grant appears current: %q", got)
		}
	}
}
