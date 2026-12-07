package claudeweb

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func isolateUserCache(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("HOME", dir)
}

var testAccounts = []Account{
	{Key: "claude", Label: "Default", OrgUUID: "org-default"},
	{Key: "claude:odl", Label: "ODL", OrgUUID: "org-odl"},
	{Key: "claude:spare", Label: "Spare"}, // no org recorded yet
}

func TestGrantInventoryCountsOnlyStartedUnpausedUnexpiredCredits(t *testing.T) {
	now := time.Now().UTC()
	paused, active := true, false
	inventory, err := activeGrantExpiries([]grantPayload{
		{ResetsLeft: new(2), StartsAt: now.Add(-time.Hour).Format(time.RFC3339Nano), EndsAt: now.Add(24 * time.Hour).Format(time.RFC3339Nano), Paused: &active},
		{ResetsLeft: new(1), StartsAt: now.Add(time.Hour).Format(time.RFC3339Nano), EndsAt: now.Add(48 * time.Hour).Format(time.RFC3339Nano), Paused: &active},
		{ResetsLeft: new(3), StartsAt: now.Add(-time.Hour).Format(time.RFC3339Nano), EndsAt: now.Add(48 * time.Hour).Format(time.RFC3339Nano), Paused: &paused},
		{ResetsLeft: new(1), StartsAt: now.Add(-48 * time.Hour).Format(time.RFC3339Nano), EndsAt: now.Add(-time.Hour).Format(time.RFC3339Nano), Paused: &active},
	}, now)
	if credits := inventory.Weekly; err != nil || len(credits) != 2 || !inventory.Untyped {
		t.Fatalf("credits = %v, %v; want only the 2 active resets, untyped", credits, err)
	}
}

// claude.ai's Usage page lists weekly resets and Fable resets together, but
// a Fable reset refills only the Fable allowance. Grants as read on
// 2026-12-07: two weekly, three Fable.
func TestGrantInventorySeparatesWeeklyAndFableResets(t *testing.T) {
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	active := false
	grant := func(kind *string, left int, ends string) grantPayload {
		return grantPayload{ResetsLeft: new(left), StartsAt: "2026-11-20T00:00:00Z", EndsAt: ends, Paused: &active, Type: kind}
	}
	weekly, full, other := "weekly", "full", "monthly"
	inventory, err := activeGrantExpiries([]grantPayload{
		grant(&weekly, 1, "2026-12-10T22:00:00Z"),
		grant(&weekly, 1, "2026-12-16T04:59:00Z"),
		grant(&full, 3, "2027-03-09T07:59:00Z"),
		grant(&other, 4, "2027-03-09T07:59:00Z"),
		grant(nil, 1, "2026-12-20T00:00:00Z"),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	got, fable := inventory.Weekly, inventory.Fable
	if len(got) != 3 {
		t.Errorf("weekly = %v; want the 2 weekly grants and the untyped one", got)
	}
	if len(fable) != 3 || !fable[0].Equal(time.Date(2027, 3, 9, 7, 59, 0, 0, time.UTC)) {
		t.Errorf("fable = %v; want 3 expiring Mar 9", fable)
	}
}

// Only a usable grant without its kind makes the count uncertain.
func TestGrantInventoryIsUntypedOnlyForUsableUntypedGrants(t *testing.T) {
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	active := false
	weekly := "weekly"
	grant := func(kind *string, left int, ends string) grantPayload {
		return grantPayload{ResetsLeft: new(left), StartsAt: "2026-11-20T00:00:00Z", EndsAt: ends, Paused: &active, Type: kind}
	}
	for name, tc := range map[string]struct {
		grants  []grantPayload
		untyped bool
	}{
		"typed with a spent untyped grant":    {[]grantPayload{grant(&weekly, 1, "2026-12-10T22:00:00Z"), grant(nil, 0, "2026-12-10T22:00:00Z")}, false},
		"typed with an expired untyped grant": {[]grantPayload{grant(&weekly, 1, "2026-12-10T22:00:00Z"), grant(nil, 1, "2026-12-01T00:00:00Z")}, false},
		"a usable untyped grant":              {[]grantPayload{grant(&weekly, 1, "2026-12-10T22:00:00Z"), grant(nil, 1, "2026-12-20T00:00:00Z")}, true},
		"no grants":                           {[]grantPayload{}, false},
	} {
		inventory, err := activeGrantExpiries(tc.grants, now)
		if err != nil || inventory.Untyped != tc.untyped {
			t.Errorf("%s: untyped = %t, %v; want %t", name, inventory.Untyped, err, tc.untyped)
		}
	}
}

func TestGrantInventoryRejectsUnknownPauseOrSchedule(t *testing.T) {
	now := time.Now().UTC()
	if _, err := activeGrantExpiries([]grantPayload{{ResetsLeft: new(1), StartsAt: now.Format(time.RFC3339Nano), EndsAt: now.Add(time.Hour).Format(time.RFC3339Nano)}}, now); err == nil {
		t.Fatal("missing paused state accepted")
	}
	paused := false
	if _, err := activeGrantExpiries([]grantPayload{{ResetsLeft: new(1), EndsAt: now.Add(time.Hour).Format(time.RFC3339Nano), Paused: &paused}}, now); err == nil {
		t.Fatal("missing start time accepted")
	}
}

func TestGrantSummaryNextCreditDateRoundTrips(t *testing.T) {
	next := time.Date(2026, 10, 24, 5, 50, 6, 0, time.UTC)
	observed := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	data, err := json.Marshal(GrantSummary{ObservedAt: observed, ResetCreditsTarget: "claude:odl", NextCreditAt: &next})
	if err != nil {
		t.Fatal(err)
	}
	var restored GrantSummary
	if err := json.Unmarshal(data, &restored); err != nil || restored.NextCreditAt == nil || !restored.NextCreditAt.Equal(next) {
		t.Fatalf("round trip = %+v, %v; json %s", restored, err, data)
	}
	data, err = json.Marshal(GrantSummary{ObservedAt: observed, ResetCreditsTarget: "claude:odl"})
	if err != nil || strings.Contains(string(data), "next_credit_at") {
		t.Fatalf("unknown next credit serialized: %s, %v", data, err)
	}
}
