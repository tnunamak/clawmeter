package main

import (
	"os"
	"os/exec"
	"path/filepath"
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
			wantCode := wantCode
			if mode == "--check" {
				wantCode = 2 // 1 is a warning there
			}
			if code != wantCode || err != wantErr || out != "" {
				t.Errorf("%s %v: exit=%d stderr=%q stdout=%q; want %d %q and empty stdout", mode, filter, code, err, out, wantCode, wantErr)
			}
		}
	}
}

// A tool that you turned on yourself and that cannot be read is an error of that tool, not an absent one.
func TestCheckOfOneToolKeepsItsError(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	auth := filepath.Join(home, ".codex", "auth.json")
	if err := os.MkdirAll(filepath.Dir(auth), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth, []byte(`{"tokens":{"access_token":"invented"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runWithHome(t, bin, home, "providers", "enable", "codex"); code != 0 {
		t.Fatalf("enable: exit=%d %s", code, stderr)
	}
	for _, args := range [][]string{{"--check"}, {"--check", "--provider", "codex"}} {
		cmd := exec.Command(bin, args...)
		cmd.Dir = home
		// Nothing answers at this proxy, so no request leaves this computer.
		cmd.Env = append(cmd.Environ(), "HOME="+home, "USERPROFILE="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
			"APPDATA="+filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"), "CODEX_HOME="+filepath.Dir(auth),
			"HTTPS_PROXY=http://127.0.0.1:9", "NO_PROXY=")
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != 2 || strings.Contains(string(out), "no active providers") {
			t.Errorf("%v: exit=%d output=%q; want 2 for the error of the tool itself", args, code, out)
		}
	}
}
