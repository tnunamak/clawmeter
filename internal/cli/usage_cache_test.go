package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

// useUsageCacheTestDir points the usage cache and config at a temporary directory
// and sets the marker wait, restoring the package values when the test ends.
func useUsageCacheTestDir(t *testing.T, wait time.Duration) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("HOME", dir)
	savedWait, savedRetry := usageCacheWait, usageCacheRetry
	usageCacheWait, usageCacheRetry = wait, 5*time.Millisecond
	t.Cleanup(func() { usageCacheWait, usageCacheRetry = savedWait, savedRetry })
}

// writeUsageCache writes a cache entry that covers no source, fetched at fetchedAt.
func writeUsageCache(t *testing.T, fetchedAt time.Time) {
	t.Helper()
	if err := cache.Write(&provider.MultiFetchResult{
		Results:         map[string]*provider.UsageData{},
		SourceRevisions: map[string]string{},
		FetchedAt:       fetchedAt,
	}); err != nil {
		t.Fatal(err)
	}
}

// holdUsageMarker holds the fetch marker, as another process's fetch would, until
// the test ends.
func holdUsageMarker(t *testing.T) {
	t.Helper()
	release, ok, err := cache.TakeFetchMarker()
	if err != nil || !ok {
		t.Fatalf("hold marker: ok=%v err=%v", ok, err)
	}
	t.Cleanup(release)
}

// coverageStub is a configured source with no usage, for the coverage tests.
type coverageStub struct{ name string }

func (p coverageStub) Name() string                                            { return p.name }
func (p coverageStub) DisplayName() string                                     { return p.name }
func (p coverageStub) Description() string                                     { return "" }
func (p coverageStub) DashboardURL() string                                    { return "" }
func (p coverageStub) IsConfigured() bool                                      { return true }
func (p coverageStub) FetchUsage(context.Context) (*provider.UsageData, error) { return nil, nil }

// A fresh cache that covers every configured source serves the read, and the
// read takes no fetch marker.
func TestReadUsageCacheServesAFreshEntryWithoutFetching(t *testing.T) {
	useUsageCacheTestDir(t, time.Second)
	writeUsageCache(t, time.Now())
	entry, release, err := readUsageCache(provider.NewRegistry(), &config.Config{})
	if err != nil || entry == nil {
		t.Fatalf("a fresh cache covering nothing configured was not served: entry=%v err=%v", entry, err)
	}
	if held, ok, _ := cache.TakeFetchMarker(); !ok {
		t.Fatal("serving from the cache left the fetch marker held")
	} else {
		held()
	}
	release()
}

// A read that finds the marker held past the wait bound, with no cache to serve,
// returns errFetchInProgress and no entry. The caller then fetches nothing.
func TestReadUsageCacheNeverFetchesPastAnOverdueMarker(t *testing.T) {
	useUsageCacheTestDir(t, 100*time.Millisecond)
	holdUsageMarker(t)
	start := time.Now()
	entry, release, err := readUsageCache(provider.NewRegistry(), &config.Config{})
	if !errors.Is(err, errFetchInProgress) {
		t.Fatalf("err = %v; want errFetchInProgress", err)
	}
	if entry != nil {
		t.Fatal("served an entry from an empty cache")
	}
	if waited := time.Since(start); waited < 100*time.Millisecond {
		t.Fatalf("returned after %v, before the wait bound", waited)
	}
	release()
}

// A read that waits out another fetch serves the cache when it covers every
// configured source, even when it is older than a poll interval, because the view
// shows the age.
func TestReadUsageCacheServesAnOverdueCoveringEntry(t *testing.T) {
	useUsageCacheTestDir(t, 100*time.Millisecond)
	writeUsageCache(t, time.Now().Add(-2*time.Hour))
	holdUsageMarker(t)
	entry, release, err := readUsageCache(provider.NewRegistry(), &config.Config{})
	if err != nil || entry == nil {
		t.Fatalf("overdue wait with a covering cache: entry=%v err=%v; want the cache", entry, err)
	}
	release()
}

