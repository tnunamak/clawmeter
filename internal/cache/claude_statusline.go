package cache

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

var errUsageWriteBusy = errors.New("usage cache write in progress")

// Serialize local read-modify-write operations across the tray, CLI and
// statusline processes. This is distinct from the lock held during API fetches.
// usageWriteWait is how long a periodic fetch waits for another writer. Only the
// statusline hook gives up quickly, so a fetch is not dropped when many
// processes write at once.
const usageWriteWait = 10 * time.Second

func lockUsageWrite(wait time.Duration) (func(), error) {
	path, err := Path("usage.writing")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		locked, err := tryFileLock(f)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		if locked {
			return func() {
				_ = unlockFile(f)
				_ = f.Close()
			}, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			_ = f.Close()
			return nil, errUsageWriteBusy
		}
		time.Sleep(min(time.Millisecond, remaining))
	}
}

// UpdateClaudeStatusline merges an already attributed passive reading and
// returns just the newly accepted windows, suitable for the history writer.
// A busy cache misses this hook rather than delaying the user's statusline.
func UpdateClaudeStatusline(name string, incoming *provider.UsageData, revision string) (*provider.UsageData, error) {
	if incoming == nil || incoming.Provider != "claude" || incoming.FetchedAt.IsZero() ||
		incoming.Error != "" || incoming.IsExpired || incoming.Stale || len(incoming.Windows) == 0 {
		return nil, nil
	}
	if !writeMu.TryLock() {
		return nil, nil
	}
	defer writeMu.Unlock()
	unlock, err := lockUsageWrite(25 * time.Millisecond)
	if errors.Is(err, errUsageWriteBusy) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unlock()
	entry, err := Read()
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		entry = &Entry{}
	}
	prior := sameClaudeSource(entry, name, incoming, revision)
	merged, accepted := mergeClaudeStatusline(prior, incoming)
	if len(accepted) == 0 {
		return nil, nil
	}
	putProvider(entry, name, merged, revision)
	if err := writeEntry(*entry); err != nil {
		return nil, err
	}
	observed := *incoming
	observed.Windows = accepted
	return &observed, nil
}

func sameClaudeSource(entry *Entry, name string, incoming *provider.UsageData, revision string) *provider.UsageData {
	if entry == nil || incoming == nil || incoming.Provider != "claude" || !SourceRevisionMatches(entry.SourceRevisions, name, revision) {
		return nil
	}
	prior := entry.ProviderData[name]
	if !provider.UsageDataMatchesSource(prior, "claude", incoming.SourceID) {
		return nil
	}
	return prior
}

func subscriptionWindow(name string) bool { return name == "5h" || name == "7d All" }

func normalizeObservation(w provider.UsageWindow, fallback time.Time) provider.UsageWindow {
	if w.ObservedAt.IsZero() {
		w.ObservedAt = fallback
	}
	if w.ObservationSource == "" {
		w.ObservationSource = "api"
	}
	return w
}

// A materially later reset identifies a new window. Within one period, a
// passive status line can advance usage but cannot establish a decrease;
// only a later provider reading can do that.
func windowWins(incoming, previous provider.UsageWindow) bool {
	if incoming.ObservedAt.Before(previous.ObservedAt) {
		return false
	}
	if !incoming.ResetsAt.IsZero() && !previous.ResetsAt.IsZero() {
		if order := provider.CompareClaudeResetPeriod(incoming.ResetsAt, previous.ResetsAt); order != 0 {
			return order > 0
		}
		if incoming.ObservationSource == "statusline" && incoming.Utilization < previous.Utilization {
			return false
		}
	}
	return incoming.ObservedAt.After(previous.ObservedAt)
}

func findWindow(windows []provider.UsageWindow, name string) int {
	for i, w := range windows {
		if w.Name == name {
			return i
		}
	}
	return -1
}

