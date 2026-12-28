package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/update"
)

type alternatingSetupProvider struct {
	provider.Provider
	calls int
}

func (p *alternatingSetupProvider) Name() string { return "claude" }

func (p *alternatingSetupProvider) SetupStatus() provider.SetupStatus {
	p.calls++
	if p.calls == 1 {
		return provider.SetupStatus{State: provider.SetupNeedsAuth, Detail: "first"}
	}
	return provider.SetupStatus{State: "ready"}
}

func TestDescribeProviderStateUsesSingleSetupSnapshot(t *testing.T) {
	p := &alternatingSetupProvider{}
	cfg := &config.Config{Providers: map[string]config.ProviderConfig{"claude": {Enabled: true}}}
	if got := describeProviderState(p, cfg); got != "enabled, setup needed: first" || p.calls != 1 {
		t.Fatalf("describeProviderState = %q, observer called %d times; want first status and one call", got, p.calls)
	}
}

func TestRedteamSourceAddWithNullProviders(t *testing.T) {
	bin := buildBinary(t)
	for _, body := range []string{"providers: null\n", "providers:\n  # no entries\n"} {
		t.Run(strings.TrimSpace(body), func(t *testing.T) {
			home := t.TempDir()
			path := configPathForHome(home)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "claude", "default", "native")
			if code != 0 {
				t.Fatalf("source enrollment with empty providers must succeed without panic: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			stdout, stderr, code = runWithHome(t, bin, home, "providers", "source", "list", "claude")
			if code != 0 || !strings.Contains(stdout, "claude\tdefault\t") {
				t.Fatalf("enrollment was not persisted: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
		})
	}
}

func TestProviderSourceRemoveMissingContext(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	if _, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "claude", "default", "native"); code != 0 {
		t.Fatalf("seed fixture source: exit=%d stderr=%q", code, stderr)
	}
	path := configPathForHome(home)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runWithHome(t, bin, home, "providers", "source", "remove", "claude", "  MISSING-FIXTURE  ")
	if code != 1 || !strings.Contains(stderr, `source "missing-fixture" not found for provider "claude"`) {
		t.Fatalf("missing source should name its normalized ID and canonical provider: exit=%d stderr=%q", code, stderr)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("failed removal changed the fixture configuration")
	}
}

func TestRedteamZeroWarningPreservesThresholdOrderingAfterReload(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	// Reach a valid low critical threshold using only accepted CLI operations.
	for _, setting := range [][2]string{{"warning_threshold", "10"}, {"critical_threshold", "50"}, {"warning_threshold", "0"}} {
		stdout, stderr, code := runWithHome(t, bin, home, "config", "set", setting[0], setting[1])
		if code != 0 {
			t.Fatalf("set %s=%s: exit=%d stdout=%q stderr=%q", setting[0], setting[1], code, stdout, stderr)
		}
	}
	stdout, stderr, code := runWithHome(t, bin, home, "config", "show")
	if code != 0 {
		t.Fatalf("reload: exit=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "Warning threshold: 0%") || !strings.Contains(stdout, "Critical threshold: 50%") {
		t.Fatalf("accepted warning=0 must survive reload and remain below critical=50; got %q", stdout)
	}
}

func TestConfigClaudeAPIDisableEnableReload(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	for _, action := range []string{"disable", "enable"} {
		if _, stderr, code := runWithHome(t, bin, home, "config", action, "claude-api"); code != 0 {
			t.Fatalf("%s claude-api: exit %d: %s", action, code, stderr)
		}
		stdout, stderr, code := runWithHome(t, bin, home, "config", "show")
		if code != 0 {
			t.Fatalf("reload after %s: exit %d: %s", action, code, stderr)
		}
		want := "claude_api: " + action + "d"
		if !strings.Contains(stdout, want) {
			t.Fatalf("reload after %s missing %q: %s", action, want, stdout)
		}
	}
}

func TestConfigLegacyUnknownWithoutSources(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	path := configPathForHome(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("providers:\n  legacy_unknown:\n    enabled: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runWithHome(t, bin, home, "config", "show")
	if code != 0 {
		t.Fatalf("legacy entry prevented loading: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "unknown provider name") {
		t.Fatalf("missing unknown-provider warning: %s", stdout)
	}
}

func TestConfigRejectsMalformedEnrolledSources(t *testing.T) {
	bin := buildBinary(t)
	for _, family := range []string{"claude_api", "legacy_unknown", "claude"} {
		t.Run(family, func(t *testing.T) {
			home := t.TempDir()
			path := configPathForHome(home)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			body := "providers:\n  " + family + ":\n    sources:\n      - id: default\n        credential:\n          kind: invalid-fixture-kind\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := runWithHome(t, bin, home, "config", "show"); code == 0 {
				t.Fatalf("malformed %s source accepted: %s", family, stderr)
			}
		})
	}
}

func TestConfigEnableNullProviders(t *testing.T) {
	bin := buildBinary(t)
	for _, body := range []string{"providers: null\n", "providers:\n  # no entries\n"} {
		t.Run(strings.TrimSpace(body), func(t *testing.T) {
			home := t.TempDir()
			path := configPathForHome(home)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := runWithHome(t, bin, home, "config", "enable", "openai"); code != 0 {
				t.Fatalf("enable with empty providers: exit %d: %s", code, stderr)
			}
			stdout, stderr, code := runWithHome(t, bin, home, "config", "show")
			if code != 0 || !strings.Contains(stdout, "openai: enabled") {
				t.Fatalf("reload lost enabled provider: exit %d: %s %s", code, stdout, stderr)
			}
		})
	}
}

func TestConfigSetThresholdOrderingAndFinite(t *testing.T) {
	bin := buildBinary(t)
	for _, key := range []string{"warning_threshold", "critical_threshold"} {
		values := []string{"NaN", "+Inf", "-Inf"}
		if key == "warning_threshold" {
			values = append(values, "95", "96")
		}
		for _, value := range values {
			t.Run(key+"/"+value, func(t *testing.T) {
				home := t.TempDir()
				if _, stderr, code := runWithHome(t, bin, home, "config", "set", "critical_threshold", "95"); code != 0 {
					t.Fatalf("set initial critical: %s", stderr)
				}
				path := configPathForHome(home)
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if _, stderr, code := runWithHome(t, bin, home, "config", "set", key, value); code == 0 {
					t.Errorf("%s %s accepted: %s", key, value, stderr)
				}
				after, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(before, after) {
					t.Error("rejected threshold changed config bytes")
				}
			})
		}
	}
	home := t.TempDir()
	if _, stderr, code := runWithHome(t, bin, home, "config", "set", "warning_threshold", "94"); code != 0 {
		t.Fatalf("valid warning 94 rejected: %s", stderr)
	}
}

// buildBinary compiles clawmeter into a temp dir and returns the path.
// The binary is reused across subtests via t.Cleanup.
func buildBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "clawmeter")
	// -buildvcs=false keeps the fixture a dev build. The go tool stamps the main
	// module version from the checkout's tags, so a checkout whose HEAD is a
	// release tag produces a binary that resolveVersion correctly promotes from
	// "dev" to that tag. Tests that exercise dev-build behavior would then take
	// the release path instead, depending on which commit the suite runs on.
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", bin, ".")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go build: %v\n%s", err, stderr.String())
	}
	return bin
}

func configPathForHome(home string) string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(home, "AppData", "Roaming", "clawmeter", "config.yaml")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "clawmeter", "config.yaml")
	default:
		return filepath.Join(home, ".config", "clawmeter", "config.yaml")
	}
}

