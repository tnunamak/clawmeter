package claudeweb

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestOAuthDuetBonusIsShownButNeverAllowsDuet(t *testing.T) {
	isolateUserCache(t)
	now := time.Now()
	raw := liveDuetPayload()
	raw["resets_at"] = now.Add(24 * time.Hour).UTC().Format(time.RFC3339)
	raw["ends_at"] = now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	full, _ := json.Marshal(raw) // every field the usage read returns

	// Null, today's value for every account, records nothing.
	if err := RecordOAuthDuet("claude", "org-1", json.RawMessage("null"), now); err != nil {
		t.Fatal(err)
	}
	if got := DuetBonusFor("claude", "org-1", now); got.OAuthReportedAt != nil || got.Summary() != "" {
		t.Fatalf("a null OAuth field was recorded: %+v", got)
	}

	if err := RecordOAuthDuet("claude", "org-1", full, now); err != nil {
		t.Fatal(err)
	}
	got := DuetBonusFor("claude", "org-1", now)
	if got.OAuthReportedAt == nil || got.Known || got.Live || got.DispatchAllowed || got.Reason != DuetNoReading {
		t.Fatalf("an OAuth bonus allowed Duet or became a reading: %+v", got)
	}
	if !strings.Contains(got.Summary(), "Claude Code last sent a Duet field") {
		t.Fatalf("summary = %q", got.Summary())
	}
	// It belongs to the organization it was read for.
	if other := DuetBonusFor("claude", "org-2", now); other.OAuthReportedAt != nil {
		t.Fatalf("another organization saw the report: %+v", other)
	}

	// A browser reading still decides; the report rides along.
	if err := writeDuetRevoked("claude", "org-1", now); err != nil {
		t.Fatal(err)
	}
	if got := DuetBonusFor("claude", "org-1", now); got.DispatchAllowed || got.OAuthReportedAt == nil {
		t.Fatalf("bonus = %+v", got)
	}

	// An unreadable bonus is recorded too, so a format change is seen.
	if err := RecordOAuthDuet("claude:dondo", "org-3", json.RawMessage(`{"remaining":"lots"}`), now); err != nil {
		t.Fatal(err)
	}
	if got := DuetBonusFor("claude:dondo", "org-3", now); got.OAuthReportedAt == nil || got.DispatchAllowed {
		t.Fatalf("unreadable OAuth bonus = %+v", got)
	}
}
