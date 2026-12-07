package claudeweb

import (
	"encoding/json"
	"testing"
	"time"
)

func TestOAuthDuetBonusIsSavedOnlyWhenReadable(t *testing.T) {
	isolateUserCache(t)
	now := time.Now()
	raw := liveDuetPayload()
	raw["resets_at"] = now.Add(24 * time.Hour).UTC().Format(time.RFC3339)
	raw["ends_at"] = now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	full, _ := json.Marshal(raw) // every field the usage read returns

	// Null, today's value for every account, saves nothing.
	if err := SaveOAuthDuet("claude", "org-1", json.RawMessage("null"), now, now); err != nil {
		t.Fatal(err)
	}
	if got := DuetBonusFor("claude", "org-1", now); got.Known {
		t.Fatalf("a null OAuth field made a reading: %+v", got)
	}

	if err := SaveOAuthDuet("claude", "org-1", full, now, now); err != nil {
		t.Fatal(err)
	}
	got := DuetBonusFor("claude", "org-1", now)
	if !got.DispatchAllowed || got.Balance == nil || *got.Balance != 500 {
		t.Fatalf("OAuth bonus = %+v", got)
	}

	// A later null or unreadable field leaves the reading to the extension.
	later := now.Add(time.Second)
	if err := SaveOAuthDuet("claude", "org-1", nil, later, later); err != nil {
		t.Fatal(err)
	}
	if err := SaveOAuthDuet("claude", "org-1", json.RawMessage(`{"remaining":"lots"}`), later, later); err == nil {
		t.Fatal("an unreadable OAuth bonus was accepted")
	}
	if got := DuetBonusFor("claude", "org-1", later); !got.DispatchAllowed {
		t.Fatalf("an empty or unreadable OAuth field revoked the reading: %+v", got)
	}

	// A readable later bonus follows the gate like an extension post.
	raw["remaining_dollars"] = 10
	low, _ := json.Marshal(raw)
	if err := SaveOAuthDuet("claude", "org-1", low, later, later); err != nil {
		t.Fatal(err)
	}
	if got := DuetBonusFor("claude", "org-1", later); got.DispatchAllowed || got.Reason != DuetBelowMargin {
		t.Fatalf("low OAuth bonus = %+v", got)
	}
}

func TestOAuthAndExtensionDuetReadingsKeepTheirOwnFiles(t *testing.T) {
	isolateUserCache(t)
	now := time.Now()
	raw := liveDuetPayload()
	raw["resets_at"] = now.Add(24 * time.Hour).UTC().Format(time.RFC3339)
	raw["ends_at"] = now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	full, _ := json.Marshal(raw)
	at := now.Add(-time.Minute)

	// An OAuth reading at the same moment as a browser read with no bonus
	// loses: the browser's revocation wins a tie.
	if err := writeDuetRevoked("claude", "org-1", at); err != nil {
		t.Fatal(err)
	}
	if err := SaveOAuthDuet("claude", "org-1", full, at, now); err != nil {
		t.Fatal(err)
	}
	if got := DuetBonusFor("claude", "org-1", now); got.DispatchAllowed {
		t.Fatalf("an OAuth reading at the revocation's moment reopened Duet: %+v", got)
	}
	// A strictly later OAuth reading is new evidence and counts.
	if err := SaveOAuthDuet("claude", "org-1", full, at.Add(time.Second), now); err != nil {
		t.Fatal(err)
	}
	if got := DuetBonusFor("claude", "org-1", now); !got.DispatchAllowed {
		t.Fatalf("a later OAuth reading did not count: %+v", got)
	}
	// The browser's revocation file is untouched by the OAuth writer, so a
	// later browser read with no bonus closes Duet again.
	if saved, err := ReadDuetFor("claude"); err != nil || !saved.Revoked {
		t.Fatalf("OAuth writer replaced the browser's reading: %+v, %v", saved, err)
	}
	if err := writeDuetRevoked("claude", "org-1", at.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := DuetBonusFor("claude", "org-1", now); got.DispatchAllowed {
		t.Fatalf("a later browser revocation was ignored: %+v", got)
	}
	// An older OAuth reading never replaces a newer one, and a time outside
	// the reading age is refused without writing.
	if err := SaveOAuthDuet("claude", "org-1", full, at, now); err != nil {
		t.Fatal(err)
	}
	if got, _ := readOAuthDuetFor("claude"); !got.ObservedAt.Equal(at.Add(time.Second)) {
		t.Fatalf("an older OAuth reading replaced a newer one: %v", got.ObservedAt)
	}
	for _, bad := range []time.Time{{}, now.Add(time.Second), now.Add(-DuetMaxAge)} {
		if SaveOAuthDuet("claude", "org-1", full, bad, now) == nil {
			t.Fatalf("accepted observation time %v", bad)
		}
	}
}
