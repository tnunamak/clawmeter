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

func pacedCacheReading(polled time.Time, used float64) *provider.UsageData {
	return &provider.UsageData{Provider: "claude", SourceID: "default", FetchedAt: polled, PolledAt: polled, Windows: []provider.UsageWindow{
		{Name: "7d All", Utilization: used, ObservedAt: polled, ObservationSource: "api", ResetsAt: polled.Add(24 * time.Hour)},
	}}
}

func pacedCacheDir(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("HOME", t.TempDir())
}

// An older reading, also when marked stale after a failed poll, and a failure
// never replace a newer good reading of the same login. A failed poll of the
// saved reading itself still marks it stale, and another login is not protected.
func TestOlderOrFailedReadingDoesNotReplaceANewerOne(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	stale := func(polled time.Time) *provider.UsageData {
		data := pacedCacheReading(polled, 40)
		data.MarkStale("rate limited (429)")
		return data
	}
	failed := &provider.UsageData{Provider: "claude", SourceID: "default", FetchedAt: now, Error: "API returned 500"}
	for _, tc := range []struct {
		name      string
		incoming  *provider.UsageData
		login     string
		wantKept  bool
		wantStale bool
	}{
		{"older and stale", stale(now.Add(-6 * time.Minute)), "login", true, false},
		{"failure", failed, "login", true, false},
		{"same poll, now stale", stale(now), "login", false, true},
		{"failure of another login", failed, "other", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pacedCacheDir(t)
			write := func(data *provider.UsageData, login string) {
				t.Helper()
				if err := Write(&provider.MultiFetchResult{Results: map[string]*provider.UsageData{"claude": data},
					SourceRevisions: map[string]string{"claude": login}, FetchedAt: now}); err != nil {
					t.Fatal(err)
				}
			}
			write(pacedCacheReading(now, 50), "login")
			write(tc.incoming.Clone(), tc.login)
			entry, err := Read()
			if err != nil {
				t.Fatal(err)
			}
			got := entry.ProviderData["claude"]
			kept := got.Error == "" && len(got.Windows) == 1 && got.Windows[0].Utilization == 50
			if kept != tc.wantKept || got.Stale != tc.wantStale {
				t.Fatalf("saved = %+v, want newer kept=%v stale=%v", got, tc.wantKept, tc.wantStale)
			}
		})
	}
}

// "Asked a moment ago" is never saved. It leaves a good reading of the same login
// in place and shows it, and otherwise leaves the source out, so that the next
// read asks again. A reading of another login is never shown for it.
func TestNotDueIsNeverSaved(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	statusline := pacedCacheReading(now, 50)
	statusline.Windows[0].ObservationSource = "statusline"
	for _, tc := range []struct {
		name      string
		saved     *provider.UsageData
		login     string
		wantShown bool
	}{
		{"nothing saved", nil, "", false},
		{"reading of this login", pacedCacheReading(now, 50), "login", true},
		{"failure of this login", &provider.UsageData{Provider: "claude", SourceID: "default", FetchedAt: now, Error: "API returned 500"}, "login", false},
		{"reading of another login", pacedCacheReading(now, 50), "other", false},
		{"status line of another login", statusline, "other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pacedCacheDir(t)
			if tc.saved != nil {
				if err := UpdateProvider("claude", tc.saved, tc.login); err != nil {
					t.Fatal(err)
				}
			}
			notDue := &provider.UsageData{Provider: "claude", SourceID: "default", FetchedAt: now, Error: (&provider.NotDueError{Next: now.Add(time.Minute)}).Error()}
			if !provider.IsNotDue(notDue) {
				t.Fatal("test data is not a not-due result")
			}
			if err := UpdateProvider("claude", notDue, "login"); err != nil {
				t.Fatal(err)
			}
			if entry, err := Read(); err == nil && provider.IsNotDue(entry.ProviderData["claude"]) {
				t.Fatal("UpdateProvider saved the not-due result")
			}
			result := &provider.MultiFetchResult{Results: map[string]*provider.UsageData{"claude": notDue},
				SourceRevisions: map[string]string{"claude": "login"}, FetchedAt: now}
			if err := Write(result); err != nil {
				t.Fatal(err)
			}
			entry, err := Read()
			if err != nil {
				t.Fatal(err)
			}
			if provider.IsNotDue(entry.ProviderData["claude"]) {
				t.Fatal("the not-due result was saved")
			}
			if got := entry.CoversCurrent([]string{"claude"}, map[string]string{"claude": "login"}); got != tc.wantShown {
				t.Errorf("cache answers for this login = %v, want %v", got, tc.wantShown)
			}
			if shown := result.Results["claude"]; provider.IsNotDue(shown) == tc.wantShown {
				t.Errorf("shown = %+v", shown)
			}
		})
	}
}

