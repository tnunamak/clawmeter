package main

import (
	"strings"
	"testing"
)

func TestConfigSetThresholdsAndUpdatesRejectTrailingText(t *testing.T) {
	bin := buildBinary(t)
	cases := []struct {
		key, value, wantError string
	}{
		{"warning_threshold", "85junk", "invalid value"},
		{"critical_threshold", "99 note", "invalid value"},
		{"check_for_updates", "true note", "invalid value"},
		{"warning_threshold", "101", "must be 0-100"},
		{"critical_threshold", "0", "must be greater than warning_threshold"},
	}
	for _, tc := range cases {
		t.Run(tc.key+"/"+tc.value, func(t *testing.T) {
			home := t.TempDir()
			before, beforeErr, beforeCode := runWithHome(t, bin, home, "config", "show")
			if beforeCode != 0 {
				t.Fatalf("config show before: exit=%d stdout=%q stderr=%q", beforeCode, before, beforeErr)
			}
			out, errOut, code := runWithHome(t, bin, home, "config", "set", tc.key, tc.value)
			if code == 0 || !strings.Contains(errOut, tc.wantError) || strings.Contains(out+errOut, "Set ") {
				t.Fatalf("invalid config set: exit=%d stdout=%q stderr=%q", code, out, errOut)
			}
			after, afterErr, afterCode := runWithHome(t, bin, home, "config", "show")
			if afterCode != 0 || after != before {
				t.Fatalf("config changed on refusal: exit=%d before=%q after=%q stderr=%q", afterCode, before, after, afterErr)
			}
		})
	}
	t.Run("valid values persist", func(t *testing.T) {
		home := t.TempDir()
		for _, tc := range []struct{ key, value, setting string }{
			{"critical_threshold", "99", "Critical threshold: 99%"},
			{"warning_threshold", "85", "Warning threshold: 85%"},
			{"check_for_updates", "false", "Check for updates: false"},
			{"check_for_updates", "true", "Check for updates: true"},
		} {
			out, errOut, code := runWithHome(t, bin, home, "config", "set", tc.key, tc.value)
			if code != 0 || !strings.Contains(out, "Set "+tc.key+" = "+tc.value) {
				t.Fatalf("valid config set: exit=%d stdout=%q stderr=%q", code, out, errOut)
			}
			show, showErr, showCode := runWithHome(t, bin, home, "config", "show")
			if showCode != 0 || !strings.Contains(show, tc.setting) {
				t.Fatalf("valid setting did not persist: exit=%d stdout=%q stderr=%q", showCode, show, showErr)
			}
		}
	})
}
