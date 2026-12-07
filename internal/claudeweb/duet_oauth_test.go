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
