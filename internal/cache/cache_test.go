package cache

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

func TestUpdateProviderPreservesOtherDataAndCacheAge(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("HOME", dir)
	originalFetchedAt := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	if err := Write(&provider.MultiFetchResult{
		Results:   map[string]*provider.UsageData{"codex": {Provider: "openai", Windows: []provider.UsageWindow{{Name: "7d"}}}},
		FetchedAt: originalFetchedAt,
	}); err != nil {
		t.Fatal(err)
	}
	resetData := &provider.UsageData{Provider: "claude_web", SourceID: "web", ResetCredits: &provider.UsageResetCredits{Credits: []provider.UsageResetCredit{{Status: "available", ExpiresAt: time.Now().Add(time.Hour)}}}}
	if err := UpdateProvider("claude_web:web", resetData, ""); err != nil {
		t.Fatal(err)
	}
	got, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	if !got.FetchedAt.Equal(originalFetchedAt) {
		t.Fatalf("cache fetched_at = %s, want unchanged %s", got.FetchedAt, originalFetchedAt)
	}
	if got.ProviderData["codex"] == nil || got.ProviderData["claude_web:web"] == nil {
		t.Fatalf("provider cache entries = %#v, want Codex and Claude Web", got.ProviderData)
	}
	path, err := cachePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidatingErrorRoundTripCannotResurrectUsage(t *testing.T) {
	entry := Entry{ProviderData: map[string]*provider.UsageData{
		"xai": {
			Provider:              "xai",
			Error:                 "Grok usage percentage unavailable",
			InvalidatesPriorUsage: true,
		},
	}}
	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Entry
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	got := decoded.ProviderData["xai"]
	if got == nil || got.Error == "" || got.HasPresentableUsage() {
		t.Fatalf("round-tripped invalidation = %#v, want error-only data", got)
	}
}

func TestIsFresh(t *testing.T) {
	cases := []struct {
		name  string
		entry Entry
		want  bool
	}{
		{"fresh", Entry{FetchedAt: time.Now()}, true},
		{"4m old", Entry{FetchedAt: time.Now().Add(-4 * time.Minute)}, true},
		{"5m old (not fresh)", Entry{FetchedAt: time.Now().Add(-5 * time.Minute)}, false},
		{"10m old (not fresh)", Entry{FetchedAt: time.Now().Add(-10 * time.Minute)}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.entry.IsFresh(5 * time.Minute); got != c.want {
				t.Fatalf("IsFresh(5m) = %v, want %v", got, c.want)
			}
		})
	}
}

// A healthy reading from a 5-minute poll is 3 minutes old between polls. It must
// not be marked expired under the freshness bound the caller passes. A reading
// exactly at the bound is still fresh, as the view treats it.
func TestIsProviderStaleUsesTheGivenBound(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	at := now.Add(-3 * time.Minute)
	entry := Entry{FetchedAt: at, ProviderData: map[string]*provider.UsageData{
		"claude": {FetchedAt: at},
	}}
	if entry.IsProviderStale("claude", 11*time.Minute, now) {
		t.Fatal("a 3 minute old reading is stale under an 11 minute bound")
	}
	if !entry.IsProviderStale("claude", 2*time.Minute, now) {
		t.Fatal("a 3 minute old reading is fresh under a 2 minute bound")
	}

	atBound := Entry{ProviderData: map[string]*provider.UsageData{
		"claude": {FetchedAt: now.Add(-11 * time.Minute)},
	}}
	if atBound.IsProviderStale("claude", 11*time.Minute, now) {
		t.Fatal("a reading exactly at the bound is stale; the view calls it fresh")
	}
	if !atBound.IsProviderStale("claude", 11*time.Minute, now.Add(time.Nanosecond)) {
		t.Fatal("a reading past the bound is fresh")
	}
}

func TestCovers(t *testing.T) {
	entry := Entry{
		ProviderData: map[string]*provider.UsageData{
			"openai": {Provider: "openai"},
			"claude": {Provider: "claude"},
		},
	}

	cases := []struct {
		name string
		want []string
		out  bool
	}{
		{"empty want", nil, true},
		{"all present", []string{"openai", "claude"}, true},
		{"subset present", []string{"openai"}, true},
		{"missing one", []string{"openai", "gemini"}, false},
		{"all missing", []string{"gemini", "kimi"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := entry.Covers(c.want); got != c.out {
				t.Fatalf("Covers(%v) = %v, want %v", c.want, got, c.out)
			}
		})
	}
}

// Covers must treat an entry whose value is nil (provider was attempted but
// returned no data) as "covered" — otherwise the cache would never serve a
// provider that has yet to return a successful result.
func TestCoversTreatsNilEntryAsCovered(t *testing.T) {
	entry := Entry{
		ProviderData: map[string]*provider.UsageData{
			"openai": nil,
		},
	}
	if !entry.Covers([]string{"openai"}) {
		t.Fatal("Covers should return true when openai key exists, even if value is nil")
	}
}

