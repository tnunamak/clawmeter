package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
)

// OpenCode does not publish how long the monthly window is, so clawmeter
// measures it: it keeps the distinct monthly reset instants the provider has
// reported, and the gap between the last two is the window length.
//
// The store is a small JSON file beside the usage cache, not the usage history.
// The history is a bounded, compacted stream of readings that is scanned whole
// and whose write failures are ignored; this needs only a few instants, read on
// every fetch. Fetches are serialized machine-wide by the fetch marker (cache.TakeFetchMarker,
// taken around every fetch in internal/cli/usage_cache.go; when no marker can be taken, nothing
// coordinates that fetch and a race can lose one instant, which the next rollover
// records again),
// and the file is replaced by rename, so a reader never sees a torn write.
const (
	resetsFileName = "opencode-monthly-resets.json"
	maxResets      = 4
	// A reset must be later than the latest stored one by at least this to be a
	// new instant; closer, or earlier, it is a repeat, jitter, or noise.
	resetJitter = time.Minute
	// Only a gap in this range is believed as a billing period. Anything else
	// (a plan change, a moved billing date) keeps the assumed month.
	minMeasuredGap = 25 * 24 * time.Hour
	maxMeasuredGap = 35 * 24 * time.Hour
)

type resetsState struct {
	Instants []time.Time `json:"instants"` // ascending
}

func (p *Provider) resetsPath() (string, error) {
	if p.resetsFile != "" {
		return p.resetsFile, nil
	}
	return cache.Path(resetsFileName)
}

// monthlyLength records reset and returns the monthly window's length and
// whether it is an assumption. It is best effort: a store that cannot be read or
// written leaves the assumed month, and never fails the fetch.
func (p *Provider) monthlyLength(reset time.Time) (length time.Duration, assumed bool) {
	var st resetsState
	path, err := p.resetsPath()
	if err == nil {
		if raw, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(raw, &st) // a corrupt file is the same as no file
		}
	}
	if st.record(reset) && err == nil {
		saveResets(path, st)
	}
	// The measured gap describes the window that ends at the latest stored
	// instant. A reset that is not that instant (an earlier one: the billing date
	// moved) is a window of unknown length, so it keeps the assumed month.
	if gap, ok := st.measuredGap(); ok && st.endsAt(reset) {
		return gap, false
	}
	return monthLength(reset), true
}

// record adds reset as a new latest instant and reports whether it changed the
// state. A repeat or jitter of the latest, and any earlier instant, add nothing.
func (s *resetsState) record(reset time.Time) bool {
	reset = reset.UTC()
	if n := len(s.Instants); n > 0 && reset.Sub(s.Instants[n-1]) < resetJitter {
		return false
	}
	s.Instants = append(s.Instants, reset)
	if len(s.Instants) > maxResets {
		s.Instants = slices.Clone(s.Instants[len(s.Instants)-maxResets:])
	}
	return true
}

// endsAt reports whether reset is the latest stored instant, within jitter.
func (s resetsState) endsAt(reset time.Time) bool {
	n := len(s.Instants)
	return n > 0 && reset.UTC().Sub(s.Instants[n-1]).Abs() < resetJitter
}

// measuredGap is the gap between the last two instants, if it is a believable
// billing period.
func (s resetsState) measuredGap() (time.Duration, bool) {
	n := len(s.Instants)
	if n < 2 {
		return 0, false
	}
	gap := s.Instants[n-1].Sub(s.Instants[n-2])
	return gap, gap >= minMeasuredGap && gap <= maxMeasuredGap
}

func saveResets(path string, st resetsState) {
	raw, err := json.Marshal(st)
	if err != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".opencode-resets-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return
	}
	if tmp.Chmod(0o600) != nil || tmp.Close() != nil {
		return
	}
	_ = os.Rename(tmp.Name(), path)
}