// runWithHome isolates config, credentials, and executable discovery. Do not
// inherit the host environment: provider tokens and config overrides live there.
func runWithHome(t *testing.T, bin, home string, args ...string) (string, string, int) {
	t.Helper()
	return runWithHomeEnv(t, bin, home, nil, args...)
}

// silentShell is a login shell that knows no PATH. Without it the program asks
// the real login shell and finds the programs of the computer that runs the test.
func silentShell(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// The programs of the real computer stay out of reach of a run with an invented home.
func TestInventedHomeDoesNotUseTheLoginShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reads PATH from the registry, not from a login shell")
	}
	bin, home, tools := buildBinary(t), t.TempDir(), t.TempDir()
	started := filepath.Join(tools, "started")
	files := map[string]string{
		filepath.Join(tools, "codex"):              "#!/bin/sh\necho x > '" + started + "'\nexit 1\n",
		filepath.Join(home, ".codex", "auth.json"): `{"tokens":{"access_token":"invented","account_id":"invented"}}`,
	}
	for _, name := range []string{".profile", ".bash_profile", ".zprofile", ".zshrc"} {
		files[filepath.Join(home, name)] = "export PATH=\"$PATH:" + tools + "\"\n"
	}
	for path, text := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runWithHomeEnv(t, bin, home, []string{"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9"}, "status", "--plain")
	if _, err := os.Stat(started); err == nil {
		t.Fatal("the run started a program that only the login shell knows")
	}
}

