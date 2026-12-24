package cache

import (
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

func TestClaudeStatuslineAndAPIKeepNewestPresentWindow(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	base := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	w := func(name string, percent float64, reset, at time.Time, source string) provider.UsageWindow {
		return provider.UsageWindow{Name: name, Utilization: percent, ResetsAt: reset, ObservedAt: at, ObservationSource: source}
	}
	row := func(at time.Time, windows ...provider.UsageWindow) *provider.UsageData {
		return &provider.UsageData{Provider: "claude", SourceID: "work", FetchedAt: at, Windows: windows}
	}
	const key, revision = "claude:work", "configured-revision"
	shortReset, weekReset := base.Add(4*time.Hour), base.Add(6*24*time.Hour)
	api := func(data *provider.UsageData) {
		t.Helper()
		if err := Write(&provider.MultiFetchResult{Results: map[string]*provider.UsageData{key: data}, SourceRevisions: map[string]string{key: revision}, FetchedAt: data.FetchedAt}); err != nil {
			t.Fatal(err)
		}
	}
	api(row(base, w("5h", 10, shortReset, base, "api"), w("7d All", 20, weekReset, base, "api")))
	next := base.Add(2 * time.Minute)
	accepted, err := UpdateClaudeStatusline(key, row(next, w("7d All", 31, weekReset, next, "statusline")), revision)
	if err != nil || accepted == nil || len(accepted.Windows) != 1 {
		t.Fatalf("passive single-window update = %#v, %v", accepted, err)
	}
	api(row(base.Add(time.Minute), w("7d All", 24, weekReset, base.Add(time.Minute), "api")))
	entry, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	windows := entry.ProviderData[key].Windows
	if len(windows) != 2 {
		t.Fatalf("absent window lost: %#v", windows)
	}
	for _, window := range windows {
		switch window.Name {
		case "5h":
			if window.Utilization != 10 || !window.ObservedAt.Equal(base) {
				t.Fatalf("omitted window came back fresh: %#v", window)
			}
		case "7d All":
			if window.Utilization != 31 || window.ObservationSource != "statusline" {
				t.Fatalf("older poll overwrote passive reading: %#v", window)
			}
		}
	}

	later := next.Add(time.Minute)
	failed := row(later)
	failed.Error = "rate limited"
	api(failed)
	entry, err = Read()
	if err != nil || entry.ProviderData[key].Error != "" || !entry.ProviderData[key].FetchedAt.Equal(next) {
		t.Fatalf("rate limit hid newer passive usage: %#v, %v", entry, err)
	}
	api(row(later, w("7d All", 32, weekReset, later, "api")))
	entry, err = Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, window := range entry.ProviderData[key].Windows {
		if window.Name == "7d All" && (window.Utilization != 32 || window.ObservationSource != "api") {
			t.Fatalf("new API reading did not win: %#v", window)
		}
	}
	old := later.Add(time.Minute)
	if accepted, err := UpdateClaudeStatusline(key, row(old, w("7d All", 99, weekReset.Add(-time.Hour), old, "statusline")), revision); err != nil || accepted != nil {
		t.Fatalf("older weekly period accepted: %#v, %v", accepted, err)
	}
}

func TestClaudeStatuslineDoesNotCarryAnotherLoginAcrossRevisions(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	at := time.Now()
	base := &provider.UsageData{Provider: "claude", SourceID: "work", FetchedAt: at,
		Windows: []provider.UsageWindow{{Name: "5h", ResetsAt: at.Add(time.Hour), ObservedAt: at, ObservationSource: "statusline"}}}
	if _, err := UpdateClaudeStatusline("claude:work", base, "previous"); err != nil {
		t.Fatal(err)
	}
	next := base.Clone()
	next.Windows = []provider.UsageWindow{{Name: "7d All", ResetsAt: at.Add(24 * time.Hour), ObservedAt: at, ObservationSource: "statusline"}}
	if _, err := UpdateClaudeStatusline("claude:work", next, "current"); err != nil {
		t.Fatal(err)
	}
	entry, err := Read()
	if err != nil || len(entry.ProviderData["claude:work"].Windows) != 1 || entry.ProviderData["claude:work"].Windows[0].Name != "7d All" {
		t.Fatalf("old login leaked across revisions: %#v, %v", entry, err)
	}
}

// A process that kept its last reading writes it after another process has
// published a newer one. The newer poll stays, whole.
func TestOlderPollDoesNotReplaceANewerOne(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	now := time.Now().Truncate(time.Second)
	reading := func(polled time.Time, used float64) *provider.UsageData {
		return &provider.UsageData{Provider: "claude", SourceID: "default", FetchedAt: polled, PolledAt: polled, Windows: []provider.UsageWindow{
			{Name: "7d All", Utilization: used, ObservedAt: polled, ObservationSource: "api", ResetsAt: now.Add(time.Hour)},
			{Name: "7d Fable", Utilization: used, ObservedAt: polled, ObservationSource: "api", ResetsAt: now.Add(time.Hour)},
		}}
	}
	write := func(data *provider.UsageData) {
		t.Helper()
		if err := Write(&provider.MultiFetchResult{Results: map[string]*provider.UsageData{"claude": data}, FetchedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	write(reading(now, 50))
	write(reading(now.Add(-5*time.Minute), 40))
	entry, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	got := entry.ProviderData["claude"]
	if !got.PolledAt.Equal(now) || got.Windows[0].Utilization != 50 || got.Windows[1].Utilization != 50 {
		t.Fatalf("cached reading = %#v, want the newer poll", got)
	}
}
