package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

func TestSetupClaudeStatuslineTargetsOnlyEnrolledDirectories(t *testing.T) {
	home := integrationTestHome(t)
	work, personal, disabled := t.TempDir(), t.TempDir(), t.TempDir()
	workSettings := filepath.Join(work, "settings.json")
	const previous = `{"statusLine":{"type":"command","command":"never execute this fixture command"},"theme":"dark"}`
	if err := os.WriteFile(workSettings, []byte(previous), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Providers["claude"] = config.ProviderConfig{Enabled: true, Sources: []config.SourceConfig{
		{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: work}},
		{ID: "personal", Credential: config.CredentialRef{Kind: "config-dir", Ref: personal}},
		{ID: "disabled", Enabled: config.Bool(false), Credential: config.CredentialRef{Kind: "config-dir", Ref: disabled}},
	}}
	preview := setupClaudeStatuslines(cfg, true)
	if len(preview) != 2 || preview[0].Status != "would change" || preview[1].Status != "would change" {
		t.Fatalf("preview = %#v", preview)
	}
	got, err := os.ReadFile(workSettings)
	if err != nil || string(got) != previous {
		t.Fatalf("preview touched existing settings: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(personal, "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("preview created settings: %v", err)
	}

	results := setupClaudeStatuslines(cfg, false)
	if len(results) != 2 || results[0].Status != "installed" || results[1].Status != "installed" {
		t.Fatalf("installation results = %#v", results)
	}
	got, err = os.ReadFile(workSettings)
	if err != nil || !strings.Contains(string(got), `"theme": "dark"`) || priorStatuslineForTest(t, got) != "never execute this fixture command" {
		t.Fatalf("custom command or settings not retained: %q, %v", got, err)
	}
	person, err := os.ReadFile(filepath.Join(personal, "settings.json"))
	if err != nil || !strings.Contains(string(person), `"command": "clawmeter statusline"`) {
		t.Fatalf("missing clean install: %q, %v", person, err)
	}
	for _, dir := range []string{disabled, filepath.Join(home, ".claude")} {
		if _, err := os.Stat(filepath.Join(dir, "settings.json")); !os.IsNotExist(err) {
			t.Fatalf("unenrolled or disabled directory received a write: %v", err)
		}
	}
	for _, result := range setupClaudeStatuslines(cfg, false) {
		if result.Changed || result.Status != "ok" {
			t.Fatalf("second run was not idempotent: %#v", result)
		}
	}
}

func TestSetupClaudeStatuslineUsesTheNormalLoginWhenNoAccountWasAdded(t *testing.T) {
	home := integrationTestHome(t)
	folder := filepath.Join(home, ".claude")
	settings := filepath.Join(folder, "settings.json")
	cfg := config.DefaultConfig()

	missing := setupClaudeStatuslines(cfg, false)
	if len(missing) != 1 || missing[0].Status != "skipped" || !strings.Contains(missing[0].Detail, "start Claude Code once") {
		t.Fatalf("without the folder = %#v", missing)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Fatalf("setup made a Claude folder for somebody who has none: %v", err)
	}

	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if preview := setupClaudeStatuslines(cfg, true); len(preview) != 1 || preview[0].Status != "would change" {
		t.Fatalf("preview = %#v", preview)
	}
	if results := setupClaudeStatuslines(cfg, false); len(results) != 1 || results[0].Status != "installed" {
		t.Fatalf("results = %#v", results)
	}
	got, err := os.ReadFile(settings)
	if err != nil || !strings.Contains(string(got), `"theme": "dark"`) || !strings.Contains(string(got), `"command": "clawmeter statusline"`) {
		t.Fatalf("settings = %q, %v", got, err)
	}
	if again := setupClaudeStatuslines(cfg, false); len(again) != 1 || again[0].Status != "ok" || again[0].Changed {
		t.Fatalf("second run = %#v", again)
	}
}

func TestSetupClaudeStatuslineLeavesTheNormalLoginAloneAndSaysWhy(t *testing.T) {
	home := integrationTestHome(t)
	folder := filepath.Join(home, ".claude")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	added := config.DefaultConfig()
	added.Providers["claude"] = config.ProviderConfig{Enabled: true, Sources: []config.SourceConfig{
		{ID: "work", Enabled: config.Bool(false), Credential: config.CredentialRef{Kind: "config-dir", Ref: t.TempDir()}},
	}}
	off := config.DefaultConfig()
	off.Providers["claude"] = config.ProviderConfig{Enabled: false}
	accountOnClaudeOff := config.DefaultConfig()
	accountOnClaudeOff.Providers["claude"] = config.ProviderConfig{Enabled: false, Sources: []config.SourceConfig{
		{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: t.TempDir()}},
	}}
	token := config.DefaultConfig()
	token.Providers["claude"] = config.ProviderConfig{Enabled: true, OAuthToken: "invented"}
	for _, c := range []struct {
		name, reason string
		cfg          *config.Config
	}{
		{"added account off", "account you added is turned off", added},
		{"Claude off", "Claude is turned off", off},
		{"Claude off, account on", "Claude is turned off", accountOnClaudeOff},
		{"token in the settings", "the token in its settings", token},
	} {
		if results := setupClaudeStatuslines(c.cfg, false); len(results) != 1 || results[0].Status != "skipped" || !strings.Contains(results[0].Detail, c.reason) {
			t.Fatalf("%s: %#v", c.name, results)
		}
	}
	if _, err := os.Stat(filepath.Join(folder, "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("the normal login received a write: %v", err)
	}
}

func TestSetupClaudeStatuslineSkipsAnAddedDefaultLoginThatIsReadWithAToken(t *testing.T) {
	home := integrationTestHome(t)
	folder, work := filepath.Join(home, ".claude"), t.TempDir()
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	native := config.SourceConfig{ID: "default", Credential: config.CredentialRef{Kind: "native"}}
	other := config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: work}}
	setup := func(sources ...config.SourceConfig) []integrationResult {
		cfg := config.DefaultConfig()
		cfg.Providers["claude"] = config.ProviderConfig{Enabled: true, OAuthToken: "invented", Sources: sources}
		return setupClaudeStatuslines(cfg, false)
	}
	alone := setup(native)
	if len(alone) != 1 || alone[0].Status != "skipped" || !strings.Contains(alone[0].Detail, "the token in its settings") {
		t.Fatalf("default login alone = %#v", alone)
	}
	both := setup(native, other)
	if len(both) != 2 || both[0].Status != "installed" || !strings.HasPrefix(both[0].Detail, provider.CanonicalPath(work)) ||
		both[1].Status != "skipped" || !strings.Contains(both[1].Detail, "default login") {
		t.Fatalf("default login and another account = %#v", both)
	}
	if _, err := os.Stat(filepath.Join(folder, "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("the default login received a write: %v", err)
	}
}

func TestSetupClaudeStatuslineReportsMissingNormalLoginAlongsideAddedAccount(t *testing.T) {
	home := integrationTestHome(t)
	work := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Providers["claude"] = config.ProviderConfig{Enabled: true, Sources: []config.SourceConfig{
		{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: work}},
	}}
	result := setupClaudeStatuslines(cfg, true)
	if len(result) != 1 || result[0].Status != "would change" ||
		!strings.Contains(result[0].Detail, "normal Claude Code login folder is missing") {
		t.Fatalf("preview = %#v", result)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("normal login folder was created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("preview changed the added account settings: %v", err)
	}
	// This writes only the isolated added-account fixture, never a real login.
	result = setupClaudeStatuslines(cfg, false)
	if len(result) != 1 || result[0].Status != "installed" ||
		!strings.Contains(result[0].Detail, "normal Claude Code login folder is missing") {
		t.Fatalf("installation = %#v", result)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("normal login folder was created: %v", err)
	}
}