// An overdue cache that does not cover a configured source is not served. Waiting
// out the fetch cannot give it the source's reading, so the read fails instead.
func TestReadUsageCacheRefusesAnOverdueEntryThatDoesNotCover(t *testing.T) {
	useUsageCacheTestDir(t, 100*time.Millisecond)
	writeUsageCache(t, time.Now().Add(-2*time.Hour))
	holdUsageMarker(t)
	registry := provider.NewRegistry()
	if err := registry.Register(coverageStub{name: "coverage-stub"}); err != nil {
		t.Fatal(err)
	}
	entry, release, err := readUsageCache(registry, &config.Config{})
	if !errors.Is(err, errFetchInProgress) || entry != nil {
		t.Fatalf("entry=%v err=%v; want errFetchInProgress and no entry", entry, err)
	}
	release()
}

// A read that takes the marker holds it until release, so other reads wait on
// this fetch instead of starting another.
func TestReadUsageCacheHoldsTheMarkerItTakes(t *testing.T) {
	useUsageCacheTestDir(t, time.Second)
	holder, ok, err := cache.TakeFetchMarker()
	if err != nil || !ok {
		t.Fatalf("hold marker: ok=%v err=%v", ok, err)
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		holder()
	}()
	entry, release, err := readUsageCache(provider.NewRegistry(), &config.Config{})
	if err != nil {
		t.Fatalf("err = %v; want the marker once the other fetch ends", err)
	}
	if entry != nil {
		t.Fatal("served an entry from an empty cache")
	}
	if _, ok, _ := cache.TakeFetchMarker(); ok {
		t.Fatal("the read that fetches did not hold the marker")
	}
	release()
	if again, ok, _ := cache.TakeFetchMarker(); !ok {
		t.Fatal("release did not free the marker")
	} else {
		again()
	}
}

// When no marker can be taken, because the cache directory cannot be created, the
// read returns no entry and no error, so the caller fetches without a marker. It
// does not wait out the wait bound for a marker it cannot have.
func TestReadUsageCacheFetchesWithoutAMarkerWhenNoneCanBeTaken(t *testing.T) {
	useUsageCacheTestDir(t, 5*time.Second)
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", blocked)
	t.Setenv("LOCALAPPDATA", blocked)
	t.Setenv("HOME", blocked)
	start := time.Now()
	entry, release, err := readUsageCache(provider.NewRegistry(), &config.Config{})
	if err != nil || entry != nil {
		t.Fatalf("entry=%v err=%v; want no entry and no error, so the caller fetches", entry, err)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("waited %v for a marker that cannot be taken", waited)
	}
	release()
}

// A status read that waits out another process's fetch, with no cache to serve,
// fails with exit code 1 and no output. Before, it fetched on its own.
func TestStatusFailsInsteadOfFetchingPastAnOverdueMarker(t *testing.T) {
	useUsageCacheTestDir(t, 100*time.Millisecond)
	holdUsageMarker(t)
	output, _, code := loadStatusOutput(false)
	if code != 1 || output != nil {
		t.Fatalf("code=%d output-present=%v; want code 1 and no output", code, output != nil)
	}
}

// sharedStub is a counting fake source for the shared-cache fetch tests.
type sharedStub struct {
	name, id, revision string
	fetches            *int
	utilization        float64
	expired            bool
}

func (p sharedStub) Name() string           { return p.name }
func (p sharedStub) DisplayName() string    { return p.name }
func (p sharedStub) Description() string    { return "" }
func (p sharedStub) DashboardURL() string   { return "" }
func (p sharedStub) IsConfigured() bool     { return true }
func (p sharedStub) SourceID() string       { return p.id }
func (p sharedStub) SourceLabel() string    { return p.id }
func (p sharedStub) SourceRevision() string { return p.revision }
func (p sharedStub) FetchUsage(context.Context) (*provider.UsageData, error) {
	*p.fetches++
	if p.expired {
		return &provider.UsageData{Provider: p.name, SourceID: p.id, FetchedAt: time.Now(), IsExpired: true, Error: "login expired"}, nil
	}
	return &provider.UsageData{
		Provider: p.name, SourceID: p.id, FetchedAt: time.Now(),
		Windows: []provider.UsageWindow{{Name: "5h", Utilization: p.utilization, ResetsAt: time.Now().Add(time.Hour)}},
	}, nil
}

