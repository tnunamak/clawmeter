package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSetupTmuxIntegration_RefreshFailureWarnsAfterInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tmux integration requires a POSIX shell")
	}
	integrationTestHome(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("TMUX", "fixture")
	const script = `#!/bin/sh
case "$1" in
show-options|show) printf '%s\n' "old status" ;;
set) exit 0 ;;
refresh-client) exit 23 ;;
*) exit 99 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	result := setupTmuxIntegration(false)
	if result.Status != "installed" || !result.Changed || !strings.Contains(result.Detail, "refresh warning") {
		t.Fatalf("expected an installed result with a refresh warning, got %#v", result)
	}
}

func TestTmuxStatusRightWithClawmeter_PrependsAndIsIdempotent(t *testing.T) {
	existing := "#(/home/user/custom.sh) #[fg=white]%H:%M"
	next, changed := tmuxStatusRightWithClawmeter(existing)
	if !changed {
		t.Fatal("expected first install to change status-right")
	}
	if !strings.Contains(next, "#("+clawmeterStatuslineCommand+")") {
		t.Fatalf("missing clawmeter segment: %s", next)
	}
	if !strings.HasSuffix(next, existing) {
		t.Fatalf("did not preserve existing status-right suffix: %s", next)
	}

	again, changed := tmuxStatusRightWithClawmeter(next)
	if changed {
		t.Fatal("expected second install to be idempotent")
	}
	if again != next {
		t.Fatalf("idempotent call changed status-right:\n%s\n%s", next, again)
	}
}

func TestMergeClaudeStatusLine_CreatesSettings(t *testing.T) {
	out, changed, err := mergeClaudeStatusLine(nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected empty settings to change")
	}

	var settings map[string]any
	if err := json.Unmarshal(out, &settings); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	statusLine, ok := settings["statusLine"].(map[string]any)
	if !ok {
		t.Fatalf("missing statusLine: %#v", settings)
	}
	if statusLine["command"] != clawmeterStatuslineCommand {
		t.Fatalf("wrong statusline command: %#v", statusLine)
	}
}

func TestMergeClaudeStatusLine_PreservesExistingSettings(t *testing.T) {
	input := []byte(`{"permissions":{"allow":["Bash(go test ./...)"]},"model":"sonnet"}`)
	out, changed, err := mergeClaudeStatusLine(input, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected missing statusLine to change")
	}

	var settings map[string]any
	if err := json.Unmarshal(out, &settings); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if settings["model"] != "sonnet" {
		t.Fatalf("model setting was not preserved: %#v", settings)
	}
	if !reflect.DeepEqual(settings["permissions"], map[string]any{"allow": []any{"Bash(go test ./...)"}}) {
		t.Fatalf("permissions setting was not preserved: %#v", settings)
	}
}

func TestMergeClaudeStatusLine_IsIdempotent(t *testing.T) {
	input := []byte(`{"statusLine":{"type":"command","command":"clawmeter statusline"},"theme":"dark"}` + "\n")
	out, changed, err := mergeClaudeStatusLine(input, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("expected already-installed settings to be unchanged")
	}
	if string(out) != string(input) {
		t.Fatalf("idempotent merge changed bytes:\n%s\n%s", input, out)
	}
}

func TestSetupClaudeStatuslineIntegration_WritesIsolatedHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))

	result := setupClaudeStatuslineIntegration(false, false)
	if result.Status != "installed" {
		t.Fatalf("expected installed, got %#v", result)
	}

	path, err := claudeSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), clawmeterStatuslineCommand) {
		t.Fatalf("settings missing command: %s", data)
	}

	result = setupClaudeStatuslineIntegration(false, false)
	if result.Status != "ok" {
		t.Fatalf("expected idempotent ok, got %#v", result)
	}
}

func integrationTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))
	return home
}

func TestClaudeSettingsUserLevelAndLegacyNotice(t *testing.T) {
	home := integrationTestHome(t)
	dir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "settings.local.json")
	data := []byte(`{"statusLine":{"type":"command","command":"clawmeter statusline"}}`)
	if err := os.WriteFile(legacy, data, 0o600); err != nil {
		t.Fatal(err)
	}
	result := setupClaudeStatuslineIntegration(false, false)
	if result.Status != "installed" {
		t.Errorf("expected user-level install, got %#v", result)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); err != nil {
		t.Errorf("missing user-level settings.json: %v", err)
	}
	got, err := os.ReadFile(legacy)
	if err != nil || string(got) != string(data) {
		t.Errorf("legacy file changed: %q, %v", got, err)
	}
	if !strings.Contains(result.Detail, "settings.local.json") {
		t.Errorf("missing legacy notice: %#v", result)
	}
}

func TestClaudeNullSettings(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("null settings must not panic: %v", r)
		}
	}()
	out, changed, err := mergeClaudeStatusLine([]byte("null"), false)
	if err != nil || !changed || !json.Valid(out) {
		t.Fatalf("null should become object: %q, %v, %v", out, changed, err)
	}
}

func TestClaudeCustomStatuslinePreserved(t *testing.T) {
	for _, input := range []string{
		`{"statusLine":"custom"}`,
		`{"statusLine":null}`,
	} {
		t.Run(input, func(t *testing.T) {
			out, changed, err := mergeClaudeStatusLine([]byte(input), false)
			if err != nil || changed || string(out) != input {
				t.Errorf("custom statusLine changed: %q, %v, %v", out, changed, err)
			}
		})
	}
}

func TestClaudeCustomStatuslineOutput(t *testing.T) {
	integrationTestHome(t)
	path, err := claudeSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	input := []byte(`{"statusLine":{"type":"command","command":"custom 'quoted'","padding":2}}`)
	if err := os.WriteFile(path, input, 0o600); err != nil {
		t.Fatal(err)
	}
	result := setupClaudeStatuslineIntegration(false, false)
	if !result.Changed || result.Status != "installed" {
		t.Fatalf("custom statusline must be chained: %#v", result)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if prior := priorStatuslineForTest(t, got); prior != "custom 'quoted'" {
		t.Fatalf("original command was not preserved: %q", prior)
	}
	if !strings.Contains(string(got), `"padding": 2`) {
		t.Fatalf("unrelated statusline configuration lost: %s", got)
	}
	if result := claudeStatuslineStatus(); result.Status != "installed" {
		t.Errorf("chained command not reported installed: %#v", result)
	}
	if again := setupClaudeStatuslineIntegration(false, false); again.Changed || again.Status != "ok" {
		t.Fatalf("repeat install should not chain again: %#v", again)
	}
}

func priorStatuslineForTest(t *testing.T, data []byte) string {
	t.Helper()
	var settings struct {
		StatusLine struct {
			Command string `json:"command"`
		} `json:"statusLine"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	encoded, ok := strings.CutPrefix(settings.StatusLine.Command, statuslineChainPrefix)
	if !ok {
		t.Fatalf("not an installed chain: %q", settings.StatusLine.Command)
	}
	prior, ok := decodeStatuslineChain(encoded)
	if !ok {
		t.Fatal("invalid installed chain")
	}
	return prior
}

