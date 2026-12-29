//go:build tray

package tray

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/status"
)

// thresholdRun is a tray's life as far as usage warnings go. start is a tray
// start with the same cache folder; read is one reading of one window.
type thresholdRun struct {
	path    string
	notices []string
}

func newThresholdRun(t *testing.T) *thresholdRun {
	t.Helper()
	oldCfg, oldSend := cfg, sendThresholdNotification
	s.mu.Lock()
	oldSamples, oldPath := s.thresholdUtilization, s.thresholdPath
	s.mu.Unlock()
	t.Cleanup(func() {
		cfg, sendThresholdNotification = oldCfg, oldSend
		s.mu.Lock()
		s.thresholdUtilization, s.thresholdPath = oldSamples, oldPath
		s.mu.Unlock()
	})
	r := &thresholdRun{path: filepath.Join(t.TempDir(), thresholdFile)}
	// Registered after TempDir, so it runs before the folder is removed.
	t.Cleanup(func() { thresholdSaves.wait(time.Minute) })
	cfg = config.DefaultConfig()
	sendThresholdNotification = func(_, _, urgency string) { r.notices = append(r.notices, urgency) }
	r.start()
	return r
}

func (r *thresholdRun) start() {
	thresholdSaves.wait(time.Minute)
	restoreThresholds(r.path)
}

func (r *thresholdRun) read(used float64, resetsAt time.Time) { r.readAt(time.Now(), used, resetsAt) }

func (r *thresholdRun) readAt(fetchedAt time.Time, used float64, resetsAt time.Time) {
	checkThresholds(map[string]*provider.UsageData{"openai": {
		Provider: "openai", FetchedAt: fetchedAt,
		Windows: []provider.UsageWindow{{Name: "7d", Utilization: used, ResetsAt: resetsAt}},
	}}, nil)
}

func (r *thresholdRun) want(t *testing.T, when string, urgencies ...string) {
	t.Helper()
	if !slices.Equal(r.notices, urgencies) {
		t.Fatalf("%s: notices = %v, want %v", when, r.notices, urgencies)
	}
	r.notices = nil
}

func TestWarningIsNotRepeatedByATrayStart(t *testing.T) {
	r := newThresholdRun(t)
	reset := time.Now().Add(72 * time.Hour)
	r.read(85, reset)
	r.want(t, "first crossing", "normal")

	r.start()
	r.read(85, reset)
	r.want(t, "after a restart")

	r.start()
	r.read(96, reset)
	r.want(t, "crossing the next level after a restart", "critical")
}

func TestSavedSampleDoesNotSilenceALaterCrossing(t *testing.T) {
	reset := time.Now().Add(72 * time.Hour)
	for _, tc := range []struct {
		name      string
		saved     float64
		nextReset time.Time
		next      float64
	}{
		{"first crossing happens after the restart", 70, reset, 85},
		{"new period", 85, reset.Add(7 * 24 * time.Hour), 85},
		{"another login, whose window resets sooner", 85, reset.Add(-48 * time.Hour), 85},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newThresholdRun(t)
			r.read(tc.saved, reset)
			r.notices = nil
			r.start()
			r.read(tc.next, tc.nextReset)
			r.want(t, "after the restart", "normal")
			r.read(tc.next, tc.nextReset)
			r.want(t, "the reading after that")
		})
	}
}

// The tray draws the saved usage cache before its first poll, and that cache can
// be from last night.
func TestAnOldReadingWarnsAboutNothing(t *testing.T) {
	r := newThresholdRun(t)
	reset := time.Now().Add(72 * time.Hour)
	r.readAt(time.Now().Add(-10*time.Hour), 85, reset)
	r.want(t, "a reading ten hours old")
	r.read(85, reset)
	r.want(t, "the first current reading", "normal")
}

// A percentage can fall and rise within one period: some windows are rolling,
// and a service can answer 0% between correct answers.
func TestFallAndRiseWithinAPeriodWarnsOnce(t *testing.T) {
	for _, used := range [][]float64{{81, 79, 81}, {85, 0, 85}} {
		r := newThresholdRun(t)
		reset := time.Now().Add(72 * time.Hour)
		for _, value := range used {
			r.read(value, reset)
		}
		r.want(t, "one period", "normal")
		r.start()
		r.read(used[1], reset)
		r.read(used[2], reset)
		r.want(t, "the same period after a restart")
		r.read(96, reset)
		r.read(81, reset)
		r.read(96, reset)
		r.want(t, "the higher level", "critical")
		r.read(85, reset.Add(7*24*time.Hour))
		r.want(t, "the next period", "normal")
	}
}

// A rolling window's reset moves on with every reading and never passes, so
// what was warned about is held for one period only, not for good.
func TestRollingWindowWarnsAgainAPeriodLater(t *testing.T) {
	r := newThresholdRun(t)
	first := time.Now().Add(time.Hour)
	r.read(85, first)
	r.want(t, "first crossing", "normal")

	// An hour and more later, without a wait: the period the warning came in
	// has ended, while the latest reset seen is still ahead.
	s.mu.Lock()
	key := iconTarget{Provider: "openai", Window: "7d"}
	sample := s.thresholdUtilization[key]
	sample.HeldUntil = time.Now().Add(-time.Minute)
	sample.ResetsAt = time.Now().Add(55 * time.Minute)
	s.thresholdUtilization[key] = sample
	s.mu.Unlock()

	r.read(60, time.Now().Add(time.Hour))
	r.want(t, "usage falls")
	r.read(85, time.Now().Add(time.Hour))
	r.want(t, "usage rises again", "normal")
}