func seedSharedCache(t *testing.T, top time.Time, results map[string]*provider.UsageData, revisions map[string]string) {
	t.Helper()
	if err := cache.Write(&provider.MultiFetchResult{Results: results, SourceRevisions: revisions, FetchedAt: top}); err != nil {
		t.Fatal(err)
	}
}

// A fresh cached reading is served with zero provider fetches, is not
// recorded as a new observation, and the JSON output carries the reading
// with its own fetched_at, so its age is the reading's true age.
func TestSharedCacheServesFreshReadingWithoutFetching(t *testing.T) {
	useUsageCacheTestDir(t, time.Second)
	cachedAt := time.Now().Add(-time.Minute).Truncate(time.Second)
	seedSharedCache(t, cachedAt, map[string]*provider.UsageData{
		"claude": {Provider: "claude", SourceID: "default", FetchedAt: cachedAt,
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: 42, ResetsAt: cachedAt.Add(time.Hour)}}},
	}, map[string]string{"claude": "rev-1"})
	fetches := 0
	p := sharedStub{name: "claude", id: "default", revision: "rev-1", fetches: &fetches, utilization: 99}
	result, _, fetched, err := fetchProvidersSharedCache(context.Background(), []provider.Provider{p}, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if fetches != 0 {
		t.Fatalf("fetches = %d, want 0 for a fresh cached reading", fetches)
	}
	if len(fetched) != 0 {
		t.Fatalf("fetched = %v, want none: a served cache reading is not a new observation", fetched)
	}
	got := result.Results["claude"]
	if got == nil || len(got.Windows) != 1 || got.Windows[0].Utilization != 42 || !got.FetchedAt.Equal(cachedAt) {
		t.Fatalf("served reading = %#v, want the cached 42%% reading fetched at %s", got, cachedAt)
	}
	output := &MultiProviderOutput{Providers: []ProviderFormatter{{Name: "claude", Family: "claude", SourceID: "default", DisplayName: "Claude", Data: got}}}
	doc, err := output.JSON(nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), `"utilization": 42`) || !strings.Contains(string(doc), cachedAt.Format(time.RFC3339)) {
		t.Fatalf("JSON output does not show the cached reading at its true age: %s", doc)
	}
}

// A stale cached reading is fetched once and merged into the cache; other
// providers' entries and the top-level FetchedAt are unchanged.
func TestSharedCacheFetchesStaleReadingAndMergesIntoCache(t *testing.T) {
	useUsageCacheTestDir(t, time.Second)
	top := time.Now().Add(-time.Hour).Truncate(time.Second)
	seedSharedCache(t, top, map[string]*provider.UsageData{
		"claude": {Provider: "claude", SourceID: "default", FetchedAt: top,
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: 10, ResetsAt: top.Add(2 * time.Hour)}}},
		"openai": {Provider: "openai", FetchedAt: top,
			Windows: []provider.UsageWindow{{Name: "7d", Utilization: 7, ResetsAt: top.Add(24 * time.Hour)}}},
	}, map[string]string{"claude": "rev-1"})
	fetches := 0
	p := sharedStub{name: "claude", id: "default", revision: "rev-1", fetches: &fetches, utilization: 55}
	result, _, fetched, err := fetchProvidersSharedCache(context.Background(), []provider.Provider{p}, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if fetches != 1 || len(fetched) != 1 {
		t.Fatalf("fetches = %d, fetched = %v; want one fetch recorded for history", fetches, fetched)
	}
	if got := result.Results["claude"]; got == nil || got.Windows[0].Utilization != 55 {
		t.Fatalf("result = %#v, want the fetched 55%% reading", got)
	}
	entry, err := cache.Read()
	if err != nil {
		t.Fatal(err)
	}
	if !entry.FetchedAt.Equal(top) {
		t.Fatalf("top-level fetched_at = %s, want unchanged %s", entry.FetchedAt, top)
	}
	if other := entry.ProviderData["openai"]; other == nil || other.Windows[0].Utilization != 7 {
		t.Fatalf("other provider entry = %#v, want untouched", other)
	}
	if merged := entry.ProviderData["claude"]; merged == nil || merged.Windows[0].Utilization != 55 {
		t.Fatalf("cached claude = %#v, want the fetched reading published for other processes", merged)
	}
}

