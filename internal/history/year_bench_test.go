package history

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const yearFixtureRows = 365 * 12 * 20

// yearFixture writes invented v1 readings at two-hour intervals, including
// twenty source series. Fixture setup is outside each measured operation.
func yearFixture(b *testing.B, full bool) (string, time.Time, int64, map[string]Reading) {
	b.Helper()
	dir := b.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	last := make(map[string]Reading)
	var total int64
	if !full {
		return dir, now, total, last
	}
	var f *os.File
	var enc *json.Encoder
	var month string
	closeMonth := func() {
		if f == nil {
			return
		}
		info, err := f.Stat()
		if err != nil {
			b.Fatal(err)
		}
		total += info.Size()
		if err := f.Close(); err != nil {
			b.Fatal(err)
		}
		f = nil
	}
	for at := now.AddDate(-1, 0, 0); at.Before(now); at = at.Add(2 * time.Hour) {
		m := at.Format("2006-01")
		if m != month {
			closeMonth()
			var err error
			f, err = os.Create(filepath.Join(dir, "usage-"+m+".jsonl"))
			if err != nil {
				b.Fatal(err)
			}
			enc = json.NewEncoder(f)
			month = m
		}
		for i := 0; i < 20; i++ {
			name := fmt.Sprintf("fixture-%02d", i)
			r := Reading{
				SchemaVersion: SchemaVersion, ReadingTime: at, RecordedAt: at,
				Provider: fmt.Sprintf("fixture-family-%d", i%2), Account: name, Source: name,
				Window: "7d", WindowMinutes: 7 * 24 * 60,
				UsedPercent: float64((at.YearDay() + i) % 100), ResetsAt: at.Add(4 * 24 * time.Hour),
			}
			if err := enc.Encode(r); err != nil {
				b.Fatal(err)
			}
			last[historyKey(r)] = r
		}
	}
	closeMonth()
	return dir, now, total, last
}

// BenchmarkYearHistory measures the actual Read path and the CLI's JSONL
// emission, without provider discovery, credentials, or live polling.
// input-B/op is the logical month-file payload, not physical disk I/O.
// B/op and allocs/op measure Go allocations, not peak process RSS.
func BenchmarkYearHistory(b *testing.B) {
	for _, full := range []bool{false, true} {
		b.Run(map[bool]string{false: "Empty", true: "Year"}[full], func(b *testing.B) {
			dir, now, inputBytes, _ := yearFixture(b, full)
			for _, tc := range []struct {
				name   string
				since  time.Time
				family string
				want   int
			}{
				{"All", time.Time{}, "", yearFixtureRows},
				{"Recent7d", now.Add(-7 * 24 * time.Hour), "", 7 * 12 * 20},
				{"Family", time.Time{}, "fixture-family-0", yearFixtureRows / 2},
				{"RecentFamily", now.Add(-7 * 24 * time.Hour), "fixture-family-0", 7 * 12 * 10},
			} {
				b.Run(tc.name, func(b *testing.B) {
					want := tc.want
					if !full {
						want = 0
					}
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						readings, err := Read(dir, tc.since, tc.family)
						if err != nil || len(readings) != want {
							b.Fatalf("Read: got %d rows, want %d, err %v", len(readings), want, err)
						}
						enc := json.NewEncoder(io.Discard)
						enc.SetEscapeHTML(false)
						for _, r := range readings {
							if err := enc.Encode(r); err != nil {
								b.Fatal(err)
							}
						}
					}
					b.ReportMetric(float64(inputBytes), "input-B/op")
					b.ReportMetric(float64(want), "rows-out/op")
				})
			}
		})
	}
}

// BenchmarkYearLatestScan isolates anchor loading in the append path. It
// does not append, trim, simulate faults, or run a poll. This differentiates
// cold historical scanning from the existing latest.json shortcut.
func BenchmarkYearLatestScan(b *testing.B) {
	for _, full := range []bool{false, true} {
		for _, warm := range []bool{false, true} {
			name := map[bool]string{false: "Empty", true: "Year"}[full] + "/" +
				map[bool]string{false: "Cold", true: "Warm"}[warm]
			b.Run(name, func(b *testing.B) {
				dir, now, inputBytes, last := yearFixture(b, full)
				if warm {
					saved := latestFile{Version: latestVersion}
					files, err := monthFiles(dir)
					if err != nil {
						b.Fatal(err)
					}
					for _, path := range files {
						info, err := os.Stat(path)
						if err != nil {
							b.Fatal(err)
						}
						end, err := endOf(path, info.Size())
						if err != nil {
							b.Fatal(err)
						}
						saved.Files = append(saved.Files, monthRead{
							Name: filepath.Base(path), Size: info.Size(),
							ModTime: info.ModTime().UnixNano(), End: end,
						})
					}
					for _, reading := range last {
						saved.Latest = append(saved.Latest, reading)
					}
					data, err := json.Marshal(saved)
					if err != nil {
						b.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, latestName), data, 0600); err != nil {
						b.Fatal(err)
					}
					inputBytes = int64(len(data))
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					got, tails, state, err := latestByKey(dir, now)
					if err != nil || len(tails) != 0 || len(got) != len(last) ||
						(warm && state != latestCurrent) {
						b.Fatalf("latestByKey: rows=%d tails=%d state=%v err=%v", len(got), len(tails), state, err)
					}
					for key, want := range last {
						if got[key] != want {
							b.Fatalf("latest reading differs for invented series %s", key)
						}
					}
				}
				b.ReportMetric(float64(inputBytes), "input-B/op")
			})
		}
	}
}
