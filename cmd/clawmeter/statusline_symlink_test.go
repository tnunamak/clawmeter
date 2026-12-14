package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSetupClaudeStatuslinePreservesRelativeSettingsSymlink(t *testing.T) {
	dir := t.TempDir()
	settingsDir := filepath.Join(dir, ".claude")
	targetDir := filepath.Join(dir, "shared")
	for _, path := range []string{settingsDir, targetDir} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	settings := filepath.Join(settingsDir, "settings.json")
	target := filepath.Join(targetDir, "owner-settings.json")
	targetLink := filepath.Join(targetDir, "alias.json")
	relativeTarget := filepath.Join("..", "shared", "alias.json")
	makeSettingsTestSymlink(t, relativeTarget, settings)
	makeSettingsTestSymlink(t, "owner-settings.json", targetLink)
	const original = `{"theme":"dark"}`
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(target, 0o640); err != nil {
			t.Fatal(err)
		}
	}

	if result := setupClaudeStatuslineAt(settings, true, false); result.Status != "would change" || !result.Changed {
		t.Fatalf("preview = %#v", result)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != original {
		t.Fatalf("preview changed target: %q, %v", got, err)
	}
	if result := setupClaudeStatuslineAt(settings, false, false); result.Status != "installed" || !result.Changed {
		t.Fatalf("install = %#v", result)
	}
	for _, link := range []struct{ path, want string }{{settings, relativeTarget}, {targetLink, "owner-settings.json"}} {
		if got, err := os.Readlink(link.path); err != nil || got != link.want {
			t.Errorf("link %s = %q, %v; want %q", link.path, got, err, link.want)
		}
	}
	backups, err := filepath.Glob(settings + ".before-clawmeter-statusline.*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups beside settings link = %v, %v", backups, err)
	}
	if data, err := os.ReadFile(backups[0]); err != nil || string(data) != original {
		t.Errorf("backup does not contain original target: %q, %v", data, err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	var updated struct {
		Theme      string
		StatusLine struct{ Type, Command string }
	}
	if err := json.Unmarshal(got, &updated); err != nil || updated.Theme != "dark" ||
		updated.StatusLine.Type != "command" || updated.StatusLine.Command != clawmeterStatuslineCommand {
		t.Errorf("unexpected target contents: %q, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o640 {
			t.Errorf("target mode = %o; want 640", mode)
		}
	}
	if result := setupClaudeStatuslineAt(settings, false, false); result.Status != "ok" || result.Changed {
		t.Errorf("repeat install = %#v", result)
	}
}

func TestSetupClaudeStatuslineDoesNotReplaceDanglingSettingsSymlink(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	const target = "missing-settings.json"
	makeSettingsTestSymlink(t, target, settings)

	for _, dryRun := range []bool{true, false} {
		if result := setupClaudeStatuslineAt(settings, dryRun, false); result.Status != "error" || result.Changed {
			t.Errorf("setup dry-run=%v = %#v; want error with no change", dryRun, result)
		}
	}
	if got, err := os.Readlink(settings); err != nil || got != target {
		t.Errorf("dangling link = %q, %v; want %q", got, err, target)
	}
	if _, err := os.Stat(filepath.Join(dir, target)); !os.IsNotExist(err) {
		t.Errorf("dangling link target was created: %v", err)
	}
}

func makeSettingsTestSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
}