func mergeClaudeStatusline(prior, current *provider.UsageData) (*provider.UsageData, []provider.UsageWindow) {
	var data *provider.UsageData
	if prior != nil && !prior.IsExpired {
		data = prior.Clone()
		// Preserve the legacy API poll time before a passive observation
		// can move FetchedAt or replace its last API window.
		data.PolledAt = prior.LastPolled()
		for i, w := range data.Windows {
			data.Windows[i] = normalizeObservation(w, data.FetchedAt)
		}
	} else {
		data = &provider.UsageData{}
	}
	var accepted []provider.UsageWindow
	for _, w := range current.Windows {
		if !subscriptionWindow(w.Name) || w.ObservationSource != "statusline" {
			continue
		}
		w = normalizeObservation(w, current.FetchedAt)
		i := findWindow(data.Windows, w.Name)
		if i >= 0 {
			previous := data.Windows[i]
			if !windowWins(w, previous) ||
				(previous.ObservationSource == w.ObservationSource && previous.ResetsAt.Equal(w.ResetsAt) &&
					previous.Utilization == w.Utilization && w.ObservedAt.Sub(previous.ObservedAt) < 5*time.Second) {
				continue
			}
			data.Windows[i] = w
		} else {
			data.Windows = append(data.Windows, w)
		}
		accepted = append(accepted, w)
		if w.ObservedAt.After(data.FetchedAt) {
			data.FetchedAt = w.ObservedAt
		}
	}
	if len(accepted) > 0 {
		data.Provider, data.SourceID, data.SourceLabel = current.Provider, current.SourceID, current.SourceLabel
		data.Error, data.Warning, data.Stale, data.IsExpired = "", "", false, false
	}
	return data, accepted
}

func hasClaudeStatusline(data *provider.UsageData) bool {
	if data == nil {
		return false
	}
	for _, w := range data.Windows {
		if subscriptionWindow(w.Name) && w.ObservationSource == "statusline" {
			return true
		}
	}
	return false
}

func mergeClaudeFetch(prior, incoming *provider.UsageData) *provider.UsageData {
	if prior == nil || incoming == nil || incoming.IsExpired || incoming.InvalidatesPriorUsage {
		return incoming
	}
	// A process whose poll failed falls back to the saved reading before it
	// writes. An error that still arrives beside a good reading of the same login
	// means another process published that reading in the meantime.
	if incoming.Error != "" && !incoming.HasPresentableUsage() && goodReading(prior) {
		return prior
	}
	// A process that kept its last reading, or marked it stale after a failed
	// poll, can write it after another process published a newer one. The newer
	// poll is then the one to build on.
	if goodReading(prior) && !prior.Stale && !incoming.PolledAt.IsZero() &&
		prior.PolledAt.After(incoming.PolledAt) && !prior.PolledAt.After(time.Now()) {
		prior, incoming = incoming, prior
	}
	if incoming.Error != "" || incoming.Stale {
		// A failed poll has no observation that could overwrite a passive one.
		// Age is still measured from the accepted observation, not from this poll.
		if hasClaudeStatusline(prior) && !prior.IsExpired && (incoming.Error != "" || !incoming.FetchedAt.After(prior.FetchedAt)) {
			return prior
		}
		return incoming
	}
	if prior.IsExpired {
		return incoming
	}
	out := incoming.Clone()
	for i, w := range out.Windows {
		out.Windows[i] = normalizeObservation(w, incoming.FetchedAt)
	}
	for _, w := range prior.Windows {
		if !subscriptionWindow(w.Name) {
			continue
		}
		w = normalizeObservation(w, prior.FetchedAt)
		// A saved window dated in the future comes from a clock that was since set
		// back. Discard it even when the new poll did not report this window.
		if w.ObservedAt.After(time.Now()) {
			continue
		}
		i := findWindow(out.Windows, w.Name)
		if i >= 0 && windowWins(out.Windows[i], w) {
			continue
		}
		if i >= 0 {
			out.Windows[i] = w
		} else {
			out.Windows = append(out.Windows, w)
		}
		if w.ObservedAt.After(out.FetchedAt) {
			out.FetchedAt = w.ObservedAt
		}
	}
	return out
}

func wrapUsageLockError(err error) error { return fmt.Errorf("lock usage cache: %w", err) }
