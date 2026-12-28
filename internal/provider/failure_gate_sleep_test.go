package provider

import (
	"testing"
	"time"
	"unsafe"
)

// wallBack turns a stored deadline into what it is after the computer slept
// for d: Linux and macOS stop Go's monotonic clock during sleep, so only the
// wall clock moves toward the deadline. A value without a monotonic half is
// moved as a whole.
func wallBack(t *testing.T, deadline time.Time, d time.Duration) time.Time {
	t.Helper()
	if deadline == deadline.Round(0) {
		return deadline.Add(-d)
	}
	moved := deadline
	// time.Time starts with its wall word: the seconds sit above 30 bits of
	// nanoseconds.
	*(*uint64)(unsafe.Pointer(&moved)) -= uint64(d/time.Second) << 30
	if awake, wall := deadline.Sub(moved), deadline.Round(0).Sub(moved.Round(0)); awake != 0 || wall != d {
		t.Fatalf("cannot simulate sleep with this Go version: monotonic %v, wall %v", awake, wall)
	}
	return moved
}

func TestFailureGate_WaitEndsDuringSleep(t *testing.T) {
	g := NewFailureGate()
	for range skipAfterFailures {
		g.ShouldSurfaceError("claude", false)
	}
	if !g.InBackoff("claude") {
		t.Fatal("no wait after repeated failures")
	}
	g.nextPoll["claude"] = wallBack(t, g.nextPoll["claude"], 8*time.Hour)
	if g.InBackoff("claude") {
		t.Fatal("a five-minute wait is still on after eight hours of sleep")
	}
}

// A clock set back must not stretch a wait past the longest one.
func TestFailureGate_WaitSurvivesAClockSetBack(t *testing.T) {
	g := NewFailureGate()
	for range skipAfterFailures {
		g.ShouldSurfaceError("claude", false)
	}
	g.nextPoll["claude"] = g.nextPoll["claude"].Add(6 * time.Hour)
	if g.InBackoff("claude") {
		t.Fatal("a wait of six hours is honoured after the clock was set back")
	}
}
