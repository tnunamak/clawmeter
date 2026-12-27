package forecast

import (
	"fmt"
	"math"
	"time"

	"github.com/tnunamak/clawmeter/internal/format"
	"github.com/tnunamak/clawmeter/internal/provider"
)

const (
	FiveHourWindow = 5 * time.Hour
	SevenDayWindow = 7 * 24 * time.Hour
	AverageBasis   = "average since reset"
	// AssumedNote qualifies a forecast whose window length is assumed, not published or measured.
	AssumedNote = "assumes a one-month window"

	// paceWidth is the minimum column width before an extra run-out note.
	paceWidth = 40
)

type Projection struct {
	// Unknown means the available window cannot support extrapolation.
	Unknown bool
	Stale   bool
	// ProjectedPct is the estimated utilization at window reset (0-100+).
	ProjectedPct float64
	// OnTrack is true if projected usage stays under 100% at reset.
	OnTrack bool
	// WillLastToReset is true if current rate won't exhaust quota before reset.
	WillLastToReset bool
	// RunsOutIn is how long until quota is exhausted at current rate (zero if WillLastToReset).
	RunsOutIn time.Duration
	// RunsOutEarlyBy is how long before reset the quota is exhausted at current rate.
	RunsOutEarlyBy time.Duration
}

// CompareWindowRisk orders windows from most quota-sensitive to least.
// A window used up now outranks any projection, even if its length is unknown.
// Stale samples do not establish current exhaustion.
func CompareWindowRisk(a provider.UsageWindow, aProj Projection, b provider.UsageWindow, bProj Projection) int {
	aExhausted, bExhausted := a.Utilization >= 100 && !aProj.Stale, b.Utilization >= 100 && !bProj.Stale
	if aExhausted != bExhausted {
		if aExhausted {
			return -1
		}
		return 1
	}
	return CompareRisk(aProj, bProj)
}

// CompareRisk orders two projections from most quota-sensitive to least.
// It keeps the math factual: critical beats tight, tight beats on-track; among
// quotas that are projected to run out, the one that blocks sooner wins.
func CompareRisk(a, b Projection) int {
	aTier := riskTier(a)
	bTier := riskTier(b)
	if aTier != bTier {
		if aTier < bTier {
			return -1
		}
		return 1
	}

	aOutIn, aRunsOut := runOutRank(a)
	bOutIn, bRunsOut := runOutRank(b)
	if aRunsOut != bRunsOut {
		if aRunsOut {
			return -1
		}
		return 1
	}
	if aRunsOut {
		if aOutIn != bOutIn {
			if aOutIn < bOutIn {
				return -1
			}
			return 1
		}
		if a.RunsOutEarlyBy != b.RunsOutEarlyBy {
			if a.RunsOutEarlyBy > b.RunsOutEarlyBy {
				return -1
			}
			return 1
		}
	}

	if a.ProjectedPct != b.ProjectedPct {
		if a.ProjectedPct > b.ProjectedPct {
			return -1
		}
		return 1
	}
	return 0
}

func riskTier(p Projection) int {
	switch {
	case p.Unknown || p.Stale:
		return 3
	case p.ProjectedPct >= 100:
		return 0
	case p.ProjectedPct >= 90:
		return 1
	default:
		return 2
	}
}

func runOutRank(p Projection) (time.Duration, bool) {
	if p.Unknown || p.Stale || p.WillLastToReset {
		return 0, false
	}
	if p.RunsOutIn > 0 {
		return p.RunsOutIn, true
	}
	return 0, true
}

// Project estimates where utilization will be at window reset.
// currentPct is 0-100, resetsAt is when the window resets,
// windowLen is the total window duration (5h or 7d).
func Project(currentPct float64, resetsAt time.Time, windowLen time.Duration) Projection {
	return ProjectAt(currentPct, resetsAt, windowLen, time.Now())
}

// ProjectAt is Project with the current time given, so a snapshot can be
// built for one moment.
func ProjectAt(currentPct float64, resetsAt time.Time, windowLen time.Duration, now time.Time) Projection {
	remaining := resetsAt.Sub(now)
	if !resetsAt.IsZero() && remaining <= 0 {
		return Projection{Unknown: true, Stale: true, WillLastToReset: true}
	}
	elapsed := windowLen - remaining
	minimum := windowLen / 10
	if minimum > time.Hour {
		minimum = time.Hour
	}
	if resetsAt.IsZero() || windowLen <= 0 || elapsed <= 0 || elapsed < minimum || math.IsNaN(currentPct) || math.IsInf(currentPct, 0) {
		return Projection{Unknown: true, WillLastToReset: true}
	}

	if currentPct <= 0 {
		return Projection{
			ProjectedPct:    currentPct,
			OnTrack:         true,
			WillLastToReset: true,
		}
	}

	rate := currentPct / elapsed.Seconds()
	projected := rate * windowLen.Seconds()
	if math.IsNaN(projected) || math.IsInf(projected, 0) {
		return Projection{Unknown: true, WillLastToReset: true}
	}

	// ETA: how long until 100% at current rate
	willLast := true
	var runsOutIn time.Duration
	var runsOutEarlyBy time.Duration
	if currentPct >= 100 {
		willLast = false
		runsOutEarlyBy = remaining
	} else if rate > 0 {
		secsToExhaust := (100 - currentPct) / rate
		if secsToExhaust < remaining.Seconds() {
			willLast = false
			runsOutIn = time.Duration(secsToExhaust * float64(time.Second))
			runsOutEarlyBy = remaining - runsOutIn
		}
	}

	return Projection{
		ProjectedPct:    projected,
		OnTrack:         projected < 100,
		WillLastToReset: willLast,
		RunsOutIn:       runsOutIn,
		RunsOutEarlyBy:  runsOutEarlyBy,
	}
}