// runWithHomeEnv is runWithHome with more variables, such as a proxy.
func runWithHomeEnv(t *testing.T, bin, home string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = home
	volume := filepath.VolumeName(home)
	cmd.Env = []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"HOMEDRIVE=" + volume,
		"HOMEPATH=" + strings.TrimPrefix(home, volume),
		"APPDATA=" + filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA=" + filepath.Join(home, "AppData", "Local"),
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"XDG_RUNTIME_DIR=" + home,
		"TMPDIR=" + home,
		"TMP=" + home,
		"TEMP=" + home,
		"PATH=" + home,
		"SHELL=" + silentShell(t),
	}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	}
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run %v: %v", args, err)
	}
	return stdout.String(), stderr.String(), code
}

func TestConfigEnable_RejectsUnknownProvider(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	_, stderr, code := runWithHome(t, bin, home, "config", "enable", "opneai")
	if code == 0 {
		t.Fatalf("expected non-zero exit, got 0 (stderr: %s)", stderr)
	}
	if !strings.Contains(stderr, "unknown provider") {
		t.Errorf("stderr missing 'unknown provider': %s", stderr)
	}
	if !strings.Contains(stderr, "openai") {
		t.Errorf("expected suggestion for 'openai', stderr: %s", stderr)
	}

	// Config file must not have been created with the bogus name.
	cfgPath := configPathForHome(home)
	if data, err := os.ReadFile(cfgPath); err == nil {
		if strings.Contains(string(data), "opneai") {
			t.Errorf("config.yaml contains the typo'd name: %s", data)
		}
	}
}

func TestConfigSetPollIntervalRejectsBelowSafeFloor(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	_, stderr, code := runWithHome(t, bin, home, "config", "set", "poll_interval", "299")
	if code == 0 {
		t.Fatal("poll_interval below five minutes was accepted")
	}
	if !strings.Contains(stderr, "must be >= 300 seconds") {
		t.Fatalf("stderr = %q, want five-minute floor", stderr)
	}

	_, stderr, code = runWithHome(t, bin, home, "config", "set", "poll_interval", "300")
	if code != 0 {
		t.Fatalf("five-minute poll interval rejected: %s", stderr)
	}
}

func TestConfigDisable_RejectsUnknownProvider(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	_, stderr, code := runWithHome(t, bin, home, "config", "disable", "claudee")
	if code == 0 {
		t.Fatalf("expected non-zero exit, got 0 (stderr: %s)", stderr)
	}
	if !strings.Contains(stderr, "unknown provider") {
		t.Errorf("stderr missing 'unknown provider': %s", stderr)
	}
}

func TestConfigEnable_AcceptsKnownProvider(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	stdout, stderr, code := runWithHome(t, bin, home, "config", "enable", "openai")
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "Enabled provider: openai") {
		t.Errorf("expected confirmation, got: %s", stdout)
	}
}

func TestConfigEnable_AcceptsProviderAlias(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	stdout, stderr, code := runWithHome(t, bin, home, "config", "enable", "grok")
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "Enabled provider: xai") {
		t.Errorf("expected canonical provider confirmation, got: %s", stdout)
	}
	cfgPath := configPathForHome(home)
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(data), "xai:") {
		t.Fatalf("config should contain canonical xai key: %s", data)
	}
	if strings.Contains(string(data), "grok:") {
		t.Fatalf("config should not persist alias key: %s", data)
	}
}

func TestProvidersEnable_AliasesConfigEnable(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	stdout, stderr, code := runWithHome(t, bin, home, "providers", "enable", "codex")
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "Enabled provider: openai") {
		t.Errorf("expected canonical provider confirmation, got: %s", stdout)
	}
}

