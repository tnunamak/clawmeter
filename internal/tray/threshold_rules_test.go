//go:build tray

package tray

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

// Rule table (warning=80, critical=95). A jump crossing both announces the
// critical level once; it subsumes the lower warning, as the tray always did.
//   level    before  now  account       age      reset        returned  notice
//   warning    70    85   same          fresh    same         no        normal
//   critical   85    97   same          fresh    same         no        critical
//   critical   97    99   same          fresh    same         no        none
//   critical  100     0   same          fresh    same         candidate none
//   warning     0    85   same          fresh    same         confirmed normal
//   critical   85    97   same          fresh    same         confirmed critical
//   critical   97     0   same          fresh    same         candidate none
//   critical    0    96   same          fresh    same         unproved  none
//   critical   97    97   new known     fresh    same         no        critical
//   critical   97    97   unspecified   fresh    same         no        none
//   critical   70   100   same          stale    same         no        none
//   critical  100   100   same          fresh    new period   no        critical
//   critical   70   100   same          fresh    expired      no        none

func ruleReading(at, reset time.Time, used float64, account string, stale bool) *provider.UsageData {
	return &provider.UsageData{Provider: "openai", FetchedAt: at, AccountKey: account, Stale: stale,
		Windows: []provider.UsageWindow{{Name: "7d", Utilization: used, ResetsAt: reset}}}
}

// A provider that answers 0 by mistake is followed at once by the true value,
// which may be a little lower than before in a rolling window. That is no
// returned quota, however often it happens: nobody uses 90 percent in one check.
func TestStrayZeroNeverWarnsAgain(t *testing.T) {
	r := newThresholdRun(t)
	reset := time.Now().Add(72 * time.Hour)
	at := time.Now().Add(-time.Minute)
	for i, row := range []struct {
		used float64
		want []string
	}{
		{97, []string{"critical"}}, {0, nil}, {96, nil}, {0, nil}, {97, nil}, {0, nil}, {94, nil}, {0, nil}, {98, nil},
		// Really given back: a reading well under the high confirms it.
		{0, nil}, {40, nil}, {85, []string{"normal"}}, {97, []string{"critical"}},
	} {
		at = at.Add(time.Second)
		checkThresholds(map[string]*provider.UsageData{"openai": ruleReading(at, reset, row.used, "fixture-a", false)}, nil)
		r.want(t, fmt.Sprintf("step %d, used %.0f", i, row.used), row.want...)
	}
}

func TestUnknownCacheDoesNotProveAnAccountSwitch(t *testing.T) {
	r := newThresholdRun(t)
	reset := time.Now().Add(72 * time.Hour)
	at := time.Now().Add(-time.Minute)
	read := func(d *provider.UsageData) { checkThresholds(map[string]*provider.UsageData{"openai": d}, nil) }
	read(ruleReading(at, reset, 97, "fixture-a", false))
	r.want(t, "first account", "critical")
	// The shared serialized cache deliberately has no account key. Don't
	// manufacture one for a reading from another process.
	raw, err := json.Marshal(ruleReading(at.Add(time.Second), reset, 97, "fixture-b", false))
	if err != nil {
		t.Fatal(err)
	}
	var cached provider.UsageData
	if err = json.Unmarshal(raw, &cached); err != nil {
		t.Fatal(err)
	}
	if cached.AccountKey != "" {
		t.Fatal("cache unexpectedly attributes the reading")
	}
	read(&cached)
	r.want(t, "anonymous cached high does not prove account switch")
	read(ruleReading(at.Add(2*time.Second), reset, 97, "fixture-b", false))
	r.want(t, "first identified new account reading", "critical")
}

func TestSeededWarningWeeks(t *testing.T) {
	r := newThresholdRun(t)
	// No persistence is needed for this many invented samples.
	s.mu.Lock()
	s.thresholdPath = ""
	s.mu.Unlock()
	rng := rand.New(rand.NewSource(1228))
	at := time.Now().Add(-5 * time.Minute)
	now := time.Now()
	rows := 0
	read := func(week int, reset time.Time, percent float64, acct string, stale bool, want ...string) {
		at = at.Add(time.Millisecond)
		checkThresholds(map[string]*provider.UsageData{"openai": ruleReading(at, reset, percent, acct, stale)}, nil)
		r.want(t, fmt.Sprintf("week %d row %d percent %.0f account %s stale=%v", week, rows, percent, acct, stale), want...)
		rows++
	}
	// Independent scenario oracle: for each week the first 80 crossing,
	// first 95 crossing and the two crossings after confirmed full return
	// are the only notices. Random values remain inside each phase.
	for week := 0; week < 12; week++ {
		reset := now.Add(time.Duration(week+1) * 7 * 24 * time.Hour)
		acct := fmt.Sprintf("fictional-%d", week%2)
		read(week, reset, 0, acct, false)
		for i := 0; i < 7; i++ {
			read(week, reset, float64(rng.Intn(70)), acct, false)
		}
		read(week, reset, 100, acct, true)
		read(week, reset, float64(80+rng.Intn(10)), acct, false, "normal")
		for i := 0; i < 7; i++ {
			read(week, reset, float64(80+rng.Intn(14)), acct, false)
		}
		read(week, reset, float64(95+rng.Intn(6)), acct, false, "critical")
		read(week, reset, 100, acct, false)
		for i := 0; i < 4; i++ {
			read(week, reset, float64(95+rng.Intn(6)), acct, false)
		}
		read(week, reset, 0, acct, false)
		read(week, reset, float64(80+rng.Intn(6)), acct, false, "normal")
		read(week, reset, 97, acct, false, "critical")
		read(week, reset, 100, acct, false)
		read(week, reset, 100, "", false)
		read(week, now.Add(-time.Minute), 100, acct, false)
	}
	if rows < 300 {
		t.Fatalf("only %d rows", rows)
	}
}
