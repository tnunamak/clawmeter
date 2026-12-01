package main

import (
	"strings"
	"testing"
)

func TestConfigSetPollIntervalRejectsTrailingText(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	stdout, stderr, code := runWithHome(t, bin, home, "config", "set", "poll_interval", "999seconds")
	if code == 0 || !strings.Contains(stderr, "invalid value") || strings.Contains(stdout, "Set poll_interval") {
		t.Fatalf("non-numeric poll interval: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runWithHome(t, bin, home, "config", "set", "poll_interval", "999")
	if code != 0 || !strings.Contains(stdout, "Set poll_interval = 999") {
		t.Fatalf("numeric poll interval: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