func TestClaudeBackupFailureAborts(t *testing.T) {
	integrationTestHome(t)
	path, err := claudeSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	input := []byte(`{"theme":"dark"}`)
	if err := os.WriteFile(path, input, 0o600); err != nil {
		t.Fatal(err)
	}
	// Block every timestamp the current backup implementation can choose during this test.
	now := time.Now()
	for i := -5; i <= 120; i++ {
		backup := path + ".before-clawmeter-statusline." + now.Add(time.Duration(i)*time.Second).Format("20060102150405")
		if err := os.Mkdir(backup, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	result := setupClaudeStatuslineIntegration(false, false)
	if result.Status != "error" || result.Changed {
		t.Errorf("backup failure must abort: %#v", result)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(input) {
		t.Errorf("settings changed despite failed backup: %s", got)
	}
}

func TestClaudeSettingsAtomicReplacement(t *testing.T) {
	integrationTestHome(t)
	path, err := claudeSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	input := []byte(`{"theme":"dark"}`)
	if err := os.WriteFile(path, input, 0o600); err != nil {
		t.Fatal(err)
	}
	link := path + ".original"
	if err := os.Link(path, link); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if err := os.WriteFile(path+".tmp", []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := setupClaudeStatuslineIntegration(false, false)
	if result.Status != "installed" {
		t.Fatalf("install failed: %#v", result)
	}
	got, _ := os.ReadFile(link)
	if string(got) != string(input) {
		t.Errorf("original inode was truncated instead of atomic replacement: %s", got)
	}
	got, _ = os.ReadFile(path + ".tmp")
	if string(got) != "sentinel" {
		t.Errorf("fixed temporary path was overwritten: %s", got)
	}
}

func TestClaudeForceStillPreservesCustomStatusline(t *testing.T) {
	integrationTestHome(t)
	path, err := claudeSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	input := []byte(`{"statusLine":{"type":"command","command":"custom"},"theme":"dark"}`)
	if err := os.WriteFile(path, input, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := setupClaudeStatuslineIntegration(true, true); got.Status != "would change" {
		t.Fatalf("force preview: %#v", got)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(input) {
		t.Fatal("dry run changed settings")
	}
	result := setupClaudeStatuslineIntegration(false, true)
	if result.Status != "installed" || !result.Changed {
		t.Fatalf("force did not install: %#v", result)
	}
	got, _ = os.ReadFile(path)
	if priorStatuslineForTest(t, got) != "custom" || !strings.Contains(string(got), "dark") {
		t.Errorf("existing command or unrelated settings lost: %s", got)
	}
	backups, err := filepath.Glob(path + ".before-clawmeter-statusline.*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("missing backup: %v, %v", backups, err)
	}
	got, _ = os.ReadFile(backups[0])
	if string(got) != string(input) {
		t.Fatal("backup did not preserve original")
	}
}

type fakeTmuxBackup struct {
	n        int
	writeErr error
	closeErr error
	closed   bool
}

func (f *fakeTmuxBackup) Write(_ []byte) (int, error) { return f.n, f.writeErr }
func (f *fakeTmuxBackup) Close() error {
	f.closed = true
	return f.closeErr
}

func TestWriteTmuxBackupDoesNotPublishAnIncompleteBackup(t *testing.T) {
	failed := errors.New("fake disk error")
	for _, tc := range []struct {
		name    string
		file    fakeTmuxBackup
		wantErr error
	}{
		{"partial with error", fakeTmuxBackup{n: 1, writeErr: failed}, failed},
		{"short without error", fakeTmuxBackup{n: 1}, io.ErrShortWrite},
		{"close error", fakeTmuxBackup{n: 4, closeErr: failed}, failed},
		{"complete", fakeTmuxBackup{n: 4}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			published := false
			err := writeTmuxBackup(&tc.file, "test", func() error {
				if !tc.file.closed {
					t.Fatal("backup published before close")
				}
				published = true
				return nil
			})
			if !errors.Is(err, tc.wantErr) || published != (tc.wantErr == nil) || !tc.file.closed {
				t.Fatalf("err=%v published=%v closed=%v, want error %v", err, published, tc.file.closed, tc.wantErr)
			}
		})
	}
}

func fakeTmux(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("tmux integration requires a POSIX shell")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("TMUX", "fixture")
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestTmuxStatusRightTimesOut(t *testing.T) {
	fakeTmux(t, "#!/bin/sh\nwhile :; do :; done\n")
	old := tmuxTimeout
	tmuxTimeout = 50 * time.Millisecond
	defer func() { tmuxTimeout = old }()
	start := time.Now()
	_, err := tmuxStatusRight()
	if err == nil || !strings.Contains(err.Error(), "tmux did not answer") {
		t.Fatalf("expected a tmux timeout error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("tmux call was not cut short: %v", elapsed)
	}
}

func TestTmuxStatusRightKeepsTmuxStderr(t *testing.T) {
	fakeTmux(t, "#!/bin/sh\necho 'no server running on /tmp/tmux-1000/default' >&2\nexit 1\n")
	_, err := tmuxStatusRight()
	if err == nil || !strings.Contains(err.Error(), "no server running") || !strings.Contains(err.Error(), "exit status 1") {
		t.Fatalf("expected tmux stderr in the error, got %v", err)
	}
}

func TestTmuxStatusRightPlainTextIsNotInstalled(t *testing.T) {
	installed := []string{
		"#(clawmeter statusline)",
		"#(/usr/local/bin/clawmeter statusline)",
		"#(clawmeter statusline --all)",
		"#(/opt/bin/clawmeter statusline --all) %H:%M",
		`#("clawmeter" statusline)`,
		"#('/opt/my bin/clawmeter' statusline)",
		"#(echo hi; clawmeter statusline)",
		"#(clawmeter statusline | cat)",
		"#[fg=green]#(clawmeter statusline)#[default] %H:%M",
	}
	for _, existing := range installed {
		if _, changed := tmuxStatusRightWithClawmeter(existing); changed {
			t.Errorf("working form %q counted as not installed", existing)
		}
	}
	notInstalled := []string{
		"clawmeter statusline",
		"#(date) clawmeter statusline",
		"#(clawmeter status)",
		"#(notclawmeter statusline)",
		"#(clawmeter statuslinex)",
		"",
	}
	for _, existing := range notInstalled {
		if _, changed := tmuxStatusRightWithClawmeter(existing); !changed {
			t.Errorf("non-running form %q counted as installed", existing)
		}
	}
	// Doctor must agree: plain text is not installed.
	fakeTmux(t, "#!/bin/sh\nprintf '%s\\n' 'clawmeter statusline'\n")
	if result := tmuxIntegrationStatus(); result.Status == "installed" {
		t.Fatalf("doctor counted plain text as installed: %#v", result)
	}
}

func TestBackupFileSameSecondDoesNotFailOrOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Occupy the plain dated name for the seconds around now, as a setup
	// in the same second would have.
	sentinels := map[string]bool{}
	for offset := -1; offset <= 5; offset++ {
		name := path + ".before-clawmeter-statusline." + time.Now().Add(time.Duration(offset)*time.Second).Format("20060102150405")
		if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		sentinels[name] = true
	}
	backup, err := backupFile(path, "before-clawmeter-statusline")
	if err != nil {
		t.Fatalf("second backup in the same second failed: %v", err)
	}
	if sentinels[backup] {
		t.Fatalf("backup reused an existing name: %s", backup)
	}
	if !strings.HasPrefix(filepath.Base(backup), "settings.json.before-clawmeter-statusline.") {
		t.Fatalf("backup lost its start and date: %s", backup)
	}
	for name := range sentinels {
		if data, err := os.ReadFile(name); err != nil || string(data) != "old" {
			t.Fatalf("existing backup %s was overwritten: %q, %v", name, data, err)
		}
	}
	if data, err := os.ReadFile(backup); err != nil || string(data) != "new" {
		t.Fatalf("new backup has wrong contents: %q, %v", data, err)
	}
}

func TestDoctorSaysWhatSetupSaysForUnsupportedStatusLine(t *testing.T) {
	for _, input := range []string{`{"statusLine":"custom"}`, `{"statusLine":null}`} {
		home := integrationTestHome(t)
		dir := filepath.Join(home, ".claude")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		result := claudeStatuslineStatus()
		if result.Status != "skipped" || !strings.Contains(result.Detail, "unsupported statusLine left unchanged") {
			t.Errorf("%s: doctor should say setup leaves it unchanged, got %#v", input, result)
		}
		if strings.Contains(result.Detail, "run clawmeter setup") {
			t.Errorf("%s: doctor sends the person in a circle: %#v", input, result)
		}
	}
}

func TestClaudeSettingsParseErrorNamesTheFile(t *testing.T) {
	home := integrationTestHome(t)
	dir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := setupClaudeStatuslineIntegration(false, false); result.Status != "error" || !strings.Contains(result.Detail, path) {
		t.Errorf("setup parse error does not name the file: %#v", result)
	}
	if result := claudeStatuslineStatus(); result.Status != "error" || !strings.Contains(result.Detail, path) {
		t.Errorf("doctor parse error does not name the file: %#v", result)
	}
}