func TestConfigDisable_PersistsAndSurfacesInSingleProvider(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	// Disable openai.
	_, stderr, code := runWithHome(t, bin, home, "config", "disable", "openai")
	if code != 0 {
		t.Fatalf("disable: exit %d (%s)", code, stderr)
	}

	// Asking for the single-provider status should refuse with a clear message.
	_, stderr, code = runWithHome(t, bin, home, "openai", "--plain")
	if code == 0 {
		t.Fatalf("expected non-zero exit when querying disabled provider")
	}
	if !strings.Contains(stderr, "disabled") {
		t.Errorf("expected 'disabled' in stderr, got: %s", stderr)
	}
}

func TestProvidersList_DistinguishesDisabledFromDetected(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	// Seed a separately detected provider, then disable Codex.
	path := filepath.Join(home, ".claude", ".credentials.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"claudeAiOauth":{"accessToken":"synthetic-provider","expiresAt":4102444800000}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runWithHome(t, bin, home, "config", "disable", "openai"); code != 0 {
		t.Fatalf("disable: exit %d (%s)", code, stderr)
	}

	stdout, _, code := runWithHome(t, bin, home, "providers")
	if code != 0 {
		t.Fatalf("providers: exit %d", code)
	}
	disabled, detected := false, false
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "○ Codex (") || strings.HasPrefix(strings.TrimSpace(line), "● Codex (") {
			disabled = strings.Contains(line, "disabled")
		}
		if strings.HasPrefix(strings.TrimSpace(line), "● Claude (") {
			detected = strings.Contains(line, "detected")
		}
	}
	if !disabled || !detected {
		t.Fatalf("expected disabled Codex row and detected Claude row: %s", stdout)
	}
	if strings.Contains(stdout, "Browser-observed Claude reset inventory") {
		t.Errorf("internal Claude reset adapter leaked into provider list: %s", stdout)
	}
}

