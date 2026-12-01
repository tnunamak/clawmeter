package opencode

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestBudgetWindowNameStaysWithItsID(t *testing.T) {
	limit, spent := 50.0, 12.5
	makeBudget := func(id string) budget {
		return budget{ID: id, Limit: &limit, Spent: &spent, ResetsAt: json.RawMessage("1800300000000")}
	}
	pinned := makeBudget("opaque-budget-private")
	digest := sha256.Sum256([]byte(pinned.ID))
	want := fmt.Sprintf("budget-%x", digest[:4])
	for _, ids := range [][]budget{{pinned}, {pinned, makeBudget("earlier")}, {pinned}} {
		windows, err := budgetWindows(ids)
		if err != nil {
			t.Fatal(err)
		}
		name := windows[len(windows)-1].Name
		if name != want || strings.Contains(name, pinned.ID) {
			t.Fatalf("budget name %q, expected stable opaque name %q", name, want)
		}
	}
	for _, invalid := range [][]budget{{makeBudget("")}, {pinned, pinned}} {
		if _, err := budgetWindows(invalid); err == nil || !strings.Contains(err.Error(), "malformed usage response") {
			t.Fatalf("invalid budget IDs should be rejected, got %v", err)
		}
	}
}
