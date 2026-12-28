//go:build tray

package tray

import (
	"encoding/json"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
)

// thresholdFile keeps, beside the run-out record, the sample each window's
// warnings were last checked against, so a tray start does not warn again.
const thresholdFile = "thresholds.json"

type savedThreshold struct {
	iconTarget
	thresholdSample
}

type thresholdLog struct {
	Windows []savedThreshold `json:"windows"`
}

// restoreThresholds takes over the samples saved at path. A missing or
// unreadable file starts with none, so a crossing can at worst warn once more.
func restoreThresholds(path string) {
	var saved thresholdLog
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if err := json.Unmarshal(data, &saved); err != nil {
				log.Printf("ignore usage warning record %s: %v", path, err)
				saved = thresholdLog{}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.thresholdPath = path
	s.thresholdUtilization = make(map[iconTarget]thresholdSample, len(saved.Windows))
	for _, w := range saved.Windows {
		s.thresholdUtilization[w.iconTarget] = w.thresholdSample
	}
}

// saveThresholds writes the samples, leaving out periods that ended more than
// exhaustionRetention ago.
func saveThresholds(path string, samples map[iconTarget]thresholdSample, now time.Time) error {
	saved := thresholdLog{Windows: make([]savedThreshold, 0, len(samples))}
	for target, sample := range samples {
		if now.Sub(sample.ResetsAt) <= exhaustionRetention {
			saved.Windows = append(saved.Windows, savedThreshold{target, sample})
		}
	}
	slices.SortFunc(saved.Windows, func(a, b savedThreshold) int {
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}
		return strings.Compare(a.Window, b.Window)
	})
	return writeCacheJSON(path, ".thresholds-*", saved)
}

// thresholdPath is where the samples are saved, or empty when there is no cache
// directory.
func thresholdPath() string {
	path, err := cache.Path(thresholdFile)
	if err != nil {
		log.Printf("usage warning record is not saved: %v", err)
		return ""
	}
	return path
}