// With two sources, only the stale one is fetched; the fresh one is served.
func TestSharedCacheFetchesOnlyTheStaleSource(t *testing.T) {
	useUsageCacheTestDir(t, time.Second)
	now := time.Now().Truncate(time.Second)
	seedSharedCache(t, now.Add(-time.Hour), map[string]*provider.UsageData{
		"claude": {Provider: "claude", SourceID: "default", FetchedAt: now.Add(-time.Minute),
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: 42, ResetsAt: now.Add(time.Hour)}}},
		"claude:work": {Provider: "claude", SourceID: "work", FetchedAt: now.Add(-time.Hour),
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: 10, ResetsAt: now.Add(time.Hour)}}},
	}, map[string]string{"claude": "rev-1", "claude:work": "rev-2"})
	freshFetches, staleFetches := 0, 0
	fresh := sharedStub{name: "claude", id: "default", revision: "rev-1", fetches: &freshFetches, utilization: 99}
	stale := sharedStub{name: "claude", id: "work", revision: "rev-2", fetches: &staleFetches, utilization: 66}
	result, _, fetched, err := fetchProvidersSharedCache(context.Background(), []provider.Provider{fresh, stale}, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if freshFetches != 0 || staleFetches != 1 {
		t.Fatalf("fetches fresh=%d stale=%d, want 0 and 1", freshFetches, staleFetches)
	}
	if len(fetched) != 1 || fetched["claude:work"] == nil {
		t.Fatalf("fetched = %v, want only the stale source", fetched)
	}
	if got := result.Results["claude"]; got == nil || got.Windows[0].Utilization != 42 {
		t.Fatalf("fresh source = %#v, want served 42%%", got)
	}
	if got := result.Results["claude:work"]; got == nil || got.Windows[0].Utilization != 66 {
		t.Fatalf("stale source = %#v, want fetched 66%%", got)
	}
}

// A young cached reading taken before a window reset describes the previous
// window, so it is fetched again instead of served.
func TestSharedCacheFetchesReadingTakenBeforeAReset(t *testing.T) {
	useUsageCacheTestDir(t, time.Second)
	now := time.Now().Truncate(time.Second)
	seedSharedCache(t, now.Add(-time.Minute), map[string]*provider.UsageData{
		"claude": {Provider: "claude", SourceID: "default", FetchedAt: now.Add(-time.Minute),
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: 100, ResetsAt: now.Add(-30 * time.Second)}}},
	}, map[string]string{"claude": "rev-1"})
	fetches := 0
	p := sharedStub{name: "claude", id: "default", revision: "rev-1", fetches: &fetches, utilization: 3}
	result, _, _, err := fetchProvidersSharedCache(context.Background(), []provider.Provider{p}, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if fetches != 1 {
		t.Fatalf("fetches = %d, want 1: a pre-reset reading must not be served", fetches)
	}
	if got := result.Results["claude"]; got == nil || got.Windows[0].Utilization != 3 {
		t.Fatalf("result = %#v, want the fetched post-reset 3%% reading", got)
	}
}

// When one account's fetch succeeds and another's login has expired, the
// expired account keeps its error. An older clean cache entry never hides it.
func TestSharedCacheKeepsAFailedSourcesErrorBesideAPublishedOne(t *testing.T) {
	useUsageCacheTestDir(t, time.Second)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	seedSharedCache(t, old, map[string]*provider.UsageData{
		"claude": {Provider: "claude", SourceID: "default", FetchedAt: old,
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: 10, ResetsAt: old.Add(2 * time.Hour)}}},
		"claude:work": {Provider: "claude", SourceID: "work", FetchedAt: old,
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: 20, ResetsAt: old.Add(2 * time.Hour)}}},
	}, map[string]string{"claude": "rev-1", "claude:work": "rev-2"})
	okFetches, badFetches := 0, 0
	good := sharedStub{name: "claude", id: "default", revision: "rev-1", fetches: &okFetches, utilization: 55}
	bad := sharedStub{name: "claude", id: "work", revision: "rev-2", fetches: &badFetches, expired: true}
	result, _, _, err := fetchProvidersSharedCache(context.Background(), []provider.Provider{good, bad}, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Results["claude"]; got == nil || got.Windows[0].Utilization != 55 {
		t.Fatalf("good source = %#v, want the fetched 55%% reading", got)
	}
	if got := result.Results["claude:work"]; got == nil || !got.IsExpired || got.Error == "" {
		t.Fatalf("expired source = %#v, want its login-expired error, not the old clean cache entry", got)
	}
}

