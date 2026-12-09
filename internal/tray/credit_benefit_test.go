//go:build tray

package tray

import (
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/systray"
	"github.com/tnunamak/clawmeter/internal/view"
)

func TestCreditBenefitRowOpensOpenAIAndHonorsVisibility(t *testing.T) {
	defer systray.ResetMenu()
	menu := createProviderMenuItems(sourceMenuTestProvider{name: "openai_api"}, false, nil, false)
	at := time.Now()
	claim, period := int64(3500), int64(7000)
	data := &provider.UsageData{Provider: "openai_api", FetchedAt: at, CreditBenefits: []provider.UsageCreditBenefit{{
		Eligibility: "eligible", LinkState: "unlinked", Currency: "USD", Claimable: &claim, PeriodCredit: &period,
		Cadence: "monthly", ObservedAt: at, ExpiresAt: at.Add(time.Hour),
	}}}
	draw := func(now time.Time) {
		snap := view.Build(view.Inputs{Results: map[string]*provider.UsageData{"api": data}}, now)
		showBalanceRows(menu, accountNamed(snap, "api"), nil, now)
	}
	draw(at)
	if !menu.balanceStates[0].enabled || !strings.Contains(menu.balanceStates[0].title, "Claim $35.00") {
		t.Fatalf("claim row is not actionable: %+v", menu.balanceStates[0])
	}
	var opened []string
	openBalanceRow(menu, 0, func(url string) { opened = append(opened, url) })
	if len(opened) != 1 || opened[0] != provider.OpenAIAPIBillingURL {
		t.Fatalf("claim opened wrong provider: %v", opened)
	}
	hideProviderWindows(menu)
	openBalanceRow(menu, 0, func(string) { t.Fatal("queued hidden claim opened a page") })
	draw(at.Add(6 * time.Minute))
	if strings.Contains(menu.balanceStates[0].title, "Claim $") || !menu.balanceStates[0].enabled {
		t.Fatal("stale offer should carry a check step without a claim amount")
	}
	data.CreditBenefits[0].LinkState = "linked"
	draw(at)
	openBalanceRow(menu, 0, func(string) { t.Fatal("linked benefit invited another claim") })
}

func TestCreditBenefitAndBalanceScheduleOfflineFreshnessAndExpiry(t *testing.T) {
	now := time.Now()
	expiry := now.Add(time.Minute)
	data := &provider.UsageData{CreditBenefits: []provider.UsageCreditBenefit{{ObservedAt: now, ExpiresAt: expiry}}, APICreditBalances: []provider.UsageAPICreditBalance{{ObservedAt: now}}}
	if at := nextAPICreditDeadline(map[string]*provider.UsageData{"api": data}, now); !at.Equal(expiry) {
		t.Fatalf("repaint %v want expiry %v", at, expiry)
	}
	data.CreditBenefits = nil
	if at := nextAPICreditDeadline(map[string]*provider.UsageData{"api": data}, now); !at.Equal(now.Add(5 * time.Minute)) {
		t.Fatal("missing balance freshness deadline")
	}
}

func TestOpenAIExpiryScheduleMenuKeepsDatedStaleGrantAmounts(t *testing.T) {
	defer systray.ResetMenu()
	now := time.Date(2026, 12, 4, 20, 41, 0, 0, time.UTC)
	observed := now.Add(-31 * time.Minute)
	expires := now.Add(11 * 24 * time.Hour)
	data := &provider.UsageData{Provider: "openai_api", APICreditBalances: []provider.UsageAPICreditBalance{{
		Name: "OpenAI organization", Currency: "USD", Balance: 9306, ObservedAt: observed,
		Grants: []provider.APICreditExpiry{{Remaining: 7900, ExpiresAt: expires}},
	}}}
	menu := createProviderMenuItems(sourceMenuTestProvider{name: "openai_api"}, false, nil, false)
	updateResetCreditRow(menu, data, now)
	if !menu.resetScheduleState.visible {
		t.Fatal("stale grant expiry schedule was hidden")
	}
	joined := make([]string, 0, len(menu.resetScheduleStates))
	for _, state := range menu.resetScheduleStates {
		if state.visible {
			joined = append(joined, state.title)
		}
	}
	text := strings.Join(joined, " | ")
	for _, want := range []string{"Observed", "stale balance reading", "$79.00 API credit remaining", "grant expires"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expiry schedule missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, provider.UnnamedOpenAIOrganization) {
		t.Fatalf("a lone unnamed organization got a stand-in heading: %s", text)
	}
}

