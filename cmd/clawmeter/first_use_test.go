package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStatuslineAnswersWhileItsInputStaysOpen(t *testing.T) {
	bin, home := buildBinary(t), t.TempDir()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	for _, args := range [][]string{{"statusline"}, {"statusline", "--chain", "not-a-chain"}} {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(isolatedEnv(home), "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
		cmd.Stdin = reader
		done := make(chan error, 1)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Fatalf("%v never answered while its input stayed open", args)
		}
	}
}

func isolatedEnv(home string) []string {
	return []string{"HOME=" + home, "USERPROFILE=" + home, "APPDATA=" + home, "LOCALAPPDATA=" + home,
		"XDG_CONFIG_HOME=" + home, "XDG_CACHE_HOME=" + home, "XDG_DATA_HOME=" + home, "XDG_STATE_HOME=" + home, "PATH=" + home}
}

func TestFirstUseNamesTheNextStep(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the invented home has no login shell on Windows")
	}
	bin, home := buildBinary(t), t.TempDir()
	const want = "No service is active yet. Sign in to Claude Code or Codex"
	if out, _, code := runWithHome(t, bin, home); code != 0 || !strings.HasPrefix(out, want) {
		t.Errorf("clawmeter: exit=%d %q", code, out)
	}
	out, _, _ := runWithHome(t, bin, home, "doctor")
	if !strings.HasPrefix(out, "Clawmeter doctor\n\n"+want) {
		t.Errorf("doctor does not start with the next step: %.200q", out)
	}
	if out, _, code := runWithHome(t, bin, home, "--json"); code != 0 || !strings.Contains(out, `"no active providers"`) {
		t.Errorf("--json changed: exit=%d %q", code, out)
	}
	if _, stderr, code := runWithHome(t, bin, home, "config", "enable", "openrouter"); code != 0 {
		t.Fatal(stderr)
	}
	if out, _, _ := runWithHome(t, bin, home, "doctor"); !strings.Contains(out, "No service is ready yet.") || strings.Contains(out, want) {
		t.Errorf("doctor does not say that the enabled service lacks something: %.300q", out)
	}
	if out, _, _ := runWithHomeEnv(t, bin, home, []string{"OPENROUTER_API_KEY=invented"}, "doctor"); !strings.Contains(out, "Available providers:") || strings.Contains(out, want) {
		t.Error("doctor still says that no service is active after one was enabled")
	}
}

func TestHelpNamesTheCommand(t *testing.T) {
	bin := buildBinary(t)
	for name, want := range map[string]string{"status": "-agent", "statusline": "-chain", "setup": "-browser-extension",
		"config": "Usage: clawmeter config", "providers": "Usage: clawmeter providers"} {
		out, stderr, code := runWithHome(t, bin, t.TempDir(), "help", name)
		if code != 0 || !strings.Contains(out+stderr, want) || strings.Contains(out, "Tray flags:") {
			t.Errorf("help %s: exit=%d %.200q", name, code, out+stderr)
		}
	}
	if out, _, code := runWithHome(t, bin, t.TempDir(), "help", "update"); code != 0 || !strings.Contains(out, "Tray flags:") {
		t.Errorf("help update must only show the general help: exit=%d", code)
	}
}
