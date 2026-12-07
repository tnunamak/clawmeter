//go:build tray

package tray

import (
	"time"

	"github.com/tnunamak/clawmeter/internal/systray"

	"github.com/tnunamak/clawmeter/internal/claudeweb"
	"github.com/tnunamak/clawmeter/internal/provider"
	claudewebprovider "github.com/tnunamak/clawmeter/internal/provider/claudeweb"
)

// trayDuetBonuses reads each Claude source's Duet bonus as of now. It reads
// files, so updateUI calls it before taking the render lock.
func trayDuetBonuses(menus map[string]*providerMenuItems, now time.Time) map[string]*claudeweb.DuetBonus {
	bonuses := make(map[string]*claudeweb.DuetBonus)
	for name, menu := range menus {
		if menu.provider == nil || menu.provider.Name() != "claude" {
			continue
		}
		bonus := claudeweb.DuetBonusFor(provider.SourceKey(menu.provider), claudewebprovider.OrganizationUUID(menu.provider), now)
		bonuses[name] = &bonus
	}
	return bonuses
}

// updateDuetRow shows a Claude source's Duet bonus, or hides the row when
// Clawmeter has never read one. Callers hold trayRenderMu.
func updateDuetRow(menu *providerMenuItems, bonus *claudeweb.DuetBonus) {
	if menu.duetItem == nil {
		return
	}
	title := ""
	if bonus != nil {
		title = bonus.Summary()
	}
	if title == "" {
		setMenuItemVisible(menu.duetItem, &menu.duetState, false)
		return
	}
	if bonus.Live {
		title += " · Open Claude Usage…"
	} else {
		// An open claude.ai tab is what keeps the reading current.
		title += " · Open Claude Usage to refresh…"
	}
	setMenuItemTitle(menu.duetItem, &menu.duetState, title)
	setMenuItemVisible(menu.duetItem, &menu.duetState, true)
}

// duetRowShown reports whether any menu shows a Duet bonus row.
func duetRowShown(menus map[string]*providerMenuItems) bool {
	trayRenderMu.Lock()
	defer trayRenderMu.Unlock()
	for _, menu := range menus {
		if menu.duetState.visible {
			return true
		}
	}
	return false
}

func openDuetRow(menu *providerMenuItems, open func(string)) {
	trayRenderMu.Lock()
	visible := menu.duetState.visible && !menu.disabled
	trayRenderMu.Unlock()
	if visible {
		open(claudeweb.UsageURL)
	}
}

// redrawRetained redraws the menu from the last fetched results.
func redrawRetained(menus map[string]*providerMenuItems, mReauth *systray.MenuItem, iconPick *iconPicker, mEmpty, mProviderSetup *systray.MenuItem) {
	s.mu.Lock()
	retained, retainedStatuses := s.lastResults, s.statuses
	s.mu.Unlock()
	if retained != nil {
		updateUI(retained, retainedStatuses, menus, mReauth, iconPick, mEmpty, mProviderSetup)
	}
}
