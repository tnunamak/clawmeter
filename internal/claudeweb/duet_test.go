package claudeweb

import (
	"encoding/json"
	"testing"
	"time"
)

// liveDuetPayload is the shape claude.ai returned under "maple_sundial" on
// 2026-12-07, with the account's own reset and end dates.
func liveDuetPayload() map[string]any {
	return map[string]any{
		"utilization": 0, "utilization_precise": nil, "resets_at": "2026-12-11T02:00:00+00:00",
		"limit_dollars": 500, "used_dollars": 0, "remaining_dollars": 500, "locked_reason": nil,
		"state": "available", "available_again_at": nil, "ends_at": "2027-01-09T07:59:59+00:00",
		"started": false, "total_used_dollars": 0, "total_limit_dollars": 3500,
		"daily_limit_dollars": nil, "daily_limit_unsure": false, "daily_remaining_dollars": nil,
		"daily_resets_at": nil, "listed_only": true, "terms_url": nil,
	}
}

// duetFrom decodes a claude.ai object the way the receiver does: the
// extension forwards only the fields the payload names.
func duetFrom(t *testing.T, raw map[string]any) DuetBonusPayload {
	t.Helper()
	data, _ := json.Marshal(forwarded(raw))
	var payload DuetBonusPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func duetReading(t *testing.T, raw map[string]any, observed time.Time) *DuetReading {
	t.Helper()
	reading, err := duetFrom(t, raw).reading("claude", "org-1", observed)
	if err != nil {
		t.Fatal(err)
	}
	return &reading
}

func TestDuetPayloadParsing(t *testing.T) {
	observed := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	reading := duetReading(t, liveDuetPayload(), observed)
	if reading.Balance != 500 || reading.WeeklyCredit != 500 || reading.State != "available" || reading.Locked {
		t.Fatalf("reading = %+v", reading)
	}
	if reading.ResetsAt == nil || !reading.ResetsAt.Equal(time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("resets_at = %v", reading.ResetsAt)
	}

	zero := liveDuetPayload()
	zero["remaining_dollars"] = 0
	if got := duetReading(t, zero, observed); got.Balance != 0 {
		t.Fatalf("zero balance = %v", got.Balance)
	}

	daily := liveDuetPayload()
	daily["daily_remaining_dollars"] = 42.5
	if got := duetReading(t, daily, observed); got.Balance != 42.5 {
		t.Fatalf("a smaller daily remainder must cap the balance, got %v", got.Balance)
	}

	for name, mutate := range map[string]func(map[string]any){
		"balance absent":   func(m map[string]any) { delete(m, "remaining_dollars") },
		"balance null":     func(m map[string]any) { m["remaining_dollars"] = nil },
		"balance negative": func(m map[string]any) { m["remaining_dollars"] = -1 },
		"limit absent":     func(m map[string]any) { delete(m, "limit_dollars") },
		"state absent":     func(m map[string]any) { delete(m, "state") },
		"bad reset":        func(m map[string]any) { m["resets_at"] = "Thursday" },
		"bad end":          func(m map[string]any) { m["ends_at"] = "soon" },
		"daily negative":   func(m map[string]any) { m["daily_remaining_dollars"] = -5 },
	} {
		t.Run(name, func(t *testing.T) {
			raw := liveDuetPayload()
			mutate(raw)
			if _, err := duetFrom(t, raw).reading("claude", "org-1", observed); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestEvaluateDuet(t *testing.T) {
	observed := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	fresh := observed.Add(time.Minute)
	with := func(mutate func(map[string]any)) *DuetReading {
		raw := liveDuetPayload()
		if mutate != nil {
			mutate(raw)
		}
		return duetReading(t, raw, observed)
	}
	for _, tc := range []struct {
		name      string
		reading   *DuetReading
		signedOut time.Time
		now       time.Time
		reason    string
		live      bool
	}{
		{"fresh with room", with(nil), time.Time{}, fresh, DuetOK, true},
		{"missing", nil, time.Time{}, fresh, DuetNoReading, false},
		{"revoked by a read with no bonus", func() *DuetReading { r := with(nil); r.Revoked = true; return r }(), time.Time{}, fresh, DuetNoReading, false},
		{"signed out, no reading", nil, fresh.Add(-time.Minute), fresh, DuetSignedOut, false},
		{"old sign-out, no reading", nil, fresh.Add(-time.Hour), fresh, DuetNoReading, false},
		{"signed out after reading", with(nil), observed.Add(30 * time.Second), fresh, DuetSignedOut, false},
		{"sign-out before reading", with(nil), observed.Add(-time.Second), fresh, DuetOK, true},
		{"sign-out at the reading's moment", with(nil), observed, fresh, DuetSignedOut, false},
		{"just under max age", with(nil), time.Time{}, observed.Add(DuetMaxAge - time.Second), DuetOK, true},
		{"at max age", with(nil), time.Time{}, observed.Add(DuetMaxAge), DuetStale, false},
		{"hours old", with(nil), time.Time{}, observed.Add(3 * time.Hour), DuetStale, false},
		{"from the future", with(nil), time.Time{}, observed.Add(-time.Second), DuetStale, false},
		{"week reset passed", with(func(m map[string]any) { m["resets_at"] = "2026-12-07T18:00:30Z" }), time.Time{}, fresh, DuetWeekReset, false},
		{"reset unknown", with(func(m map[string]any) { m["resets_at"] = nil }), time.Time{}, fresh, DuetResetUnknown, true},
		{"end unknown", with(func(m map[string]any) { m["ends_at"] = nil }), time.Time{}, fresh, DuetEnding, true},
		{"inside the last exposure window", with(func(m map[string]any) { m["ends_at"] = fresh.Add(DuetExposure).Format(time.RFC3339) }), time.Time{}, fresh, DuetEnding, true},
		{"promotion over", with(func(m map[string]any) { m["ends_at"] = "2026-12-07T18:00:30Z" }), time.Time{}, fresh, DuetEnded, false},
		{"just before the last exposure window", with(func(m map[string]any) {
			m["ends_at"] = fresh.Add(DuetExposure + time.Second).Format(time.RFC3339)
		}), time.Time{}, fresh, DuetOK, true},
		{"exhausted state", with(func(m map[string]any) { m["state"] = "exhausted"; m["remaining_dollars"] = 0 }), time.Time{}, fresh, DuetUnavailable, true},
		{"locked", with(func(m map[string]any) { m["locked_reason"] = "policy" }), time.Time{}, fresh, DuetUnavailable, true},
		{"zero balance", with(func(m map[string]any) { m["remaining_dollars"] = 0 }), time.Time{}, fresh, DuetBelowMargin, true},
		{"at the margin", with(func(m map[string]any) { m["remaining_dollars"] = DuetMarginUSD }), time.Time{}, fresh, DuetBelowMargin, true},
		{"just above the margin", with(func(m map[string]any) { m["remaining_dollars"] = DuetMarginUSD + 0.01 }), time.Time{}, fresh, DuetOK, true},
		{"daily remainder under the margin", with(func(m map[string]any) { m["daily_remaining_dollars"] = 10 }), time.Time{}, fresh, DuetBelowMargin, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateDuet(tc.reading, tc.signedOut, tc.now)
			if got.Reason != tc.reason || got.Live != tc.live || got.DispatchAllowed != (tc.reason == DuetOK) {
				t.Fatalf("got reason=%s live=%v allowed=%v, want reason=%s live=%v", got.Reason, got.Live, got.DispatchAllowed, tc.reason, tc.live)
			}
			if got.SignedOut != (tc.reason == DuetSignedOut) {
				t.Fatalf("signed_out = %v", got.SignedOut)
			}
			// No number unless the reading is live.
			if hasNumber := got.Balance != nil || got.WeeklyCredit != nil || got.WeekResetsAt != nil; hasNumber && !got.Live {
				t.Fatalf("a reading that is not live shows %+v", got)
			}
			if got.Live && got.Balance == nil {
				t.Fatal("a live reading must show its balance")
			}
			if got.MaxAgeSecs != 180 || got.MarginUSD != 15 {
				t.Fatalf("limits = %d s, $%v", got.MaxAgeSecs, got.MarginUSD)
			}
		})
	}
}

func TestDuetMarginCoversOneJobOverTheExposureWindow(t *testing.T) {
	const observedPeakPerMinuteUSD = 2.3
	worst := DuetExposure.Minutes() * observedPeakPerMinuteUSD
	if DuetMarginUSD < worst {
		t.Fatalf("margin $%v is under one job's observed peak spend $%v over %v", DuetMarginUSD, worst, DuetExposure)
	}
	if DuetExposure != 5*time.Minute {
		t.Fatalf("exposure = %v", DuetExposure)
	}
}

// forwarded keeps the fields the extension forwards from claude.ai's object.
func forwarded(raw map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"limit_dollars", "remaining_dollars", "resets_at", "ends_at", "state", "locked_reason", "daily_remaining_dollars"} {
		if value, ok := raw[key]; ok {
			out[key] = value
		}
	}
	return out
}

func duetBody(t *testing.T, observed time.Time, organization string, bonus map[string]any) string {
	t.Helper()
	body := map[string]any{"observed_at": observed.Format(time.RFC3339Nano), "organization": organization, "bonus": bonus}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestExtensionSavesDuetForATrackedOrganization(t *testing.T) {
	isolateUserCache(t)
	accounts := []Account{{Key: "claude", Label: "Claude", OrgUUID: "org-1"}, {Key: "claude:dondo", Label: "Dondo", OrgUUID: "org-2"}}
	handler := ExtensionHandler(func() []Account { return accounts }, nil, noToken)
	post := func(body string) int {
		t.Helper()
		return extensionRequest(handler, "POST", "/v1/duet-bonus", extensionAddress, ExtensionOrigins[0], body).Code
	}
	now := time.Now()
	trimmed := func() map[string]any {
		raw := forwarded(liveDuetPayload())
		raw["resets_at"] = now.Add(24 * time.Hour).UTC().Format(time.RFC3339)
		raw["ends_at"] = now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
		return raw
	}
	if code := post(duetBody(t, now, "org-2", trimmed())); code != 204 {
		t.Fatalf("save = %d", code)
	}
	got := DuetBonusFor("claude:dondo", "org-2", time.Now())
	if !got.DispatchAllowed || got.Balance == nil || *got.Balance != 500 {
		t.Fatalf("saved bonus = %+v", got)
	}
	// The reading belongs to org-2 only.
	if other := DuetBonusFor("claude:dondo", "org-3", time.Now()); other.Known || other.DispatchAllowed {
		t.Fatalf("a source signed in to another organization must not see this reading: %+v", other)
	}
	if other := DuetBonusFor("claude", "org-1", time.Now()); other.Known {
		t.Fatalf("another source must not see this reading: %+v", other)
	}

	// An older, delayed reading does not replace the newer one.
	older := trimmed()
	older["remaining_dollars"] = 1
	if code := post(duetBody(t, now.Add(-time.Minute), "org-2", older)); code != 204 {
		t.Fatalf("delayed save = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); *got.Balance != 500 {
		t.Fatalf("a delayed reading replaced a newer one: %v", *got.Balance)
	}

	// An untracked organization is ignored, and says so.
	response := extensionRequest(handler, "POST", "/v1/duet-bonus", extensionAddress, ExtensionOrigins[0], duetBody(t, now, "org-9", trimmed()))
	if response.Code != 204 || response.Header().Get("Clawmeter-Reading") != "ignored" {
		t.Fatalf("untracked = %d %q", response.Code, response.Header().Get("Clawmeter-Reading"))
	}

	// A sign-out after the reading hides it.
	signedOut, _ := json.Marshal(map[string]any{"observed_at": time.Now().Format(time.RFC3339Nano), "signed_out": true})
	if code := post(string(signedOut)); code != 204 {
		t.Fatalf("sign-out = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); !got.SignedOut || got.DispatchAllowed || got.Balance != nil {
		t.Fatalf("after sign-out = %+v", got)
	}

	// A later usage read with no bonus revokes the saved reading at once.
	writeLive := func() {
		t.Helper()
		if code := post(duetBody(t, time.Now(), "org-2", trimmed())); code != 204 {
			t.Fatalf("save = %d", code)
		}
		if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); !got.DispatchAllowed {
			t.Fatalf("fresh reading not allowed: %+v", got)
		}
	}
	writeLive()
	if code := post(duetBody(t, time.Now(), "org-2", nil)); code != 204 {
		t.Fatalf("no-bonus post = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); got.Known || got.DispatchAllowed || got.Balance != nil {
		t.Fatalf("after a read with no bonus = %+v", got)
	}
	// So does one Clawmeter can't read, which is also refused.
	writeLive()
	if code := post(duetBody(t, time.Now(), "org-2", map[string]any{"state": "available"})); code != 400 {
		t.Fatalf("unreadable post = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); got.Known || got.DispatchAllowed {
		t.Fatalf("after an unreadable bonus = %+v", got)
	}
	// Stopping is always safe, so even a delayed post with no bonus
	// revokes a newer reading. The revocation keeps the newer time, so the
	// same reading posted again can't restore it; only a later one can.
	writeLive()
	live, err := ReadDuetFor("claude:dondo")
	if err != nil {
		t.Fatal(err)
	}
	if code := post(duetBody(t, live.ObservedAt.Add(-time.Minute), "org-2", nil)); code != 204 {
		t.Fatalf("delayed no-bonus post = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); got.DispatchAllowed || got.Balance != nil {
		t.Fatalf("a delayed no-bonus post did not revoke: %+v", got)
	}
	if code := post(duetBody(t, live.ObservedAt, "org-2", trimmed())); code != 204 {
		t.Fatalf("same-time positive post = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); got.DispatchAllowed {
		t.Fatalf("a reading at the revocation's time restored the balance: %+v", got)
	}
	// A revocation is kept with its time, so a delayed older reading can't
	// bring the balance back.
	revokedAt := time.Now()
	if code := post(duetBody(t, revokedAt, "org-2", nil)); code != 204 {
		t.Fatalf("no-bonus post = %d", code)
	}
	if code := post(duetBody(t, revokedAt.Add(-30*time.Second), "org-2", trimmed())); code != 204 {
		t.Fatalf("delayed positive post = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); got.Known || got.DispatchAllowed || got.Balance != nil {
		t.Fatalf("a delayed older reading undid a revocation: %+v", got)
	}
	// A bonus whose fields have the wrong type is refused and revokes too.
	writeLive()
	wrongType := trimmed()
	wrongType["remaining_dollars"] = "500"
	if code := post(duetBody(t, time.Now(), "org-2", wrongType)); code != 400 {
		t.Fatalf("wrong-type post = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); got.DispatchAllowed || got.Balance != nil {
		t.Fatalf("after a wrong-type bonus = %+v", got)
	}
	// ... but never for an organization Clawmeter doesn't track.
	writeLive()
	if code := post(duetBody(t, time.Now(), "org-9", wrongType)); code != 400 {
		t.Fatalf("untracked wrong-type post = %d", code)
	}
	if got := DuetBonusFor("claude:dondo", "org-2", time.Now()); !got.DispatchAllowed {
		t.Fatalf("another organization's post revoked this one: %+v", got)
	}

	// A read with no bonus for an untracked organization is ignored.
	response = extensionRequest(handler, "POST", "/v1/duet-bonus", extensionAddress, ExtensionOrigins[0], duetBody(t, now, "org-9", nil))
	if response.Code != 204 || response.Header().Get("Clawmeter-Reading") != "ignored" {
		t.Fatalf("untracked no-bonus = %d %q", response.Code, response.Header().Get("Clawmeter-Reading"))
	}

	for name, body := range map[string]string{
		"no organization":    duetBody(t, now, "", trimmed()),
		"unknown field":      `{"observed_at":"` + now.Format(time.RFC3339Nano) + `","organization":"org-2","bonus":{},"cookie":"x"}`,
		"bad bonus":          duetBody(t, now, "org-2", map[string]any{"state": "available"}),
		"stale observation":  duetBody(t, now.Add(-10*time.Minute), "org-2", trimmed()),
		"sign-out with data": `{"observed_at":"` + now.Format(time.RFC3339Nano) + `","signed_out":true,"organization":"org-2"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if code := post(body); code != 400 {
				t.Fatalf("status = %d, want 400", code)
			}
		})
	}
}

func TestDuetSignOutMarkerOnlyMovesForward(t *testing.T) {
	isolateUserCache(t)
	later := time.Now().Add(-time.Minute).Truncate(time.Second)
	if err := writeDuetSignedOut(later); err != nil {
		t.Fatal(err)
	}
	if err := writeDuetSignedOut(later.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := duetSignedOutAt(); !got.Equal(later) {
		t.Fatalf("marker = %v, want %v", got, later)
	}
}

func TestExtensionDuetRefusesAReadingDatedInTheFuture(t *testing.T) {
	isolateUserCache(t)
	accounts := []Account{{Key: "claude", Label: "Claude", OrgUUID: "org-1"}}
	handler := ExtensionHandler(func() []Account { return accounts }, nil, noToken)
	now := time.Now()
	raw := forwarded(liveDuetPayload())
	raw["resets_at"] = now.Add(24 * time.Hour).UTC().Format(time.RFC3339)
	raw["ends_at"] = now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	post := func(observed time.Time) int {
		return extensionRequest(handler, "POST", "/v1/duet-bonus", extensionAddress, ExtensionOrigins[0], duetBody(t, observed, "org-1", raw)).Code
	}
	if code := post(now); code != 204 {
		t.Fatalf("save = %d", code)
	}
	// The extension runs on this computer, so a later time can't be
	// trusted: the reading is refused and stops Duet.
	if code := post(time.Now().Add(50 * time.Second)); code != 400 {
		t.Fatalf("future reading = %d, want 400", code)
	}
	if got := DuetBonusFor("claude", "org-1", time.Now()); got.DispatchAllowed || got.Balance != nil {
		t.Fatalf("after a future reading = %+v", got)
	}
	// A time outside what the receiver accepts, or one it can't read, is
	// refused and revokes too, but only for the organization it names.
	for name, observed := range map[string]string{
		"two minutes ahead": time.Now().Add(2 * time.Minute).Format(time.RFC3339Nano),
		"ten minutes old":   time.Now().Add(-10 * time.Minute).Format(time.RFC3339Nano),
		"unreadable":        "soon",
	} {
		t.Run(name, func(t *testing.T) {
			if code := post(time.Now()); code != 204 {
				t.Fatalf("save = %d", code)
			}
			envelope := func(org string) string {
				data, err := json.Marshal(map[string]any{"observed_at": observed, "organization": org, "bonus": raw})
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			if code := extensionRequest(handler, "POST", "/v1/duet-bonus", extensionAddress, ExtensionOrigins[0], envelope("org-9")).Code; code != 400 {
				t.Fatalf("untracked = %d, want 400", code)
			}
			if got := DuetBonusFor("claude", "org-1", time.Now()); !got.DispatchAllowed {
				t.Fatalf("another organization's post revoked this one: %+v", got)
			}
			if code := extensionRequest(handler, "POST", "/v1/duet-bonus", extensionAddress, ExtensionOrigins[0], envelope("org-1")).Code; code != 400 {
				t.Fatalf("status = %d, want 400", code)
			}
			if got := DuetBonusFor("claude", "org-1", time.Now()); got.DispatchAllowed || got.Balance != nil {
				t.Fatalf("after a post with time %q = %+v", observed, got)
			}
		})
	}
}
