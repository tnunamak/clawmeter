package cli

import (
	"context"
	"errors"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

// usageCacheWait bounds how long a read waits behind another process's fetch.
// That fetch runs under a 30-second context and writes the cache right after, so
// a wait of this length normally ends with the cache filled. Tests shorten it.
var usageCacheWait = 30 * time.Second

// usageCacheRetry is how often a waiting read checks the cache and the marker.
var usageCacheRetry = 250 * time.Millisecond

// errFetchInProgress means another process is still fetching usage, and the cache
// cannot serve this read.
var errFetchInProgress = errors.New("another process is still fetching usage")

// readUsageCache returns the cached usage when it can serve this read. The cache
// serves while it is younger than one poll interval and covers every configured
// source at its current revision. Otherwise the read takes the fetch marker, so
// concurrent reads share one fetch. It then returns a nil entry and the marker's
// release, which the caller calls after writing the fetched data. A cache hit
// returns a release that does nothing.
//
// A read that waits usageCacheWait behind another process's fetch serves the
// cache if it covers every configured source, at any age, because the view shows
// the age. Otherwise it returns errFetchInProgress. It never fetches while another
// process holds the marker. If no marker can be taken at all, because the cache
// directory cannot be created or the platform has no file locks, it returns a nil
// entry and no error, and the caller fetches without one: nothing can coordinate
// that fetch.
func readUsageCache(registry *provider.Registry, cfg *config.Config) (*cache.Entry, func(), error) {
	noop := func() {}
	deadline := time.Now().Add(usageCacheWait)
	for {
		if entry := servableUsageCache(registry, cfg); entry != nil {
			return entry, noop, nil
		}
		release, ok, err := cache.TakeFetchMarker()
		if err != nil {
			return nil, noop, nil
		}
		if ok {
			// The previous holder may have filled the cache since the check above.
			if entry := servableUsageCache(registry, cfg); entry != nil {
				release()
				return entry, noop, nil
			}
			return nil, release, nil
		}
		if time.Now().After(deadline) {
			if entry := overdueUsageCache(registry); entry != nil {
				return entry, noop, nil
			}
			return nil, noop, errFetchInProgress
		}
		time.Sleep(usageCacheRetry)
	}
}

// servableUsageCache returns the cache entry when a read may serve from it, or
// nil. The poll interval is the freshness bound, so a served entry is never older
// than the tray would have fetched it.
func servableUsageCache(registry *provider.Registry, cfg *config.Config) *cache.Entry {
	entry, err := cache.Read()
	if err != nil || !entry.IsFresh(config.PollInterval(cfg.Settings.PollInterval)) {
		return nil
	}
	if !coversConfigured(entry, registry) {
		return nil
	}
	return entry
}

// overdueUsageCache returns the cache entry, whatever its age, when it covers
// every configured source, or nil.
func overdueUsageCache(registry *provider.Registry) *cache.Entry {
	entry, err := cache.Read()
	if err != nil || !coversConfigured(entry, registry) {
		return nil
	}
	return entry
}

// coversConfigured reports whether entry covers every configured source at its
// current revision.
func coversConfigured(entry *cache.Entry, registry *provider.Registry) bool {
	return entry.CoversCurrent(registry.ConfiguredNames(), sourceRevisions(registry.GetConfigured()))
}

// isLocalUsageSource reports whether a source only reads files this machine
// already saved, making no network call. The reset-observation source
// (claude_web) reads the browser extension's saved reset grants and the
// API-credit source (claude_api) reads its saved credit pools; neither polls
// Anthropic. They stay live on every run so a fresh extension reading shows
// at once, and their fetched readings are still published to the cache.
func isLocalUsageSource(p provider.Provider) bool {
	return p.Name() == provider.ClaudeResetSourceName || p.Name() == provider.ClaudeAPISourceName
}

// freshCachedReading returns the cached reading for p when it may be served
// with no network call: present, at the source's current revision, free of
// error, not stale or expired, matching the source, and fetched within one
// poll interval by its own FetchedAt.
func freshCachedReading(entry *cache.Entry, p provider.Provider, cfg *config.Config, now time.Time) *provider.UsageData {
	if entry == nil {
		return nil
	}
	key := provider.SourceKey(p)
	data := entry.ProviderData[key]
	if data == nil || data.Error != "" || data.Stale || data.IsExpired {
		return nil
	}
	if !cache.SourceRevisionMatches(entry.SourceRevisions, key, provider.SourceRevision(p)) {
		return nil
	}
	if !provider.UsageDataMatchesSource(data, p.Name(), provider.SourceID(p)) {
		return nil
	}
	polled := data.LastPolled()
	if polled.IsZero() || polled.After(now) || now.Sub(polled) > config.PollInterval(cfg.Settings.PollInterval) ||
		data.ResetPassedSinceFetch(now) {
		return nil
	}
	return data
}

// fetchProvidersSharedCache fetches a per-provider command's sources through
// the cache every process shares, one source at a time. A source whose cached
// reading is fresh (see freshCachedReading) is served with no network call;
// only the rest are fetched, under the cross-process fetch marker with the
// same semantics as readUsageCache: wait up to usageCacheWait behind another
// process, re-check the cache after taking the marker, and serve any-age
// cache rather than fetch while another process holds it. Each fetched good
// reading is merged into the cache with cache.UpdateProvider, so other
// providers' entries and the entry's top-level FetchedAt are untouched, and
// the tray and every other process can reuse it. Local file sources are read
// live every run (see isLocalUsageSource).
//
// It returns the merged result, the cache entry to fall back to for a source
// that brought no reading, and the readings actually fetched, which are the only
// ones history may record.
func fetchProvidersSharedCache(ctx context.Context, fetchSet []provider.Provider, cfg *config.Config) (*provider.MultiFetchResult, *cache.Entry, map[string]*provider.UsageData, error) {
	result := &provider.MultiFetchResult{
		Results:         make(map[string]*provider.UsageData, len(fetchSet)),
		SourceRevisions: make(map[string]string, len(fetchSet)),
		Errors:          make(map[string]error, len(fetchSet)),
		FetchedAt:       time.Now(),
	}
	fetched := make(map[string]*provider.UsageData)
	var local, remote []provider.Provider
	for _, p := range fetchSet {
		if isLocalUsageSource(p) {
			local = append(local, p)
		} else {
			remote = append(remote, p)
		}
	}
	merge := func(part *provider.MultiFetchResult) {
		for name, data := range part.Results {
			result.Results[name] = data
			fetched[name] = data
		}
		for name, revision := range part.SourceRevisions {
			result.SourceRevisions[name] = revision
		}
		for name, err := range part.Errors {
			result.Errors[name] = err
		}
	}
	// publish merges each fetched good reading into the shared cache and
	// reads it back, so the caller shows the reconciled reading (for Claude,
	// mergeClaudeFetch keeps a newer statusline window) that cache consumers
	// will see.
	publish := func(part *provider.MultiFetchResult) {
		// Only the readings written here are read back. A failed fetch keeps
		// its own error, so an older clean cache entry never hides it.
		var written []string
		for name, data := range part.Results {
			if data == nil || data.Error != "" || data.Stale || data.IsExpired {
				continue
			}
			if err := cache.UpdateProvider(name, data, part.SourceRevisions[name]); err == nil {
				written = append(written, name)
			}
		}
		if len(written) == 0 {
			return
		}
		entry, err := cache.Read()
		if err != nil || entry == nil {
			return
		}
		for _, name := range written {
			if cached := entry.ProviderData[name]; cached != nil &&
				cache.SourceRevisionMatches(entry.SourceRevisions, name, part.SourceRevisions[name]) {
				result.Results[name] = cached
			}
		}
	}
	var before *cache.Entry
	fetch := func(providers []provider.Provider) {
		if len(providers) == 0 {
			return
		}
		// The wait behind another process's fetch must not eat the fetch's
		// own budget.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		part := provider.FetchProvidersParallel(fetchCtx, providers)
		merge(part)
		publish(part)
		for _, data := range part.Results {
			if !provider.IsNotDue(data) {
				continue
			}
			// Another process asked a moment ago. Fall back to what it
			// published, not to the entry read before this fetch.
			if latest, err := cache.Read(); err == nil && latest != nil {
				before = latest
			}
			break
		}
	}

	fetch(local)

	entry, _ := cache.Read()
	before = entry
	serveFresh := func() []provider.Provider {
		var need []provider.Provider
		for _, p := range remote {
			key := provider.SourceKey(p)
			if _, done := result.Results[key]; done {
				continue
			}
			if data := freshCachedReading(entry, p, cfg, time.Now()); data != nil {
				result.Results[key] = data.Clone()
				if revision := provider.SourceRevision(p); revision != "" {
					result.SourceRevisions[key] = revision
				}
			} else {
				need = append(need, p)
			}
		}
		return need
	}
	need := serveFresh()
	if len(need) == 0 {
		return result, before, fetched, nil
	}
	deadline := time.Now().Add(usageCacheWait)
	for {
		release, ok, err := cache.TakeFetchMarker()
		if err != nil {
			// No marker can be taken; nothing can coordinate this fetch.
			fetch(need)
			return result, before, fetched, nil
		}
		if ok {
			// The previous holder may have filled the cache since the check
			// above; serve whatever it published and fetch only the rest.
			if fresh, err := cache.Read(); err == nil && fresh != nil {
				if before == nil {
					before = fresh
				}
				entry = fresh
			}
			need = serveFresh()
			fetch(need)
			release()
			return result, before, fetched, nil
		}
		if time.Now().After(deadline) {
			// Another process is still fetching. Serve its cache at any age
			// rather than spend the shared budget on a second call; the
			// output shows each reading's true age.
			for _, p := range need {
				key := provider.SourceKey(p)
				data := (*provider.UsageData)(nil)
				if entry != nil {
					data = entry.ProviderData[key]
				}
				if data == nil || !cache.SourceRevisionMatches(entry.SourceRevisions, key, provider.SourceRevision(p)) ||
					!provider.UsageDataMatchesSource(data, p.Name(), provider.SourceID(p)) {
					return result, before, fetched, errFetchInProgress
				}
				served := data.Clone()
				if served.Error == "" && !served.Stale && served.ResetPassedSinceFetch(time.Now()) {
					// Young but from before a reset: show it, labelled as old.
					served.MarkStale("taken before the last reset; another process is still fetching")
				}
				result.Results[key] = served
				if revision := provider.SourceRevision(p); revision != "" {
					result.SourceRevisions[key] = revision
				}
				if data.Error != "" {
					result.Errors[key] = errors.New(data.Error)
				}
			}
			return result, before, fetched, nil
		}
		time.Sleep(usageCacheRetry)
		if fresh, err := cache.Read(); err == nil && fresh != nil {
			entry = fresh
		}
		if need = serveFresh(); len(need) == 0 {
			return result, before, fetched, nil
		}
	}
}