func TestSourceCommandsCanonicalizeAndRoundTrip(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	nativeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(nativeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nativeDir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"native-test","expiresAt":4102444800000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(home, "work-profile")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "Claude", "Work", "config-dir", profile, "--label", "Work")
	if code != 0 || !strings.Contains(stdout, "Restart a running tray") {
		t.Fatalf("source add: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	data, err := os.ReadFile(configPathForHome(home))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "id: work") || !strings.Contains(string(data), filepath.Clean(profile)) {
		t.Fatalf("source config was not canonical: %s", data)
	}
	if !strings.Contains(string(data), "id: default") || !strings.Contains(string(data), "kind: native") {
		t.Fatalf("source transition did not preserve the native default: %s", data)
	}
	stdout, stderr, code = runWithHome(t, bin, home, "providers", "source", "list", "claude")
	if code != 0 || !strings.Contains(stdout, "claude\twork\tWork") {
		t.Fatalf("source list: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runWithHome(t, bin, home, "providers", "source", "remove", "Claude", "WORK")
	if code != 0 || !strings.Contains(stdout, "Restart a running tray") {
		t.Fatalf("source remove: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code = runWithHome(t, bin, home, "providers", "source", "remove", "claude", "default")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "disabled the provider") {
		t.Fatalf("remove final source: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	data, err = os.ReadFile(configPathForHome(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sources:") || !strings.Contains(string(data), "enabled: false") {
		t.Fatalf("final source removal left enrollment or polling enabled: %s", data)
	}
}

func TestSourceHelpAndUnsupportedKindAreGeneric(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	stdout, stderr, code := runWithHome(t, bin, home, "providers", "source", "help", "claude")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Supported source kinds for claude:") || !strings.Contains(stdout, "config-dir") {
		t.Fatalf("source help: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	_, stderr, code = runWithHome(t, bin, home, "providers", "source", "add", "zai", "work", "slot", "work")
	if code == 0 || !strings.Contains(stderr, `provider "zai" does not support source kind "slot"`) || !strings.Contains(stderr, "Supported source kinds for zai:") {
		t.Fatalf("unsupported source kind: code=%d stderr=%q", code, stderr)
	}
}

func TestSourceAddDoesNotInventUnavailableDefault(t *testing.T) {
	bin := buildBinary(t)
	// Simulate an authenticated developer without reading real credentials.
	credentialsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(credentialsDir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"host-test","expiresAt":4102444800000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "host-test")
	t.Setenv("CLAUDE_CONFIG_DIR", credentialsDir)
	home := t.TempDir()
	profile := filepath.Join(home, "work-profile")
	if _, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "claude", "work", "config-dir", profile); code != 0 {
		t.Fatalf("source add: code=%d stderr=%q", code, stderr)
	}
	data, err := os.ReadFile(configPathForHome(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "id: default") {
		t.Fatalf("unavailable native source was invented: %s", data)
	}
}

func TestSourceCommandWithoutSubcommandListsSafely(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	profile := filepath.Join(home, "profile")
	if _, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "claude", "work", "config-dir", profile); code != 0 {
		t.Fatalf("source add: code=%d stderr=%q", code, stderr)
	}
	withoutSubcommand, stderr, code := runWithHome(t, bin, home, "providers", "source")
	if code != 0 || stderr != "" {
		t.Fatalf("source without subcommand: code=%d stdout=%q stderr=%q", code, withoutSubcommand, stderr)
	}
	withList, stderr, code := runWithHome(t, bin, home, "providers", "source", "list")
	if code != 0 || stderr != "" || withoutSubcommand != withList {
		t.Fatalf("source list mismatch: no-subcommand=%q list=%q stderr=%q", withoutSubcommand, withList, stderr)
	}
}

func TestSourceAddRejectsMissingLabelOperand(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	configPath := configPathForHome(home)
	if err := os.MkdirAll(filepath.Dir(configPath), 0700); err != nil {
		t.Fatal(err)
	}
	before := []byte("providers: {}\n")
	if err := os.WriteFile(configPath, before, 0600); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(home, "synthetic-claude")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	for _, labels := range [][]string{{"--label", "--label"}, {"--label"}} {
		args := append([]string{"providers", "source", "add", "claude", "work", "config-dir", profile}, labels...)
		stdout, stderr, code := runWithHome(t, bin, home, args...)
		if code != 1 || !strings.Contains(stderr, "--label requires a value") {
			t.Errorf("expected missing-operand refusal for %v: code=%d stdout=%q stderr=%q", labels, code, stdout, stderr)
		}
		after, err := os.ReadFile(configPath)
		if err != nil || string(after) != string(before) {
			t.Fatalf("rejected source add changed config bytes: %v", err)
		}
	}
}

func TestSourceAddUsesProviderDeclaredReferenceRules(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	stdout, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "claude", "default", "native", "--label", "Personal")
	if code != 0 {
		t.Fatalf("native source: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	data, err := os.ReadFile(configPathForHome(home))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "kind: native") || strings.Contains(string(data), "ref:") {
		t.Fatalf("native source reference was not omitted: %s", data)
	}

	home = t.TempDir()
	_, stderr, code = runWithHome(t, bin, home, "providers", "source", "add", "claude", "default", "config-dir")
	if code == 0 || !strings.Contains(stderr, "requires a reference") {
		t.Fatalf("missing config-dir ref: code=%d stderr=%q", code, stderr)
	}

	home = t.TempDir()
	_, stderr, code = runWithHome(t, bin, home, "providers", "source", "add", "claude", "default", "native", "unexpected")
	if code == 0 || !strings.Contains(stderr, "does not accept a reference") {
		t.Fatalf("unexpected native ref: code=%d stderr=%q", code, stderr)
	}
}

func TestSourceAddCanExplicitlyEnrollDefaultWithoutDuplication(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	profile := filepath.Join(home, "personal-profile")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "claude", "default", "config-dir", profile, "--label", "Personal")
	if code != 0 {
		t.Fatalf("source add default: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	data, err := os.ReadFile(configPathForHome(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "id: default") != 1 || !strings.Contains(string(data), "label: Personal") || !strings.Contains(string(data), "kind: config-dir") {
		t.Fatalf("explicit default source was not stored exactly once: %s", data)
	}
}

func TestSourceCommandShowsEnrolledSourceWhenCredentialsBecomeUnavailable(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	missingProfile := filepath.Join(home, "missing-claude-profile")

	if _, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "claude", "work", "config-dir", missingProfile, "--label", "Work"); code != 0 {
		t.Fatalf("add source: exit %d: %s", code, stderr)
	}

	stdout, stderr, code := runWithHome(t, bin, home, "claude", "--source", "work", "--plain")
	if code != 1 {
		t.Fatalf("unavailable enrolled source exit = %d, want fetch-error exit 1; stdout=%q stderr=%q", code, stdout, stderr)
	}
	if strings.Contains(stderr, "is not configured") {
		t.Fatalf("enrolled source was rejected before rendering its source-local error: %s", stderr)
	}
	// Changed on purpose: the shared view labels an account by the provider
	// alone when it is the only configured source of that provider. The source
	// label is named only when a second source needs telling apart.
	if !strings.HasPrefix(stdout, "Claude: ") || strings.Contains(stdout, "Work") {
		t.Fatalf("source-local output = %q, want the view's label for a lone source", stdout)
	}
}

func TestSourceAddExpandsBothTildeSeparatorStyles(t *testing.T) {
	bin := buildBinary(t)
	for _, input := range []string{"~/profile", `~\profile`} {
		home := t.TempDir()
		_, stderr, code := runWithHome(t, bin, home, "providers", "source", "add", "claude", "work", "config-dir", input)
		if code != 0 {
			t.Fatalf("source add %q: code=%d stderr=%q", input, code, stderr)
		}
		data, err := os.ReadFile(configPathForHome(home))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), filepath.Join(home, "profile")) {
			t.Fatalf("source add %q did not expand under home: %s", input, data)
		}
	}
}

func TestSourceIsTopLevelStatusShortcut(t *testing.T) {
	if !isStatusShortcutFlag("--source") || !isStatusShortcutFlag("-source") {
		t.Fatal("source flag should route through the top-level status parser")
	}
}

func TestProvidersDiagnose_FailsClosedOnInvalidConfig(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	configDir := filepath.Dir(configPathForHome(home))
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("providers: [invalid"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runWithHome(t, bin, home, "providers", "diagnose", "all", "--json")
	if code == 0 {
		t.Fatalf("expected invalid config to fail, stdout: %s", stdout)
	}
	if stdout != "" {
		t.Fatalf("invalid config must not produce valid-looking diagnostic JSON: %s", stdout)
	}
	if !strings.Contains(stderr, "load config") {
		t.Fatalf("stderr = %q, want config error", stderr)
	}
}

func TestSetupAllDoesNotInstallTmuxByDefault(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	stdout, stderr, code := runWithHome(t, bin, home, "setup", "--dry-run", "--all")
	if code != 0 {
		t.Fatalf("setup --all: exit %d (%s)", code, stderr)
	}
	if strings.Contains(stdout, "tmux:") {
		t.Fatalf("setup --all should not include tmux by default: %s", stdout)
	}
	if !strings.Contains(stdout, "Claude Code statusline") {
		t.Fatalf("setup --all should include Claude Code statusline: %s", stdout)
	}
}

func TestTopLevelAllIsStatusShortcut(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()

	stdout, stderr, code := runWithHome(t, bin, home, "--all", "--plain")
	if code != 0 {
		t.Fatalf("clawmeter --all --plain: exit %d (%s)", code, stderr)
	}
	if strings.Contains(stderr, "unknown command") {
		t.Fatalf("--all should be handled as a status flag, stderr: %s", stderr)
	}
	if !strings.Contains(stdout, "Claude") {
		t.Fatalf("--all should include unavailable providers in status output: %s", stdout)
	}
}

func buildInfoWith(version string) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: version}}, true
	}
}