func TestSourceEntriesRemainIndependent(t *testing.T) {
	entry := Entry{ProviderData: map[string]*provider.UsageData{
		"claude:personal": {Provider: "claude", SourceID: "personal"},
		"claude:work":     {Provider: "claude", SourceID: "work", Stale: true},
	}}
	if !entry.Covers([]string{"claude:personal", "claude:work"}) {
		t.Fatal("source cache entries should both be covered")
	}
	if entry.ProviderData["claude:personal"].Stale {
		t.Fatal("work stale state leaked into personal")
	}
	if !entry.ProviderData["claude:work"].Stale {
		t.Fatal("work stale state was lost")
	}
}

func TestSourceRevisionInvalidatesOnlyChangedSource(t *testing.T) {
	entry := Entry{ProviderData: map[string]*provider.UsageData{"claude:a": {}, "claude:b": {}}, SourceRevisions: map[string]string{"claude:a": "old", "claude:b": "same"}}
	if entry.CoversCurrent([]string{"claude:a", "claude:b"}, map[string]string{"claude:a": "new", "claude:b": "same"}) {
		t.Fatal("changed source should invalidate cache coverage")
	}
	if !entry.CoversCurrent([]string{"claude:b"}, map[string]string{"claude:b": "same"}) {
		t.Fatal("unchanged source should remain covered")
	}
	if (&Entry{ProviderData: map[string]*provider.UsageData{"claude:b": {}}}).CoversCurrent(
		[]string{"claude:b"}, map[string]string{"claude:b": "current"},
	) {
		t.Fatal("cache without provenance should not cover a revisioned source")
	}
	if entry.CoversCurrent([]string{"claude:a"}, map[string]string{}) {
		t.Fatal("revisioned cache must not cover a source that is now unrevisioned")
	}
	if !(&Entry{ProviderData: map[string]*provider.UsageData{"claude": {}}}).CoversCurrent(
		[]string{"claude"}, map[string]string{},
	) {
		t.Fatal("legacy unrevisioned source should cover legacy unrevisioned cache")
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != "" && contains(string(encoded), "/") {
		t.Fatal("cache revision must not expose a raw path")
	}
}

func TestCredentialRotationCannotReuseCachedAccountData(t *testing.T) {
	oldRevision := provider.CredentialSourceRevision("env-name\x00WORK_KEY", "account-a-secret")
	newRevision := provider.CredentialSourceRevision("env-name\x00WORK_KEY", "account-b-secret")
	if oldRevision == newRevision {
		t.Fatal("credential rotation did not change the source revision")
	}
	entry := Entry{
		ProviderData:    map[string]*provider.UsageData{"synthetic:work": {Provider: "synthetic", SourceID: "work"}},
		SourceRevisions: map[string]string{"synthetic:work": oldRevision},
	}
	if entry.CoversCurrent([]string{"synthetic:work"}, map[string]string{"synthetic:work": newRevision}) {
		t.Fatal("account B matched account A's cached usage")
	}
	for _, revision := range []string{oldRevision, newRevision} {
		if strings.Contains(revision, "account-") || strings.Contains(revision, "WORK_KEY") {
			t.Fatalf("source revision disclosed credential material: %q", revision)
		}
	}
}

func contains(s, needle string) bool {
	for i := 0; i+len(needle) <= len(s); i++ {
		if s[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// Entries written before the schema version existed hold Claude extra-usage
// values 100x too large. They must not be served, fresh or as stale fallback.
func TestReadRejectsCacheWrittenWithOldClaudeUnits(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("LocalAppData", root)
	dir, err := cacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"provider_data":{"claude":{"provider":"claude","windows":[{"name":"extra","utilization":100,"resets_at":"0001-01-01T00:00:00Z","limit":200000,"used":200400}]}},"fetched_at":"2026-10-07T12:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "usage.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if entry, err := Read(); err == nil {
		t.Fatalf("Read served pre-version cache: %#v", entry)
	}
	if err := Write(&provider.MultiFetchResult{Results: map[string]*provider.UsageData{"claude": {Provider: "claude"}}, FetchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(); err != nil {
		t.Fatalf("Read of current-version cache: %v", err)
	}
}

// A CLI-fetched Claude reading merged with UpdateProvider cannot clobber a
// newer statusline window already in the cache: mergeClaudeFetch keeps the
// later observation per window.
func TestUpdateProviderKeepsNewerStatuslineWindow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("HOME", dir)
	now := time.Now().Truncate(time.Second)
	reset := now.Add(time.Hour)
	if err := Write(&provider.MultiFetchResult{
		Results: map[string]*provider.UsageData{"claude": {
			Provider: "claude", SourceID: "default", FetchedAt: now,
			Windows: []provider.UsageWindow{{Name: "5h", Utilization: 40, ResetsAt: reset, ObservedAt: now, ObservationSource: "statusline"}},
		}},
		FetchedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	// An API fetch that started earlier lands after the statusline write.
	fetched := &provider.UsageData{
		Provider: "claude", SourceID: "default", FetchedAt: now.Add(-time.Minute),
		Windows: []provider.UsageWindow{{Name: "5h", Utilization: 35, ResetsAt: reset, ObservedAt: now.Add(-time.Minute), ObservationSource: "api"}},
	}
	if err := UpdateProvider("claude", fetched, ""); err != nil {
		t.Fatal(err)
	}
	got, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	window := got.ProviderData["claude"].Windows[0]
	if window.Utilization != 40 || window.ObservationSource != "statusline" {
		t.Fatalf("window = %#v, want the newer statusline observation kept", window)
	}
}
