//go:build tray

package tray

import (
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
)

func TestHugeConfiguredPollIntervalCannotWrapTrayTimer(t *testing.T) {
	huge := int(^uint(0) >> 1)
	if int64(huge) <= 2147483647 {
		t.Skip("32-bit int cannot overflow time.Duration when converted to seconds")
	}
	var next time.Duration
	resetPollIntervalIfChanged(300, huge, func(d time.Duration) { next = d })
	if next < time.Duration(config.MinimumPollIntervalSeconds)*time.Second {
		t.Fatalf("poll timer got invalid duration %v", next)
	}
	if age := config.ReadingMaxAge(huge); age <= next {
		t.Fatalf("reading age %v does not cover poll interval %v", age, next)
	}
}
