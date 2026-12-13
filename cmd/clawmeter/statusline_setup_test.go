package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tnunamak/clawmeter/internal/config"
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
	preview := setupEnrolledClaudeStatuslines(cfg, true)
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

	results := setupEnrolledClaudeStatuslines(cfg, false)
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
	for _, result := range setupEnrolledClaudeStatuslines(cfg, false) {
		if result.Changed || result.Status != "ok" {
			t.Fatalf("second run was not idempotent: %#v", result)
		}
	}
}
