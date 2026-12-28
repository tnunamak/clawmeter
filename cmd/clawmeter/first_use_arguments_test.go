package main

import (
	"strings"
	"testing"
)

func TestFirstUseRejectsIgnoredReadArguments(t *testing.T) {
	bin := buildBinary(t)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"source without provider", []string{"status", "--source", "invented"}, "--source requires --provider"},
		{"shortcut source without provider", []string{"--source", "invented"}, "--source requires --provider"},
		{"agent source without provider", []string{"status", "--agent", "--source", "invented"}, "--source requires --provider"},
		{"check source without provider", []string{"--check", "--source", "invented"}, "--source requires --provider"},
		{"statusline extra", []string{"statusline", "extra"}, "statusline does not take positional arguments"},
		{"provider extra", []string{"codex", "extra"}, "does not take positional arguments"},
		{"provider trailing flag", []string{"codex", "extra", "--json"}, "does not take positional arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			out, stderr, code := runWithHome(t, bin, home, tc.args...)
			if code != 2 || out != "" || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit=%d, stdout=%q, stderr=%q; want exit 2 and %q", code, out, stderr, tc.want)
			}
		})
	}
}