func TestClaudeStatuslineCannotLowerUsageInSamePeriod(t *testing.T) {
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	reset := at.Add(4 * time.Hour)
	prior := &provider.UsageData{Provider: "claude", FetchedAt: at, PolledAt: at, Windows: []provider.UsageWindow{
		{Name: "5h", Utilization: 55, ResetsAt: reset, ObservedAt: at, ObservationSource: "api"},
	}}
	next := at.Add(time.Minute)
	incoming := &provider.UsageData{Provider: "claude", FetchedAt: next, Windows: []provider.UsageWindow{
		{Name: "5h", Utilization: 40, ResetsAt: reset, ObservedAt: next, ObservationSource: "statusline"},
	}}
	merged, accepted := mergeClaudeStatusline(prior, incoming)
	if len(accepted) != 0 || merged.Windows[0].Utilization != 55 || !merged.FetchedAt.Equal(at) {
		t.Fatalf("lower passive reading accepted: utilization=%v accepted=%d age=%v", merged.Windows[0].Utilization, len(accepted), merged.FetchedAt)
	}
	// A successful later API correction is allowed to lower the number.
	correction := incoming.Clone()
	correction.Windows[0].ObservationSource = "api"
	correction.PolledAt = next
	if got := mergeClaudeFetch(prior, correction); got.Windows[0].Utilization != 40 {
		t.Fatalf("API correction = %v, want 40", got.Windows[0].Utilization)
	}
	// A genuinely later reset is a new period even for passive data.
	incoming.Windows[0].ResetsAt = reset.Add(5 * time.Hour)
	if got, accepted := mergeClaudeStatusline(prior, incoming); got.Windows[0].Utilization != 40 || len(accepted) != 1 {
		t.Fatalf("new period not accepted: utilization=%v accepted=%d", got.Windows[0].Utilization, len(accepted))
	}
}

func TestClaudeResetJitterAcrossSecondKeepsNewerAPIReading(t *testing.T) {
	at := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	reset := at.Add(4*time.Hour + 157*time.Millisecond)
	old := &provider.UsageData{Provider: "claude", FetchedAt: at, PolledAt: at, Windows: []provider.UsageWindow{
		{Name: "5h", Utilization: 40, ResetsAt: reset, ObservedAt: at, ObservationSource: "api"},
	}}
	next := old.Clone()
	next.FetchedAt = at.Add(time.Minute)
	next.PolledAt = next.FetchedAt
	next.Windows[0].ObservedAt = next.FetchedAt
	next.Windows[0].ResetsAt = reset.Add(-169 * time.Millisecond)
	next.Windows[0].Utilization = 55
	if got := mergeClaudeFetch(old, next); got.Windows[0].Utilization != 55 {
		t.Fatalf("newest jittered API reading = %v, want 55", got.Windows[0].Utilization)
	}
}

func TestClaudeStatuslinePreservesLegacyPollAge(t *testing.T) {
	at := time.Now().UTC()
	old := &provider.UsageData{Provider: "claude", FetchedAt: at, Windows: []provider.UsageWindow{
		{Name: "5h", Utilization: 40, ResetsAt: at.Add(time.Hour)},
	}}
	next := old.Clone()
	next.FetchedAt = at.Add(time.Minute)
	next.Windows[0].ObservationSource = "statusline"
	next.Windows[0].Utilization = 45
	merged, _ := mergeClaudeStatusline(old, next)
	if got := merged.LastPolled(); !got.Equal(at) {
		t.Fatalf("poll time = %s, want original legacy API age %s", got, at)
	}
}