// notDueStub is a source whose login another process asked about a moment ago,
// and which may have published its answer while this command was fetching.
type notDueStub struct {
	sharedStub
	publish func()
}

func (p notDueStub) FetchUsage(context.Context) (*provider.UsageData, error) {
	*p.fetches++
	if p.publish != nil {
		p.publish()
	}
	return nil, &provider.NotDueError{Next: time.Now().Add(time.Minute)}
}

// A source that was not asked again shows the last reading as it is, with its
// true age and no word of a refusal, and prefers what the other process has
// published since. Only a reading from before a reset is called stale.
func TestSharedCacheShowsTheLastReadingWhenTheSourceIsNotDue(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	reading := func(at, resets time.Time, used float64) *provider.UsageData {
		return &provider.UsageData{Provider: "claude", SourceID: "default", FetchedAt: at,
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: used, ResetsAt: resets}}}
	}
	for _, tc := range []struct {
		name      string
		cached    *provider.UsageData
		published *provider.UsageData
		wantUsed  float64
		wantStale bool
	}{
		{"kept", reading(now.Add(-6*time.Minute), now.Add(time.Hour), 42), nil, 42, false},
		{"published meanwhile", reading(now.Add(-6*time.Minute), now.Add(time.Hour), 42), reading(now, now.Add(time.Hour), 55), 55, false},
		{"before a reset", reading(now.Add(-time.Minute), now.Add(-30*time.Second), 100), nil, 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useUsageCacheTestDir(t, time.Second)
			seedSharedCache(t, tc.cached.FetchedAt, map[string]*provider.UsageData{"claude": tc.cached}, map[string]string{"claude": "rev-1"})
			fetches := 0
			p := notDueStub{sharedStub: sharedStub{name: "claude", id: "default", revision: "rev-1", fetches: &fetches}}
			if tc.published != nil {
				p.publish = func() {
					if err := cache.UpdateProvider("claude", tc.published, "rev-1"); err != nil {
						t.Error(err)
					}
				}
			}
			result, entry, fetched, err := fetchProvidersSharedCache(context.Background(), []provider.Provider{p}, &config.Config{})
			if err != nil {
				t.Fatal(err)
			}
			if applySourceFallbacks([]provider.Provider{p}, result, entry) {
				t.Error("a request that was not sent counts as a failure")
			}
			got := result.Results["claude"]
			if got == nil || got.Error != "" || len(got.Windows) != 1 || got.Windows[0].Utilization != tc.wantUsed || got.Stale != tc.wantStale {
				t.Fatalf("shown = %#v, want %v%% stale=%v", got, tc.wantUsed, tc.wantStale)
			}
			if data := fetched["claude"]; data != nil && data.Error == "" {
				t.Fatalf("history would record %#v, which was not observed", data)
			}
		})
	}
}