func TestResolveVersionKeepsLdflagsStampedRelease(t *testing.T) {
	// A release build stamps -X main.Version=<tag>. The embedded module version
	// must never override it, or a retagged build would report the wrong thing.
	if got := resolveVersion("v9.9.9", buildInfoWith("v0.34.4")); got != "v9.9.9" {
		t.Errorf("resolveVersion(stamped) = %q, want %q", got, "v9.9.9")
	}
}

func TestResolveVersionFallsBackToModuleVersion(t *testing.T) {
	// `go install ...@latest` passes no ldflags, so the placeholder survives even
	// though the binary IS a tagged release. Reporting "dev" there made
	// `clawmeter update` refuse to run and made external updaters reinstall on
	// every invocation.
	if got := resolveVersion("dev", buildInfoWith("v0.34.4")); got != "v0.34.4" {
		t.Errorf("resolveVersion(go install) = %q, want %q", got, "v0.34.4")
	}
}

func TestResolveVersionStaysDevForNonReleaseBuilds(t *testing.T) {
	// "(devel)" is a working-tree build and "" means no module version was
	// recorded. Neither is a release, so self-update must stay disabled.
	for _, embedded := range []string{"(devel)", ""} {
		if got := resolveVersion("dev", buildInfoWith(embedded)); got != "dev" {
			t.Errorf("resolveVersion(dev, %q) = %q, want %q", embedded, got, "dev")
		}
	}
	unavailable := func() (*debug.BuildInfo, bool) { return nil, false }
	if got := resolveVersion("dev", unavailable); got != "dev" {
		t.Errorf("resolveVersion with no build info = %q, want %q", got, "dev")
	}
}