func TestOpenAITrayGroupsBalanceAndBenefitUnderOrganizationName(t *testing.T) {
	defer systray.ResetMenu()
	now := time.Date(2026, 12, 4, 20, 41, 0, 0, time.UTC)
	period := int64(20000)
	data := &provider.UsageData{Provider: "openai_api", FetchedAt: now,
		APICreditBalances: []provider.UsageAPICreditBalance{{Pool: "same-org", Name: "OpenAI organization", Currency: "USD", Balance: 9306, ObservedAt: now}},
		CreditBenefits: []provider.UsageCreditBenefit{{Pool: "same-org", Name: "Personal", LinkState: "linked", LinkObservedAt: now,
			Currency: "USD", PeriodCredit: &period, Cadence: "monthly", ObservedAt: now, ExpiresAt: now.Add(11 * 24 * time.Hour)}},
	}
	snap := view.Build(view.Inputs{Results: map[string]*provider.UsageData{"openai_api": data}}, now)
	menu := createProviderMenuItems(sourceMenuTestProvider{name: "openai_api"}, false, nil, false)
	rows := showBalanceRows(menu, accountNamed(snap, "openai_api"), nil, now)
	if rows != 1 || !strings.HasSuffix(menu.headerState.title, " · Personal") {
		t.Fatalf("organization group = header %q, rows %d", menu.headerState.title, rows)
	}
	// The linked benefit is said on the balance line, under the shared header.
	state := menu.balanceStates[0]
	if !state.visible || !strings.HasPrefix(state.title, "API balance: $93.06 API credits left") ||
		!strings.Contains(state.title, "next $200.00 ChatGPT benefit credit expected") || strings.Contains(state.title, "Personal") {
		t.Fatalf("row = %+v, want one balance line with the benefit's next credit", state)
	}
	if menu.balanceActions[0] != provider.OpenAIAPIBillingURL {
		t.Fatalf("balance row action = %q", menu.balanceActions[0])
	}
}

// An organization whose name was not read gets no stand-in name in the header.
func TestOpenAITrayHeaderLeavesOutTheUnnamedOrganization(t *testing.T) {
	defer systray.ResetMenu()
	now := time.Date(2026, 12, 4, 20, 41, 0, 0, time.UTC)
	data := &provider.UsageData{Provider: "openai_api", FetchedAt: now,
		APICreditBalances: []provider.UsageAPICreditBalance{{Pool: "org", Name: provider.UnnamedOpenAIOrganization, Currency: "USD", Balance: 9306, ObservedAt: now}}}
	snap := view.Build(view.Inputs{Results: map[string]*provider.UsageData{"openai_api": data}}, now)
	menu := createProviderMenuItems(sourceMenuTestProvider{name: "openai_api"}, false, nil, false)
	showBalanceRows(menu, accountNamed(snap, "openai_api"), nil, now)
	if strings.Contains(menu.headerState.title, provider.UnnamedOpenAIOrganization) || menu.balanceStates[0].title != "API balance: $93.06 API credits left" {
		t.Fatalf("header %q, row %q", menu.headerState.title, menu.balanceStates[0].title)
	}
}

func TestOpenAITrayDisambiguatesOnlyOrganizationsWithVisibleRows(t *testing.T) {
	now := time.Date(2026, 12, 4, 20, 41, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, headerSuffix string
		balanceNames       []string
		titles             []string
	}{
		{
			name:         "lone unnamed balance",
			balanceNames: []string{provider.UnnamedOpenAIOrganization},
			titles:       []string{"API balance: $93.06 API credits left"},
		},
		{
			name:         "lone named balance",
			headerSuffix: " · Studio",
			balanceNames: []string{"Studio"},
			titles:       []string{"API balance: $93.06 API credits left"},
		},
		{
			name:         "two visible balances",
			balanceNames: []string{provider.UnnamedOpenAIOrganization, "Studio"},
			titles: []string{
				"OpenAI organization · API balance: $93.06 API credits left",
				"Studio · API balance: $93.06 API credits left",
			},
		},
		{name: "only the quiet organization"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer systray.ResetMenu()
			data := &provider.UsageData{
				Provider: "openai_api", FetchedAt: now,
				CreditBenefits: []provider.UsageCreditBenefit{{
					Pool: "quiet-org", Name: "Quiet organization", Eligibility: "ineligible", ObservedAt: now,
				}},
			}
			for _, name := range tc.balanceNames {
				data.APICreditBalances = append(data.APICreditBalances, provider.UsageAPICreditBalance{
					Pool: name, Name: name, Currency: "USD", Balance: 9306, ObservedAt: now,
				})
			}
			snap := view.Build(view.Inputs{Results: map[string]*provider.UsageData{"openai_api": data}}, now)
			account := accountNamed(snap, "openai_api")
			if account == nil || len(account.CreditBenefits) != 1 || account.CreditBenefits[0].Text != "" {
				t.Fatalf("fixture must retain the quiet benefit without a row: %+v", account)
			}
			menu := createProviderMenuItems(sourceMenuTestProvider{name: "openai_api"}, false, nil, false)
			if rows := showBalanceRows(menu, account, nil, now); rows != len(tc.titles) {
				t.Fatalf("rows = %d, want %d", rows, len(tc.titles))
			}
			if want := menu.displayName + tc.headerSuffix; menu.headerState.title != want {
				t.Errorf("header = %q, want %q", menu.headerState.title, want)
			}
			for i, title := range tc.titles {
				if row := menu.balanceStates[i]; !row.visible || row.title != title {
					t.Errorf("row %d = %+v, want visible %q", i, row, title)
				}
			}
		})
	}
}

