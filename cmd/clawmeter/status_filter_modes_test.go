package main

import (
	"strings"
	"testing"
)

func TestStatusSummaryModesValidateProviderAndSource(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	for _, filter := range [][]string{
		{"--provider", "missing-fixture"},
		{"--provider", "codex", "--source", "missing-fixture"},
	} {
		_, wantErr, wantCode := runWithHome(t, bin, home, append([]string{"status"}, filter...)...)
		if wantCode == 0 || !strings.Contains(wantErr, "missing-fixture") {
			t.Fatalf("normal status did not reject fixture: code=%d err=%q", wantCode, wantErr)
		}
		for _, mode := range []string{"--agent", "--check"} {
			out, err, code := runWithHome(t, bin, home, append([]string{mode}, filter...)...)
			if code != wantCode || err != wantErr || out != "" {
				t.Errorf("%s %v: exit=%d stderr=%q stdout=%q; want %d %q and empty stdout", mode, filter, code, err, out, wantCode, wantErr)
			}
		}
	}
}
