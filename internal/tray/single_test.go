//go:build tray

package tray

import (
	"path/filepath"
	"testing"
	"time"
)

// Two trays give every warning twice, so a second one must not start.
func TestOnlyOneTrayRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", trayLockName)
	release, ok := takeTrayLock(path, 0)
	if !ok {
		t.Fatal("the first tray did not start")
	}
	if _, second := takeTrayLock(path, 20*time.Millisecond); second {
		t.Fatal("a second tray started beside the first")
	}
	// A tray restarting after an update waits for the old one to end.
	go func() {
		time.Sleep(20 * time.Millisecond)
		release()
	}()
	again, ok := takeTrayLock(path, 10*time.Second)
	if !ok {
		t.Fatal("no tray started after the first ended")
	}
	again()
}
