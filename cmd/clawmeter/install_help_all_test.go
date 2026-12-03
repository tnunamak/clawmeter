package main

import (
	"strings"
	"testing"
)

func TestSetupAllHelpNamesWhatItInstalls(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	stdout, stderr, code := runWithHome(t, bin, home, "setup", "--help")
	if code != 0 {
		t.Fatalf("setup --help: exit %d (%s)", code, stderr)
	}
	help := stdout + stderr
	i := strings.Index(help, "-all")
	if i < 0 {
		t.Fatalf("setup --help omitted --all: %s", help)
	}
	line := strings.SplitN(help[i:], "\n", 3)
	if len(line) < 2 || !strings.Contains(line[0]+" "+line[1], "Claude statusline") || strings.Contains(help, "supported local integrations") {
		t.Fatalf("setup --help did not identify what --all installs: %s", help)
	}

	stdout, stderr, code = runWithHome(t, bin, home, "setup", "--dry-run", "--all")
	if code != 0 || !strings.Contains(stdout, "--all selects the Claude statusline") ||
		!strings.Contains(stdout, "clawmeter setup --tmux") ||
		!strings.Contains(stdout, "clawmeter setup --browser-extension") {
		t.Fatalf("setup --all: exit %d, stdout=%s, stderr=%s", code, stdout, stderr)
	}
}