func TestResolveVersionTreatsMissingBuildInfoAsDevelopment(t *testing.T) {
	read := func() (*debug.BuildInfo, bool) { return nil, true }
	if got := resolveVersion(defaultVersion, read); got != defaultVersion {
		t.Errorf("resolveVersion with missing metadata = %q, want %q", got, defaultVersion)
	}
}

func TestReleaseVersionRejectsPseudoVersionsAcrossBaseShapes(t *testing.T) {
	for _, v := range []string{
		"v0.0.0-20260910012458-c0abf48acfd4",
		"v0.34.4-rc.1.0.20260910012458-c0abf48acfd4",
	} {
		if got := releaseVersionOrDev(v); got != defaultVersion {
			t.Errorf("releaseVersionOrDev(%q) = %q, want %q", v, got, defaultVersion)
		}
	}
}

func TestReleaseVersionOrDevAcceptsOnlyReleaseTags(t *testing.T) {
	releases := []string{"v0.34.4", "v1.0.0", "v2.10.3-rc.1"}
	for _, v := range releases {
		if got := releaseVersionOrDev(v); got != v {
			t.Errorf("releaseVersionOrDev(%q) = %q, want %q", v, got, v)
		}
	}

	// A dirty local build of this repo reports a pseudo-version with +dirty, NOT
	// "(devel)". Treating it as a release would re-enable self-update for an
	// uncommitted tree and report a version that was never published.
	notReleases := []string{
		"",
		"(devel)",
		"v0.34.2-0.20260910012458-c0abf48acfd4",
		"v0.34.2-0.20260910012458-c0abf48acfd4+dirty",
		"v0.34.4+dirty",
		"devel",
		"0.34.4",
		"v1.2",
	}
	for _, v := range notReleases {
		if got := releaseVersionOrDev(v); got != defaultVersion {
			t.Errorf("releaseVersionOrDev(%q) = %q, want %q", v, got, defaultVersion)
		}
	}
}

func TestReleaseVersionRejectsMajorZeroBasePseudoVersion(t *testing.T) {
	const candidate = "v0.0.0-20300101123456-abcdef012345"
	if got := releaseVersionOrDev(candidate); got != defaultVersion {
		t.Fatalf("releaseVersionOrDev(%q) = %q, want %q", candidate, got, defaultVersion)
	}
}

func TestReleaseVersionRejectsPseudoVersionDerivedFromPrerelease(t *testing.T) {
	const candidate = "v1.2.3-rc.1.0.20300101123456-abcdef012345"
	if got := releaseVersionOrDev(candidate); got != defaultVersion {
		t.Fatalf("releaseVersionOrDev(%q) = %q, want %q", candidate, got, defaultVersion)
	}
}

