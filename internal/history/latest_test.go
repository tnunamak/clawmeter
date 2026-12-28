package history

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

func appendAt(t *testing.T, dir string, used float64, at time.Time) {
	t.Helper()
	if err := Append(dir, map[string]*provider.UsageData{"claude:work": dataAt(used, at)}, at); err != nil {
		t.Fatal(err)
	}
}

// An unreadable old line stops an append that reads the history. An append
// that passes was not slowed down by it.
func TestAppendDoesNotReadTheHistoryAgain(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	november := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	for i := range 40 {
		appendAt(t, dir, float64(i), november.Add(time.Duration(i)*time.Minute))
	}
	for i := range 40 {
		appendAt(t, dir, float64(i), at.Add(time.Duration(i)*time.Minute))
	}
	for _, name := range []string{"usage-2026-11.jsonl", "usage-2026-12.jsonl"} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data[0] = '#'
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	later := at.Add(41 * time.Minute)
	appendAt(t, dir, 50, later)
	appendAt(t, dir, 51, later.Add(time.Minute))

	// The same damage is still found as soon as everything has to be read.
	if err := os.Remove(filepath.Join(dir, latestName)); err != nil {
		t.Fatal(err)
	}
	later = later.Add(2 * time.Minute)
	if err := Append(dir, map[string]*provider.UsageData{"claude:work": dataAt(52, later)}, later); err == nil {
		t.Fatal("append accepted a damaged history without the shortcut")
	}
}

// The same readings end in the same history files with the shortcut and
// without it, whatever happens to the folder in between.
func TestShortcutNeverChangesTheHistory(t *testing.T) {
	oldCap := maxHistoryBytes
	t.Cleanup(func() { maxHistoryBytes = oldCap })
	for seed := range int64(4) {
		maxHistoryBytes = []int64{6000, 1500, 1 << 20}[seed%3]
		random := rand.New(rand.NewSource(seed))
		with, without := t.TempDir(), t.TempDir()
		now := time.Date(2026, 9, 28, 0, 0, 0, 0, time.UTC)
		both := func(change func(dir string)) { change(with); change(without) }
		current := func(dir string) string {
			files, err := monthFiles(dir)
			if err != nil || len(files) == 0 {
				return filepath.Join(dir, "usage-2026-09.jsonl")
			}
			return files[len(files)-1]
		}
		add := func(path, text string) {
			file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := file.WriteString(text); err != nil {
				t.Fatal(err)
			}
		}
		for step := range 80 {
			now = now.Add(time.Duration(random.Intn(90)) * time.Minute)
			what := "append"
			switch random.Intn(16) {
			case 0:
				what = "clock set back"
				now = now.Add(-time.Duration(random.Intn(50)) * time.Hour)
			case 1:
				what = "unfinished line"
				both(func(dir string) { add(current(dir), `{"schema_version":1,"read`) })
			case 2:
				what = "another program wrote"
				line := fmt.Sprintf(`{"schema_version":1,"reading_time":%[1]q,"recorded_at":%[1]q,"provider":"claude","account":"Work","source":"s0","window":"5h","window_minutes":300,"used_percent":%[2]d,"resets_at":%[3]q,"age_seconds":0}`,
					now.Format(time.RFC3339Nano), random.Intn(4), now.Add(time.Hour).Format(time.RFC3339Nano))
				end := []string{"\n", ""}[random.Intn(2)]
				both(func(dir string) { add(current(dir), line+end) })
			case 3:
				what = "another program trimmed and filled"
				both(func(dir string) {
					path := current(dir)
					data, err := os.ReadFile(path)
					if err != nil {
						return
					}
					if cut := bytes.IndexByte(data, '\n'); cut >= 0 && bytes.HasSuffix(data, []byte("\n")) {
						rest := data[cut+1:]
						if err := os.WriteFile(path, append(rest, data...), 0600); err != nil {
							t.Fatal(err)
						}
					}
				})
			case 4:
				what = "damaged shortcut"
				if err := os.WriteFile(filepath.Join(with, latestName), []byte(`{"version":1,"files":[`), 0600); err != nil {
					t.Fatal(err)
				}
			case 5:
				what = "lost shortcut"
				_ = os.Remove(filepath.Join(with, latestName))
			case 6:
				what = "next month"
				now = now.Add(20 * 24 * time.Hour)
			}
			results := map[string]*provider.UsageData{}
			source := fmt.Sprintf("s%d", random.Intn(2))
			data := dataAt(float64(random.Intn(4)), now.Add(-time.Duration(random.Intn(3))*time.Minute))
			data.SourceID = source
			data.Windows[0].Name = "5h"
			data.Windows[0].Length = 5 * time.Hour
			data.Windows[0].ResetsAt = now.Truncate(5 * time.Hour).Add(5 * time.Hour)
			data.Windows[0].ObservationSource = []string{"", "api", "statusline"}[random.Intn(3)]
			results["claude:"+source] = data
			_ = os.Remove(filepath.Join(without, latestName))
			errWith, errWithout := Append(with, results, now), Append(without, results, now)
			if (errWith == nil) != (errWithout == nil) {
				t.Fatalf("seed %d step %d (%s): errors differ: %v / %v", seed, step, what, errWith, errWithout)
			}
			if a, b := historyBytes(t, with), historyBytes(t, without); a != b {
				t.Fatalf("seed %d step %d (%s): histories differ\nwith:\n%s\nwithout:\n%s", seed, step, what, a, b)
			}
		}
	}
}

