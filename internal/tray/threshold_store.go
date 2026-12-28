//go:build tray

package tray

import (
	"encoding/json"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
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

var thresholdSaves recordSaver

// recordSaver writes a record off the caller's goroutine, one write at a time,
// skipping any that a newer one replaced while it waited.
type recordSaver struct {
	mu      sync.Mutex
	pending func() error
	idle    chan struct{} // closed when the writer ends; nil when none runs
}

func (r *recordSaver) save(write func() error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = write
	if r.idle == nil {
		r.idle = make(chan struct{})
		go r.run()
	}
}

func (r *recordSaver) run() {
	for {
		r.mu.Lock()
		write := r.pending
		r.pending = nil
		if write == nil {
			close(r.idle)
			r.idle = nil
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		if err := write(); err != nil {
			log.Printf("save usage warning record: %v", err)
		}
	}
}

// wait returns when everything handed to save has been written, or after limit.
func (r *recordSaver) wait(limit time.Duration) {
	r.mu.Lock()
	idle := r.idle
	r.mu.Unlock()
	if idle == nil {
		return
	}
	select {
	case <-idle:
	case <-time.After(limit):
	}
}

// writeThresholds is replaced by tests that need a slow cache folder.
var writeThresholds = saveThresholds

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
