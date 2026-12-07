package cli

import (
	"time"

	"github.com/tnunamak/clawmeter/internal/claudeweb"
	"github.com/tnunamak/clawmeter/internal/provider"
	claudewebprovider "github.com/tnunamak/clawmeter/internal/provider/claudeweb"
)

// attachDuetBonus sets each Claude source's Duet bonus as of now. It reads
// the saved browser reading directly, never the usage cache, so the dispatch
// flag is judged on the reading's own age every time it is printed.
func attachDuetBonus(output *MultiProviderOutput, registry *provider.Registry, now time.Time) {
	for i := range output.Providers {
		pf := &output.Providers[i]
		source, ok := registry.Get(pf.Name)
		if !ok || source.Name() != "claude" || provider.SourceKey(source) != pf.Name {
			continue
		}
		bonus := claudeweb.DuetBonusFor(pf.Name, claudewebprovider.OrganizationUUID(source), now)
		pf.DuetBonus = &bonus
	}
}

// duetPlain is the plain-output line for a Duet bonus, or "" when Clawmeter
// has never read one for the source.
func duetPlain(bonus *claudeweb.DuetBonus) string {
	if bonus == nil {
		return ""
	}
	return bonus.Summary()
}