// A reading that the size limit removed is forgotten, also by the shortcut:
// the next equal reading is written again.
func TestShortcutForgetsWhatTheLimitRemoved(t *testing.T) {
	oldCap := maxHistoryBytes
	maxHistoryBytes = 1000
	t.Cleanup(func() { maxHistoryBytes = oldCap })
	dir := t.TempDir()
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	first := dataAt(70, at)
	appendAt(t, dir, 70, at)
	for i := range 8 {
		now := at.Add(time.Duration(i+1) * time.Minute)
		other := dataAt(float64(i), now)
		other.SourceID = "other"
		if err := Append(dir, map[string]*provider.UsageData{"claude:other": other}, now); err != nil {
			t.Fatal(err)
		}
	}
	now := at.Add(10 * time.Minute)
	first.FetchedAt = now
	if err := Append(dir, map[string]*provider.UsageData{"claude:work": first}, now); err != nil {
		t.Fatal(err)
	}
	readings, err := Read(dir, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if last := readings[len(readings)-1]; last.Source != "work" || last.UsedPercent != 70 {
		t.Fatalf("last reading = %#v; want the 70 %% of work again", last)
	}
}

// A line from a computer clock that ran ahead counts once its time has come.
func TestShortcutDoesNotSkipALineFromTheFuture(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	ahead := at.Add(2 * time.Hour)
	appendAt(t, dir, 30, ahead)
	appendAt(t, dir, 20, at)
	again := dataAt(30, ahead)
	now := ahead.Add(10 * time.Minute)
	again.FetchedAt = now
	if err := Append(dir, map[string]*provider.UsageData{"claude:work": again}, now); err != nil {
		t.Fatal(err)
	}
	if got := countLines(t, dir); got != 2 {
		t.Fatalf("history lines = %d, want 2: the line at 12:00 already holds this reading", got)
	}
}

func historyBytes(t *testing.T, dir string) string {
	t.Helper()
	files, err := monthFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var all bytes.Buffer
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&all, "== %s\n%s", filepath.Base(path), data)
	}
	return all.String()
}

func TestShortcutIsPrivate(t *testing.T) {
	dir := t.TempDir()
	appendAt(t, dir, 20, time.Now())
	info, err := os.Stat(filepath.Join(dir, latestName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("shortcut permissions = %o, want 600", info.Mode().Perm())
	}
}