// A service can give a quota back in the middle of a period and leave the reset
// time as it was. Two readings in a row say so; one low reading does not.
func TestQuotaGivenBackInAPeriodWarnsAgain(t *testing.T) {
	r := newThresholdRun(t)
	reset := time.Now().Add(72 * time.Hour)
	at := time.Now().Add(-time.Minute)
	read := func(used float64) {
		at = at.Add(time.Second)
		r.readAt(at, used, reset)
	}
	read(100)
	r.want(t, "first use", "critical")
	read(0)
	read(2)
	read(85)
	r.want(t, "after the quota came back", "normal")
	read(97)
	read(100)
	r.want(t, "used up again", "critical")

	// One low reading, drawn twice, is still one reading.
	read(0)
	r.readAt(at, 0, reset)
	read(100)
	r.want(t, "one stray 0%")

	// The tray is restarted between the two readings. It first draws the saved
	// cache, which holds the reading it has already counted.
	read(0)
	r.start()
	r.readAt(at, 0, reset)
	read(3)
	read(85)
	r.want(t, "given back across a restart", "normal")

	// The second reading comes late, when use has already climbed.
	read(100)
	r.notices = nil
	read(0)
	r.start()
	read(85)
	r.want(t, "a second reading that had climbed", "normal")
}

// Two accounts can reset at nearly the same moment: everybody's does on the
// first of the month with some services.
func TestAnotherAccountWarnsForItself(t *testing.T) {
	r := newThresholdRun(t)
	reset := time.Now().Add(72 * time.Hour)
	read := func(account string, used float64, resetsAt time.Time) {
		checkThresholds(map[string]*provider.UsageData{"openai": {
			Provider: "openai", FetchedAt: time.Now(), AccountKey: account,
			Windows: []provider.UsageWindow{{Name: "7d", Utilization: used, ResetsAt: resetsAt}},
		}}, nil)
	}

	// The record of a tray that did not keep the account says nothing about it.
	read("", 96, reset)
	r.notices = nil
	r.start()
	read("a", 96, reset)
	r.want(t, "the first account named after an update")

	read("b", 96, reset.Add(10*time.Minute))
	r.want(t, "another account", "critical")
	read("b", 96, reset.Add(10*time.Minute))
	read("", 96, reset.Add(10*time.Minute))
	r.want(t, "the same account, and a saved reading that names none")

	r.start()
	read("b", 96, reset.Add(10*time.Minute))
	r.want(t, "the same account after a restart")
	read("a", 85, reset)
	r.want(t, "back to the first account", "normal")

	thresholdSaves.wait(time.Minute)
	saved, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), `"a"`) {
		t.Fatalf("the account key itself was saved: %s", saved)
	}
}

// A refresh names the account each reading came from, so the warnings can tell
// one account from the next.
func TestRefreshWarnsForTheAccountNowSignedIn(t *testing.T) {
	notices := newThresholdRun(t)
	var account atomic.Value
	var during atomic.Value // the account the source turns into while it is read
	account.Store("a")
	during.Store("")
	var fetches atomic.Int32
	reset := time.Now().Add(72 * time.Hour)
	r := newResetPollFixture(t, newFakeClock(time.Now()), nil, resetPollStub{
		name: "copilot", fetches: &fetches,
		account: func() string { return account.Load().(string) },
		usage: func() (*provider.UsageData, error) {
			if next := during.Load().(string); next != "" {
				account.Store(next)
			}
			return &provider.UsageData{Provider: "copilot", FetchedAt: time.Now(),
				Windows: []provider.UsageWindow{{Name: "monthly", Utilization: 96, ResetsAt: reset}}}, nil
		},
	})
	r.render = func(results map[string]*provider.UsageData, _ map[string]*status.ProviderStatus) {
		checkThresholds(results, nil)
	}

	r.refresh(true)
	notices.want(t, "the first account", "critical")
	account.Store("b")
	r.refresh(true)
	notices.want(t, "the second account", "critical")

	during.Store("c")
	r.refresh(true)
	notices.want(t, "a reading taken while the account changed")
	r.refresh(true)
	notices.want(t, "the first whole reading of the third account", "critical")
}

// Warnings are checked while the menu is being drawn, so writing the record
// must not hold that up, and the newest record must still be the one kept.
func TestSlowCacheFolderDoesNotStallTheMenu(t *testing.T) {
	r := newThresholdRun(t)
	release := make(chan struct{})
	write := writeThresholds
	writeThresholds = func(path string, samples map[iconTarget]thresholdSample, now time.Time) error {
		<-release
		return write(path, samples, now)
	}
	t.Cleanup(func() {
		thresholdSaves.wait(time.Minute)
		writeThresholds = write
	})

	reset := time.Now().Add(72 * time.Hour)
	drawn := make(chan struct{})
	go func() {
		defer close(drawn)
		r.read(85, reset)
		r.read(96, reset)
	}()
	select {
	case <-drawn:
	case <-time.After(10 * time.Second):
		t.Error("the warning check waited for the cache folder")
	}
	close(release)
	<-drawn
	r.want(t, "while the folder was slow", "normal", "critical")

	r.start()
	r.read(96, reset)
	r.want(t, "after a restart, from the newest record")
}

func TestQuotaGivenBackAndAlreadyNearCritical(t *testing.T) {
	r := newThresholdRun(t)
	reset := time.Now().Add(72 * time.Hour)
	at := time.Now().Add(-time.Minute)
	for _, pct := range []float64{100, 0, 92, 97} {
		at = at.Add(time.Second)
		r.readAt(at, pct, reset)
		switch pct {
		case 100:
			r.want(t, "initial critical", "critical")
		case 0:
			r.want(t, "single low reading")
		case 92:
			r.want(t, "quota returned and already used", "normal")
		case 97:
			r.want(t, "critical again", "critical")
		}
	}
}
