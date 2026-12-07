//go:build tray

package tray

import (
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/claudeweb"
	"github.com/tnunamak/clawmeter/internal/systray"
)

func TestDuetRowShowsLiveBalanceAndHidesItWhenStale(t *testing.T) {
	defer systray.ResetMenu()
	now := time.Now()
	menu := createProviderMenuItems(sourceMenuTestProvider{name: "claude"}, false, nil, false)
	resets, ends := now.Add(50*time.Hour), now.Add(30*24*time.Hour)
	reading := claudeweb.DuetReading{ObservedAt: now, Balance: 420, WeeklyCredit: 500, ResetsAt: &resets, EndsAt: &ends, State: "available"}
	row := func(bonus *claudeweb.DuetBonus) (string, bool) {
		trayRenderMu.Lock()
		defer trayRenderMu.Unlock()
		updateDuetRow(menu, bonus)
		return menu.duetState.title, menu.duetState.visible
	}

	live := claudeweb.EvaluateDuet(&reading, time.Time{}, now)
	if title, visible := row(&live); !visible || !strings.HasPrefix(title, "Claude Duet bonus: $420 of $500 left") {
		t.Fatalf("live row = %q visible=%v", title, visible)
	}
	var opened string
	openDuetRow(menu, func(url string) { opened = url })
	if opened != claudeweb.UsageURL {
		t.Fatalf("click opened %q", opened)
	}

	stale := claudeweb.EvaluateDuet(&reading, time.Time{}, now.Add(claudeweb.DuetMaxAge))
	if title, visible := row(&stale); !visible || strings.Contains(title, "$") || !strings.Contains(title, "no reading") {
		t.Fatalf("a stale row must show no number: %q visible=%v", title, visible)
	}

	never := claudeweb.EvaluateDuet(nil, time.Time{}, now)
	if _, visible := row(&never); visible {
		t.Fatal("a source with no Duet reading must show no row")
	}
	if _, visible := row(nil); visible {
		t.Fatal("a source that is not Claude must show no row")
	}
	opened = ""
	openDuetRow(menu, func(url string) { opened = url })
	if opened != "" {
		t.Fatalf("hidden row opened %q", opened)
	}
}
