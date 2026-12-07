package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/claudeweb"
	"github.com/tnunamak/clawmeter/internal/provider"
)

func TestDuetPlainLine(t *testing.T) {
	now := time.Now()
	resets, ends := now.Add(50*time.Hour), now.Add(30*24*time.Hour)
	reading := func(balance float64, observed time.Time) *claudeweb.DuetReading {
		return &claudeweb.DuetReading{ObservedAt: observed, Balance: balance, WeeklyCredit: 500, ResetsAt: &resets, EndsAt: &ends, State: "available"}
	}
	for _, tc := range []struct {
		name  string
		bonus claudeweb.DuetBonus
		want  string
	}{
		{"live", claudeweb.EvaluateDuet(reading(420, now), time.Time{}, now),
			"Claude Duet bonus: $420 of $500 left (resets " + resets.Local().Format("Mon 15:04") + ")"},
		{"cents", claudeweb.EvaluateDuet(reading(73.5, now), time.Time{}, now),
			"Claude Duet bonus: $73.50 of $500 left (resets " + resets.Local().Format("Mon 15:04") + ")"},
		{"below margin", claudeweb.EvaluateDuet(reading(12, now), time.Time{}, now),
			"Claude Duet bonus: $12 of $500 left (resets " + resets.Local().Format("Mon 15:04") + ") · Duet paused: $50 or less left"},
		{"stale", claudeweb.EvaluateDuet(reading(420, now.Add(-time.Hour)), time.Time{}, now), "Claude Duet bonus: no reading"},
		{"signed out", claudeweb.EvaluateDuet(reading(420, now.Add(-time.Minute)), now, now), "Claude Duet bonus: no reading"},
		{"never read", claudeweb.EvaluateDuet(nil, time.Time{}, now), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := duetPlain(&tc.bonus); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPlainOutputCarriesTheDuetLine(t *testing.T) {
	now := time.Now()
	resets, ends := now.Add(50*time.Hour), now.Add(30*24*time.Hour)
	bonus := claudeweb.EvaluateDuet(&claudeweb.DuetReading{ObservedAt: now, Balance: 420, WeeklyCredit: 500, ResetsAt: &resets, EndsAt: &ends, State: "available"}, time.Time{}, now)
	pf := ProviderFormatter{Name: "claude", Display: "Claude", DisplayName: "Claude", Family: "claude", SourceID: "default", SourceCount: 1,
		Data:      &provider.UsageData{Provider: "claude", FetchedAt: now, Windows: []provider.UsageWindow{{Name: "7d", Utilization: 10, ResetsAt: resets}}},
		DuetBonus: &bonus}
	got := pf.FormatPlain()
	if !strings.Contains(got, "\n  Claude Duet bonus: $420 of $500 left") {
		t.Fatalf("plain output:\n%s", got)
	}
	pf.DuetBonus = nil
	if strings.Contains(pf.FormatPlain(), "Duet") {
		t.Fatal("a source with no Duet bonus must print no Duet line")
	}
}

type duetTestSource struct{ name, id, org string }

func (s duetTestSource) Name() string                   { return s.name }
func (s duetTestSource) SourceID() string               { return s.id }
func (duetTestSource) DisplayName() string              { return "Claude" }
func (duetTestSource) Description() string              { return "" }
func (duetTestSource) SourceLabel() string              { return "" }
func (duetTestSource) DashboardURL() string             { return "" }
func (duetTestSource) IsConfigured() bool               { return true }
func (s duetTestSource) ClaudeOrganizationUUID() string { return s.org }
func (duetTestSource) FetchUsage(context.Context) (*provider.UsageData, error) {
	return &provider.UsageData{Provider: "claude"}, nil
}

// The CLI judges each Claude source's bonus from its own saved reading, bound
// to the organization that source is signed in to.
func TestAttachDuetBonusReadsEachClaudeSource(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	registry := provider.NewRegistry()
	for _, source := range []provider.Provider{
		duetTestSource{name: "claude", id: "default", org: "org-main"},
		duetTestSource{name: "claude", id: "dondo", org: "org-dondo"},
		duetTestSource{name: "openai", id: "default"},
	} {
		if err := registry.Register(source); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	handler := claudeweb.ExtensionHandler(func() []claudeweb.Account {
		return []claudeweb.Account{{Key: "claude", OrgUUID: "org-main"}, {Key: "claude:dondo", OrgUUID: "org-dondo"}}
	}, nil, func() (string, error) { return "", nil })
	body, _ := json.Marshal(map[string]any{"observed_at": now.Format(time.RFC3339Nano), "organization": "org-dondo", "bonus": map[string]any{
		"limit_dollars": 500, "remaining_dollars": 320, "state": "available", "locked_reason": nil, "daily_remaining_dollars": nil,
		"resets_at": now.Add(48 * time.Hour).UTC().Format(time.RFC3339), "ends_at": now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339),
	}})
	request := httptest.NewRequest("POST", "http://127.0.0.1:17344/v1/duet-bonus", strings.NewReader(string(body)))
	request.Host = "127.0.0.1:17344"
	request.Header.Set("Origin", claudeweb.ExtensionOrigins[0])
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 204 {
		t.Fatalf("save = %d: %s", response.Code, response.Body.String())
	}

	output := &MultiProviderOutput{Providers: []ProviderFormatter{
		{Name: "claude", Family: "claude", SourceID: "default"},
		{Name: "claude:dondo", Family: "claude", SourceID: "dondo"},
		{Name: "openai", Family: "openai", SourceID: "default"},
	}}
	attachDuetBonus(output, registry, time.Now())
	main, dondo, openai := output.Providers[0].DuetBonus, output.Providers[1].DuetBonus, output.Providers[2].DuetBonus
	if openai != nil {
		t.Fatalf("a non-Claude source has a Duet bonus: %+v", openai)
	}
	if main == nil || main.Known || main.DispatchAllowed || main.Reason != claudeweb.DuetNoReading {
		t.Fatalf("main source = %+v", main)
	}
	if dondo == nil || !dondo.DispatchAllowed || dondo.Balance == nil || *dondo.Balance != 320 {
		t.Fatalf("dondo source = %+v", dondo)
	}
	// Judged at print time: the same saved reading is refused once it is old.
	attachDuetBonus(output, registry, now.Add(claudeweb.DuetMaxAge))
	if later := output.Providers[1].DuetBonus; later.DispatchAllowed || later.Balance != nil || later.Reason != claudeweb.DuetStale {
		t.Fatalf("an old reading still allows dispatch: %+v", later)
	}
}
