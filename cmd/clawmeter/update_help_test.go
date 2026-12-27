package main

import (
	"os"
	"strings"
	"testing"
)

func TestUpdateArgumentsDoNotRunUpdaterOrCleanup(t *testing.T) {
	bin := buildBinary(t) // dev build cannot reach the release service on the old path.
	home := t.TempDir()
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"long-help", []string{"--help"}, 0},
		{"short-help", []string{"-h"}, 0},
		{"word-help", []string{"help"}, 0},
		{"unknown", []string{"--wat"}, 1},
		{"extra", []string{"help", "extra"}, 1},
		{"word", []string{"install"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(bin+".old", []byte("preserve"), 0o600); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, code := runWithHome(t, bin, home, append([]string{"update"}, tc.args...)...)
			if code != tc.code || !strings.Contains(stdout+stderr, "Usage: clawmeter update") {
				t.Errorf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			if old, err := os.ReadFile(bin + ".old"); err != nil || string(old) != "preserve" {
				t.Errorf("argument-only update changed prior executable: %q, %v", old, err)
			}
		})
	}
}
