package contract

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/claudeweb"
	"github.com/tnunamak/clawmeter/internal/cli"
	"github.com/tnunamak/clawmeter/internal/provider"
)

// A consumer reads duet_dispatch_allowed from `clawmeter claude --json`. Every
// state must match the published schema, and only a live reading may carry
// a balance.
func TestEmittedDuetBonusMatchesPublishedSchema(t *testing.T) {
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	resets, ends := now.Add(80*time.Hour), now.Add(30*24*time.Hour)
	live := claudeweb.EvaluateDuet(&claudeweb.DuetReading{ObservedAt: now.Add(-time.Minute), Balance: 420, WeeklyCredit: 500,
		ResetsAt: &resets, EndsAt: &ends, State: "available"}, time.Time{}, now)
	stale := claudeweb.EvaluateDuet(&claudeweb.DuetReading{ObservedAt: now.Add(-time.Hour), Balance: 420, WeeklyCredit: 500,
		ResetsAt: &resets, EndsAt: &ends, State: "available"}, time.Time{}, now)
	missing := claudeweb.EvaluateDuet(nil, time.Time{}, now)
	if !live.DispatchAllowed || stale.DispatchAllowed || missing.DispatchAllowed {
		t.Fatalf("live=%v stale=%v missing=%v", live.DispatchAllowed, stale.DispatchAllowed, missing.DispatchAllowed)
	}
	claude := func(id string, bonus claudeweb.DuetBonus) cli.ProviderFormatter {
		return cli.ProviderFormatter{Name: "claude:" + id, Display: "Claude", DisplayName: "Claude", Family: "claude", SourceID: id, SourceCount: 3,
			Data:      &provider.UsageData{Provider: "claude", SourceID: id, FetchedAt: now, Windows: []provider.UsageWindow{{Name: "7d", Utilization: 10, ResetsAt: resets}}},
			DuetBonus: &bonus}
	}
	output := &cli.MultiProviderOutput{Providers: []cli.ProviderFormatter{claude("default", live), claude("odl", stale), claude("dondo", missing)}}
	output.Providers[0].Name = "claude"
	data, err := output.JSON(nil, now)
	if err != nil {
		t.Fatal(err)
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if err := compileSchema(t, "status-v1.schema.json").Validate(raw); err != nil {
		t.Fatalf("emitted Duet bonus does not match published schema: %v\n%s", err, data)
	}
	var emitted struct {
		Providers map[string]struct {
			DuetBonus map[string]any `json:"duet_bonus"`
			Sources   []struct {
				Source    struct{ ID string }
				DuetBonus map[string]any `json:"duet_bonus"`
			}
		}
	}
	if err := json.Unmarshal(data, &emitted); err != nil {
		t.Fatal(err)
	}
	family := emitted.Providers["claude"]
	if family.DuetBonus["duet_dispatch_allowed"] != true || family.DuetBonus["balance"] != 420.0 {
		t.Fatalf("the default source's bonus must also sit on the family: %v", family.DuetBonus)
	}
	for _, source := range family.Sources {
		bonus := source.DuetBonus
		if bonus == nil {
			t.Fatalf("source %s has no duet_bonus", source.Source.ID)
		}
		_, hasBalance := bonus["balance"]
		if source.Source.ID != "default" && (hasBalance || bonus["duet_dispatch_allowed"] != false) {
			t.Fatalf("source %s is not live but shows %v", source.Source.ID, bonus)
		}
	}
}
