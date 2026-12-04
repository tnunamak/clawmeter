//go:build tray

package tray

import (
	"testing"
	"time"
)

func TestTrayExtensionOfferIgnoresContactAfterTheCurrentClock(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	contact := now.Add(time.Hour)
	if !offerExtension(false, contact, now) {
		t.Fatal("future contact should not hide setup when the extension folder does not exist")
	}
	if offerExtension(true, contact, now) {
		t.Fatal("an existing setup folder still suppresses the prompt")
	}
	if offerExtension(false, now.Add(-time.Hour), now) {
		t.Fatal("a real recent contact still suppresses the prompt")
	}
}
