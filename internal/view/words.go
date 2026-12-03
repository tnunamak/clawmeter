package view

import (
	"math"
	"time"

	"github.com/tnunamak/clawmeter/internal/forecast"
	"github.com/tnunamak/clawmeter/internal/format"
)

// ForecastWords states the forecast or why no forecast is available.
func (w Window) ForecastWords() string {
	switch w.Forecast.State {
	case ForecastKnown:
		return forecast.PaceLabelFor(w.Forecast.Pct, w.Forecast.Assumed)
	case ForecastStale:
		return "forecast stale"
	case ForecastWarming:
		if w.Forecast.Basis == "used_pct" {
			return usedEstimateWords(w)
		}
		return "forecast warming"
	case ForecastPending:
		return "forecast pending"
	case ForecastNone:
		if w.Forecast.Basis == "used_pct" {
			return usedEstimateWords(w)
		}
		return "no forecast"
	}
	return ""
}

func usedEstimateWords(w Window) string {
	pct := w.Used
	if w.Forecast.Basis == "used_pct" {
		pct = w.Forecast.Pct
	}
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return "no forecast"
	}
	return "est. " + format.Percent(pct) + " (from used so far)"
}

// ExhaustionWords states how the window runs out, in lower case, or "" when
// there is nothing to say. "out now" comes with the time left until the reset
// when known; "runs out in 2h (1h before reset)" names the run-out and the
// time it leaves before the reset. Unknown and lasting windows say nothing
// here; surfaces word those themselves.
func (w Window) ExhaustionWords() string {
	switch w.Exhaustion.State {
	case ExhaustionOut:
		return outNowWords(w.Exhaustion.BlockedFor)
	case ExhaustionRunsOut:
		if w.Exhaustion.RunsOutIn <= 0 {
			return outNowWords(w.Exhaustion.BlockedFor)
		}
		note := "runs out in " + format.FormatDuration(w.Exhaustion.RunsOutIn)
		if w.Exhaustion.BlockedFor > 0 {
			note += " (" + format.FormatDuration(w.Exhaustion.BlockedFor) + " before reset)"
		}
		return note
	}
	return ""
}

// outNowWords is "out now", with the time left until the reset when it is known.
func outNowWords(blockedFor time.Duration) string {
	if blockedFor > 0 {
		return "out now (" + format.FormatDuration(blockedFor) + " until reset)"
	}
	return "out now"
}