func TestUpdateHomebrewRunningExecutable(t *testing.T) {
	bin := buildBinary(t)
	body, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	keg := filepath.Join(root, "custom prefix", "Cellar", "clawmeter", "1.2.3_1")
	exe := filepath.Join(keg, "bin", "clawmeter")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, body, 0o755); err != nil {
		t.Fatal(err)
	}
	receipt := `{"homebrew_version":"4.4.0","source":{"path":"/test/Formula/clawmeter.rb"}}`
	if err := os.WriteFile(filepath.Join(keg, "INSTALL_RECEIPT.json"), []byte(receipt), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe+".old", []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The fixture uses a dev build: if the guard regresses, the existing dev
	// check still prevents a real network request. No brew process is needed.
	stdout, stderr, code := runWithHome(t, exe, t.TempDir(), "update")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "brew upgrade clawmeter") {
		t.Fatalf("managed update: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if old, err := os.ReadFile(exe + ".old"); err != nil || string(old) != "keep" {
		t.Fatalf("managed startup cleanup changed .old: %q, %v", old, err)
	}
	stdout, stderr, code = runWithHome(t, bin, t.TempDir(), "update")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "not available for dev builds") || strings.Contains(stderr, "Homebrew") {
		t.Fatalf("standalone dev update: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestUpdateHomebrewPreflightRunsBeforeCheckAndApply(t *testing.T) {
	saved := Version
	Version = "v1.2.3"
	defer func() { Version = saved }()
	for _, failure := range []error{update.ErrHomebrewManaged, errors.New("cannot resolve executable")} {
		code := updateCmdWith(
			func() error { return failure },
			func(context.Context, string) (*update.Release, error) {
				t.Fatal("release check ran after failed preflight")
				return nil, nil
			},
			func(context.Context, string) error {
				t.Fatal("apply ran after failed preflight")
				return nil
			},
		)
		if code != 1 {
			t.Fatalf("failed preflight exit=%d, want 1", code)
		}
	}
}

func TestUpdateStandaloneBehaviorPreserved(t *testing.T) {
	saved := Version
	defer func() { Version = saved }()
	for _, tc := range []struct {
		name       string
		version    string
		release    *update.Release
		checkErr   error
		applyErr   error
		wantCode   int
		wantChecks int
		wantApply  int
	}{
		{name: "dev", version: "dev", wantCode: 1},
		{name: "current", version: "v1.2.3", wantChecks: 1},
		{name: "new release", version: "v1.2.3", release: &update.Release{Version: "v1.2.4", URL: "fixture"}, wantChecks: 1, wantApply: 1},
		{name: "already replaced", version: "v1.2.3", release: &update.Release{Version: "v1.2.4", URL: "fixture"}, applyErr: update.ErrNotNewer, wantChecks: 1, wantApply: 1},
		{name: "check failure", version: "v1.2.3", checkErr: errors.New("offline"), wantCode: 1, wantChecks: 1},
		{name: "apply failure", version: "v1.2.3", release: &update.Release{Version: "v1.2.4", URL: "fixture"}, applyErr: errors.New("apply failed"), wantCode: 1, wantChecks: 1, wantApply: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			Version = tc.version
			preflights, checks, applies := 0, 0, 0
			code := updateCmdWith(
				func() error { preflights++; return nil },
				func(_ context.Context, version string) (*update.Release, error) {
					checks++
					if version != tc.version {
						t.Fatalf("checked version %q, want %q", version, tc.version)
					}
					return tc.release, tc.checkErr
				},
				func(_ context.Context, url string) error {
					applies++
					if tc.release == nil || url != tc.release.URL {
						t.Fatalf("unexpected apply URL %q", url)
					}
					return tc.applyErr
				},
			)
			if code != tc.wantCode || preflights != 1 || checks != tc.wantChecks || applies != tc.wantApply {
				t.Fatalf("exit/preflight/check/apply = %d/%d/%d/%d, want %d/1/%d/%d", code, preflights, checks, applies, tc.wantCode, tc.wantChecks, tc.wantApply)
			}
		})
	}
}

func TestTrayCmdRefusesAnUnknownWord(t *testing.T) {
	if code := trayCmd([]string{"WORD"}); code != 2 {
		t.Fatalf("tray WORD exit code = %d, want 2 like status WORD", code)
	}
}

func TestInstallerTrayPackageReadsFromDevNull(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "$_sudo $_tray_install") && !strings.Contains(line, "warn") && !strings.Contains(line, "Install it") {
			if !strings.Contains(line, "</dev/null") {
				t.Fatalf("tray package command can swallow the piped script: %s", strings.TrimSpace(line))
			}
			return
		}
	}
	t.Fatal("tray package command not found in install.sh")
}
