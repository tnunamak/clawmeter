package cli

import (
	"encoding/json"
	"io"
	"math"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/history"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/provider/anthropic"
)

const MaxStatuslineInput = 256 << 10

// ReadStatuslineInput reads just one bounded payload. An interactive caller
// should pass nil rather than waiting for JSON on a terminal.
func ReadStatuslineInput(input io.Reader) []byte {
	if input == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(input, MaxStatuslineInput+1))
	if err != nil || len(data) > MaxStatuslineInput {
		return nil
	}
	return data
}

// ReadStatuslineInputWithin is ReadStatuslineInput with an end. A pipe given to
// this process often refuses a read deadline, so the wait is ended here. The
// read itself stays behind until the process ends.
func ReadStatuslineInputWithin(input io.Reader, wait time.Duration) []byte {
	if input == nil {
		return nil
	}
	read := make(chan []byte, 1)
	go func() { read <- ReadStatuslineInput(input) }()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case data := <-read:
		return data
	case <-timer.C:
		return nil
	}
}

func decodeClaudeStatusline(input []byte, observed time.Time) []provider.UsageWindow {
	var payload struct {
		RateLimits struct {
			Short json.RawMessage `json:"five_hour"`
			Week  json.RawMessage `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if len(input) == 0 || json.Unmarshal(input, &payload) != nil {
		return nil
	}
	var windows []provider.UsageWindow
	for _, window := range []struct {
		data          json.RawMessage
		name, display string
		length        time.Duration
	}{
		{payload.RateLimits.Short, "5h", "5 hours", 5 * time.Hour},
		{payload.RateLimits.Week, "7d All", "7 days (all models)", 7 * 24 * time.Hour},
	} {
		var raw struct {
			Used  *float64 `json:"used_percentage"`
			Reset *int64   `json:"resets_at"`
		}
		if json.Unmarshal(window.data, &raw) != nil || raw.Used == nil || raw.Reset == nil ||
			math.IsNaN(*raw.Used) || math.IsInf(*raw.Used, 0) || *raw.Used < 0 || *raw.Used > 100 {
			continue
		}
		reset := time.Unix(*raw.Reset, 0).UTC()
		// The schema specifies seconds. Reject expired windows and timestamps
		// whose scale cannot describe one of these two reportable periods.
		if !reset.After(observed) || reset.Sub(observed) > 2*window.length {
			continue
		}
		windows = append(windows, provider.UsageWindow{
			Name: window.name, DisplayName: window.display, Length: window.length,
			Utilization: *raw.Used, ResetsAt: reset, ObservedAt: observed.UTC(),
			ObservationSource: "statusline",
		})
	}
	return windows
}

func recordStatuslineInput(input io.Reader, cfg *config.Config, registry *provider.Registry, now time.Time) {
	windows := decodeClaudeStatusline(ReadStatuslineInput(input), now)
	if len(windows) == 0 {
		return
	}
	p := anthropic.StatuslineSource(registry)
	if p == nil {
		return
	}
	key, revision := provider.SourceKey(p), provider.SourceRevision(p)
	accepted, err := cache.UpdateClaudeStatusline(key, &provider.UsageData{
		Provider: p.Name(), SourceID: provider.SourceID(p), SourceLabel: provider.SourceLabel(p),
		FetchedAt: now.UTC(), Windows: windows,
	}, revision)
	if err != nil || accepted == nil || !cfg.Settings.ShouldRecordUsageHistory() {
		return
	}
	if dir, err := cache.Path("history"); err == nil {
		// Best effort: a busy local history must not block the status line.
		_ = history.AppendStatusline(dir, map[string]*provider.UsageData{key: accepted}, now)
	}
}