func TestOpenAIOfflineTimerRepaintsWithoutProviderPoll(t *testing.T) {
	for _, scenario := range []string{"freshness", "link freshness", "offer expiry", "grant expiry"} {
		t.Run(scenario, func(t *testing.T) {
			defer systray.ResetMenu()
			now := time.Now()
			observed, linkAt, expiry, grantExpiry := now.Add(-time.Minute), now.Add(-time.Minute), now.Add(time.Hour), now.Add(time.Hour)
			drawAt := now.Add(-2 * time.Second)
			switch scenario {
			case "freshness":
				observed = now.Add(-6 * time.Minute)
				linkAt = observed
				drawAt = observed.Add(4 * time.Minute)
			case "link freshness":
				linkAt = now.Add(-6 * time.Minute)
				drawAt = now.Add(-2 * time.Minute)
			case "offer expiry":
				expiry = now.Add(-time.Second)
			case "grant expiry":
				grantExpiry = now.Add(-time.Second)
			}
			if scenario == "link freshness" {
				observed = drawAt.Add(-time.Minute)
			}
			claim, period := int64(3500), int64(7000)
			data := &provider.UsageData{Provider: "openai_api", FetchedAt: observed,
				APICreditBalances: []provider.UsageAPICreditBalance{{Name: "Synthetic org", Currency: "USD", Balance: 125, ObservedAt: observed, Grants: []provider.APICreditExpiry{{Remaining: 125, ExpiresAt: grantExpiry}}}},
				CreditBenefits:    []provider.UsageCreditBenefit{{Eligibility: "eligible", LinkState: "unlinked", LinkObservedAt: linkAt, Currency: "USD", Claimable: &claim, PeriodCredit: &period, Cadence: "monthly", ObservedAt: observed, ExpiresAt: expiry}}}
			results := map[string]*provider.UsageData{"openai_api": data}
			menu := createProviderMenuItems(sourceMenuTestProvider{name: "openai_api"}, false, nil, false)
			snap := view.Build(view.Inputs{Results: results}, drawAt)
			showBalanceRows(menu, accountNamed(snap, "openai_api"), nil, drawAt)
			updateResetCreditRow(menu, data, drawAt)
			scheduleText := func() string {
				var lines []string
				for _, row := range menu.resetScheduleStates {
					if row.visible {
						lines = append(lines, row.title)
					}
				}
				return strings.Join(lines, " | ")
			}
			const currentGrant = "$1.25 API credit remaining · grant expires"
			const expiredGrant = "$1.25 API credit remaining at last check · grant expired since that check"
			if scenario == "grant expiry" && (!menu.resetScheduleState.visible || !strings.Contains(scheduleText(), currentGrant)) {
				t.Fatalf("fixture did not begin with a current grant in the expiry schedule: %s", scheduleText())
			}
			if !strings.Contains(menu.balanceStates[0].title, "Claim $35.00") {
				t.Fatal("fixture did not begin with an actionable offer")
			}
			trayRenderMu.Lock()
			oldCfg := cfg
			cfg = config.DefaultConfig()
			s.mu.Lock()
			oldResults := s.lastResults
			s.lastResults = results
			s.mu.Unlock()
			scheduleAPICreditRows(results, map[string]*providerMenuItems{"openai_api": menu}, drawAt)
			generation := apiCreditsTimerGeneration
			trayRenderMu.Unlock()
			defer func() {
				trayRenderMu.Lock()
				defer trayRenderMu.Unlock()
				apiCreditsTimerGeneration++
				if apiCreditsTimer != nil {
					apiCreditsTimer.Stop()
				}
				cfg = oldCfg
				s.mu.Lock()
				s.lastResults = oldResults
				s.mu.Unlock()
			}()
			deadline := time.NewTimer(2 * time.Second)
			defer deadline.Stop()
			tick := time.NewTicker(time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-deadline.C:
					t.Fatal("offline callback did not complete")
				case <-tick.C:
					trayRenderMu.Lock()
					completed := apiCreditsTimerGeneration > generation
					benefit, balance := menu.balanceStates[0].title, menu.balanceStates[1].title
					scheduleVisible, schedule := menu.resetScheduleState.visible, scheduleText()
					trayRenderMu.Unlock()
					if !completed {
						continue
					}
					if scenario == "grant expiry" {
						if !strings.Contains(balance, "$1.25 in listed grants expired since last check") || !strings.Contains(benefit, "Claim $35.00") {
							t.Fatalf("independent expiry repaint: balance=%s benefit=%s", balance, benefit)
						}
						if !scheduleVisible || strings.Contains(schedule, currentGrant) || !strings.Contains(schedule, expiredGrant) {
							t.Fatalf("expiry schedule did not repaint the same expired grant: %s", schedule)
						}
					} else if strings.Contains(benefit, "Claim $") || !strings.Contains(benefit, "Check subscription benefit") {
						t.Fatalf("offline claim survived %s: %s", scenario, benefit)
					}
					if scenario == "freshness" && !strings.Contains(balance, "not updated since") {
						t.Fatalf("stale balance survived offline callback: %s", balance)
					}
					return
				}
			}
		})
	}
}
