package history

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

// latest.json is a shortcut for Append: the last reading of each series, and
// how far each month file was read to find them. Without it every append reads
// the whole history. It holds nothing that the month files do not hold. When it
// is missing, damaged or does not fit them, Append reads everything once.
const (
	latestName    = "latest.json"
	latestVersion = 1
	latestEndSize = 4096
)

type latestState int

const (
	latestStale    latestState = iota // missing or behind: worth saving
	latestCurrent                     // covers every byte of the history
	latestUnusable                    // a reading lies in the future: do not save
)

type latestFile struct {
	Version int         `json:"version"`
	Files   []monthRead `json:"files"`
	Latest  []Reading   `json:"latest"`
}

type monthRead struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time_ns"`
	// End is a checksum of the last bytes before Size. It shows that a larger
	// file only grew, and was not trimmed and filled again in between.
	End string `json:"end"`
}

// loadLatest returns the remembered readings and the bytes of each month file
// that they cover, or nothing when any part does not fit. The caller holds the
// history lock.
func loadLatest(dir string, now time.Time) (map[string]Reading, map[string]int64, latestState) {
	none := func() (map[string]Reading, map[string]int64, latestState) {
		return make(map[string]Reading), nil, latestStale
	}
	data, err := os.ReadFile(filepath.Join(dir, latestName))
	if err != nil {
		return none()
	}
	var saved latestFile
	if json.Unmarshal(data, &saved) != nil || saved.Version != latestVersion {
		return none()
	}
	covered := make(map[string]int64, len(saved.Files))
	state := latestCurrent
	for _, month := range saved.Files {
		path := filepath.Join(dir, filepath.Base(month.Name))
		info, err := os.Stat(path)
		if err != nil || info.Size() < month.Size {
			return none()
		}
		if info.Size() == month.Size {
			if info.ModTime().UnixNano() != month.ModTime {
				return none()
			}
		} else {
			if end, err := endOf(path, month.Size); err != nil || end != month.End {
				return none()
			}
			state = latestStale
		}
		covered[month.Name] = month.Size
	}
	files, err := monthFiles(dir)
	if err != nil {
		return none()
	}
	if len(files) != len(covered) {
		state = latestStale
	}
	latest := make(map[string]Reading, len(saved.Latest))
	for _, reading := range saved.Latest {
		// The clock was set back: an older reading may be the right one now.
		if reading.RecordedAt.After(now) {
			return none()
		}
		latest[historyKey(reading)] = reading
	}
	return latest, covered, state
}

// saveLatest is best effort: the history is already written, and an old or
// missing shortcut costs the next append only time.
func saveLatest(dir string, latest map[string]Reading) {
	files, err := monthFiles(dir)
	if err != nil {
		return
	}
	saved := latestFile{Version: latestVersion}
	for _, path := range files {
		info, err := os.Stat(path)
		if err != nil {
			return
		}
		end, err := endOf(path, info.Size())
		if err != nil {
			return
		}
		saved.Files = append(saved.Files, monthRead{Name: filepath.Base(path), Size: info.Size(), ModTime: info.ModTime().UnixNano(), End: end})
	}
	for _, reading := range latest {
		saved.Latest = append(saved.Latest, reading)
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return
	}
	// The prefix lets the next append remove the file if we stop here.
	tmp, err := os.CreateTemp(dir, compactTempPrefix+"*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return
	}
	_ = os.Rename(tmp.Name(), filepath.Join(dir, latestName))
}

func endOf(path string, size int64) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	start := max(0, size-latestEndSize)
	sum := sha256.New()
	if _, err := io.Copy(sum, io.NewSectionReader(file, start, size-start)); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
