package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/history"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/provider/all"
)

func TestStatuslineIngestsOnlyTheEnrolledAccountAndPresentWindows(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dirA, dirB := t.TempDir(), t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Providers["claude"] = config.ProviderConfig{Enabled: true, Sources: []config.SourceConfig{
		{ID: "work", Label: "Work", Credential: config.CredentialRef{Kind: "config-dir", Ref: dirA}},
		{ID: "personal", Label: "Personal", Credential: config.CredentialRef{Kind: "config-dir", Ref: dirB}},
	}}
	r := provider.NewRegistry()
	all.Register(r, cfg)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	ingest := func(dir, payload string, at time.Time) {
		t.Helper()
		t.Setenv("CLAUDE_CONFIG_DIR", dir)
		recordStatuslineInput(strings.NewReader(payload), cfg, r, at)
	}
	shortReset, weekReset := now.Add(4*time.Hour), now.Add(6*24*time.Hour)
	both := fmt.Sprintf(`{"rate_limits":{"five_hour":{"used_percentage":0,"resets_at":%d},"seven_day":{"used_percentage":28.75,"resets_at":%d}},"transcript_path":"/not-a-real-transcript"}`, shortReset.Unix(), weekReset.Unix())
	ingest(dirA, both, now)
	ingest(dirB, fmt.Sprintf(`{"rate_limits":{"seven_day":{"used_percentage":39,"resets_at":%d}}}`, weekReset.Unix()), now)
	second := now.Add(time.Minute)
	ingest(dirA, fmt.Sprintf(`{"rate_limits":{"seven_day":{"used_percentage":31,"resets_at":%d}}}`, weekReset.Unix()), second)
	ingest(dirA, fmt.Sprintf(`{"rate_limits":{"seven_day":{"used_percentage":97,"resets_at":%d}}}`, weekReset.Add(-time.Hour).Unix()), second.Add(time.Minute))
	ingest(dirA, `{"rate_limits":`, second.Add(time.Minute))
	ingest(filepath.Join(dirB, "unmatched"), both, second.Add(time.Minute))
	entry, err := cache.Read()
	if err != nil {
		t.Fatal(err)
	}
	work, personal := entry.ProviderData["claude:work"], entry.ProviderData["claude:personal"]
	if len(entry.ProviderData) != 2 || work == nil || personal == nil || len(work.Windows) != 2 || len(personal.Windows) != 1 {
		t.Fatalf("incorrect account separation: %#v", entry.ProviderData)
	}
	for _, w := range work.Windows {
		if w.ObservationSource != "statusline" {
			t.Errorf("missing source label: %#v", w)
		}
		switch w.Name {
		case "5h":
			if w.Utilization != 0 || !w.ObservedAt.Equal(now) {
				t.Errorf("zero or absent-window handling: %#v", w)
			}
		case "7d All":
			if w.Utilization != 31 || !w.ObservedAt.Equal(second) {
				t.Errorf("weekly freshness handling: %#v", w)
			}
		}
	}
	if personal.Windows[0].Utilization != 39 {
		t.Fatalf("personal usage changed from another account: %#v", personal.Windows)
	}
	dir, err := cache.Path("history")
	if err != nil {
		t.Fatal(err)
	}
	records, err := history.Read(dir, time.Time{}, "claude")
	if err != nil || len(records) != 4 {
		t.Fatalf("history = %#v, %v", records, err)
	}
	for _, reading := range records {
		if reading.ObservationSource != "statusline" || (reading.Source != "work" && reading.Source != "personal") {
			t.Fatalf("history acquisition/source identity conflated: %#v", reading)
		}
	}
}