// Indicator returns a short status string for the projection.
func (p Projection) Indicator() string {
	if p.Stale {
		return "stale"
	}
	if p.Unknown {
		return "unknown"
	}
	return format.Percent(p.ProjectedPct)
}

// PaceIndicator returns a human-readable usage estimate for the reset window.
func (p Projection) PaceIndicator() string {
	if p.Stale {
		return "stale"
	}
	if p.Unknown {
		return "projection unknown"
	}
	left := PaceLabel(p.ProjectedPct)
	if note := p.RunOutNote(); note != "" {
		return fmt.Sprintf("%-*s · %s", paceWidth, left, note)
	}
	return left
}

// RunOutNote states the projected blocking gap without recommending an action.
func (p Projection) RunOutNote() string {
	if p.Unknown || p.Stale {
		return ""
	}
	if p.WillLastToReset {
		return ""
	}
	if p.RunsOutIn > 0 {
		note := "runs out in " + format.FormatDuration(p.RunsOutIn)
		if p.RunsOutEarlyBy > 0 {
			note += " (" + format.FormatDuration(p.RunsOutEarlyBy) + " before reset)"
		}
		return note
	}
	if p.RunsOutEarlyBy > 0 {
		return "out now (" + format.FormatDuration(p.RunsOutEarlyBy) + " until reset)"
	}
	return "out now"
}

// WholePercentRange is the display uncertainty of a whole-percent reading.
// It does not change the projection, risk, or run-out estimate.
func WholePercentRange(used float64, length, elapsed time.Duration) (low, high float64, ok bool) {
	minimum := min(length/10, time.Hour)
	if length <= 0 || elapsed <= 0 || elapsed < minimum || elapsed >= length || used <= 0 || used >= 100 || math.Trunc(used) != used || math.IsNaN(used) || math.IsInf(used, 0) {
		return 0, 0, false
	}
	step := length.Seconds() / elapsed.Seconds()
	if step <= 3 {
		return 0, 0, false
	}
	projected := used / elapsed.Seconds() * length.Seconds()
	return math.Max(used, projected-step/2), projected + step/2, true
}

// PercentRange writes a range in whole percents, rounded outward so that it
// never claims to be narrower than it is.
func PercentRange(low, high float64) string {
	const slack = 1e-6 // 41.9999999 is 42
	return fmt.Sprintf("%.0f to %.0f%%", math.Floor(low+slack), math.Ceil(high-slack))
}

// PaceLabel summarizes the projected usage at reset.
func PaceLabel(projectedPct float64) string { return PaceLabelFor(projectedPct, false) }

// PaceLabelFor is PaceLabel for a window whose length may be assumed.
func PaceLabelFor(projectedPct float64, assumed bool) string {
	return PaceLabelForPercent(format.Percent(projectedPct), assumed)
}

// PaceLabelForPercent adds the same basis to a single percentage or a display range.
func PaceLabelForPercent(percent string, assumed bool) string {
	return fmt.Sprintf("est. %s at reset (%s)", percent, Basis(assumed))
}

// Basis says how a forecast was made. It is the one place that adds the
// assumed-length note, so every surface words it the same way.
func Basis(assumed bool) string {
	if assumed {
		return AverageBasis + ", " + AssumedNote
	}
	return AverageBasis
}

// ColorIndicator returns an ANSI-colored indicator with pace info.
func (p Projection) ColorIndicator() string {
	pace := p.PaceIndicator()
	if p.Unknown || p.Stale {
		return pace
	}
	switch {
	case p.ProjectedPct >= 100:
		return fmt.Sprintf("\033[31m⚠ %s\033[0m", pace)
	case p.ProjectedPct >= 90:
		return fmt.Sprintf("\033[33m~ %s\033[0m", pace)
	default:
		return fmt.Sprintf("\033[32m✓ %s\033[0m", pace)
	}
}

// WindowLength prefers provider metadata, then legacy window names.
func WindowLength(w provider.UsageWindow) time.Duration {
	if w.LengthUnknown {
		return 0
	}
	if w.Length > 0 {
		return w.Length
	}
	return GuessWindowType(w.Name)
}

// GuessWindowType infers legacy names without assuming a default duration.
func GuessWindowType(name string) time.Duration {
	return provider.WindowLengthFromName(name)
}