// Every reading says when it was taken and how old it is, fresh or stale, in
// both layouts. A window older than the rest is named with its own age.
func TestStatusAlwaysSaysHowOldAReadingIs(t *testing.T) {
	now := time.Now()
	// Just after midnight the reading is from yesterday, and its date is shown too.
	layoutOfTime := "15:04"
	if now.Add(-3*time.Minute).YearDay() != now.YearDay() {
		layoutOfTime = "Jan 2 15:04"
	}
	for _, stale := range []bool{false, true} {
		data := &provider.UsageData{Provider: "claude", Stale: stale, FetchedAt: now.Add(-3 * time.Minute), Windows: []provider.UsageWindow{
			{Name: "5h", Utilization: 12, ResetsAt: now.Add(time.Hour), ObservedAt: now.Add(-3 * time.Minute)},
			{Name: "7d Fable", Utilization: 7, ResetsAt: now.Add(30 * time.Hour), ObservedAt: now.Add(-11 * time.Minute)},
		}}
		pf := ProviderFormatter{Name: "claude", Display: "Claude", Data: data}
		color := strings.Join((&MultiProviderOutput{Providers: []ProviderFormatter{pf}}).buildView(now).colorTable(), "\n")
		for layout, text := range map[string]string{"plain": pf.FormatPlain(), "color": color} {
			if !strings.Contains(text, "updated "+data.FetchedAt.Local().Format(layoutOfTime)+", 3m ago; 7d Fable 11m ago") {
				t.Errorf("stale=%v %s output has no age: %q", stale, layout, text)
			}
		}
	}
}

// recordedHistory returns every history line saved so far.
func recordedHistory(t *testing.T) string {
	t.Helper()
	dir, err := cache.Path("history")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var lines strings.Builder
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(data)
	}
	return lines.String()
}

// A full status or check that was not due shows the last reading, does not record
// it in history as a new observation, and never saves "asked a moment ago".
func TestFetchAllWhenTheSourceIsNotDue(t *testing.T) {
	now := time.Now()
	last := &provider.UsageData{Provider: "claude", SourceID: "default", FetchedAt: now.Add(-6 * time.Minute),
		Windows: []provider.UsageWindow{{Name: "5h", Utilization: 42, ResetsAt: now.Add(time.Hour)}}}
	for _, tc := range []struct {
		name, savedLogin string
		wantShown        bool
	}{{"same login", "rev-1", true}, {"login renewed since", "rev-0", false}} {
		t.Run(tc.name, func(t *testing.T) {
			useUsageCacheTestDir(t, time.Second)
			seedSharedCache(t, last.FetchedAt, map[string]*provider.UsageData{"claude": last}, map[string]string{"claude": tc.savedLogin})
			fetches := 0
			registry := provider.NewRegistry()
			if err := registry.Register(notDueStub{sharedStub: sharedStub{name: "claude", id: "default", revision: "rev-1", fetches: &fetches}}); err != nil {
				t.Fatal(err)
			}
			result := fetchAllAndSave(context.Background(), registry, config.DefaultConfig())
			got := result.Results["claude"]
			if shown := got.Error == "" && !got.Stale && len(got.Windows) == 1; shown != tc.wantShown {
				t.Fatalf("shown = %+v", got)
			}
			if recordedHistory(t) != "" {
				t.Error("a reading that was not observed is in history")
			}
			entry, err := cache.Read()
			if err != nil {
				t.Fatal(err)
			}
			if provider.IsNotDue(entry.ProviderData["claude"]) {
				t.Error("the not-due result was saved")
			}
			if got := entry.CoversCurrent([]string{"claude"}, map[string]string{"claude": "rev-1"}); got != tc.wantShown {
				t.Errorf("the next status is answered from the cache = %v, want %v", got, tc.wantShown)
			}
		})
	}

	// The control: an observed reading is recorded where the test looks.
	useUsageCacheTestDir(t, time.Second)
	fetches := 0
	registry := provider.NewRegistry()
	if err := registry.Register(sharedStub{name: "claude", id: "default", revision: "rev-1", fetches: &fetches, utilization: 9}); err != nil {
		t.Fatal(err)
	}
	fetchAllAndSave(context.Background(), registry, config.DefaultConfig())
	if recordedHistory(t) == "" {
		t.Fatal("control: an observed reading is not in history")
	}
}

// After the clock is set back, a reading's time is in the future. The label says
// so instead of calling the reading new.
func TestStatusSaysWhenAReadingIsFromTheFuture(t *testing.T) {
	now := time.Now()
	for ahead, future := range map[time.Duration]bool{2 * time.Hour: true, time.Second: false} {
		label := updatedLabel(&provider.UsageData{FetchedAt: now.Add(ahead)}, nil, now)
		if strings.Contains(label, "in the future") != future || strings.Contains(label, "just now") == future {
			t.Errorf("%v ahead: %q", ahead, label)
		}
	}
}
