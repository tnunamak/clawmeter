package view

import "testing"

func TestRiskRankPrefersFreshWindowWithinFreshAccount(t *testing.T) {
	accounts := []Account{{
		Reading: Reading{State: ReadingFresh},
		Windows: []Window{
			{Name: "old", Used: 99.6, Stale: true, Reset: Reset{Known: true}, Forecast: Forecast{State: ForecastStale}, Exhaustion: Exhaustion{State: ExhaustionUnknown}},
			{Name: "current", Used: 10, Reset: Reset{Known: true}, Forecast: Forecast{State: ForecastWarming}, Exhaustion: Exhaustion{State: ExhaustionUnknown}},
		},
	}}
	ranked := rankWindows(accounts)
	if len(ranked) != 2 || ranked[0].window != 1 {
		t.Fatalf("unusable old window selected over current one: %+v", ranked)
	}
}
