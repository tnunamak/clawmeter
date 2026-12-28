//go:build tray

package tray

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/tnunamak/clawmeter/internal/filelock"
)

const (
	// trayLockName is the file in the cache folder that the running tray locks.
	trayLockName = "tray.lock"
	// trayLockWait covers a restart after an update: the new tray can start
	// while the old one is still ending.
	trayLockWait = 5 * time.Second
)

// takeTrayLock claims the one tray of this user, and reports false while another
// process holds it. The kernel frees the lock when its holder ends, however it
// ends. Where no lock can be taken, the tray runs.
func takeTrayLock(path string, wait time.Duration) (release func(), ok bool) {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		release, err = filelock.Acquire(path, wait)
	}
	switch {
	case errors.Is(err, filelock.ErrBusy):
		return nil, false
	case err != nil:
		log.Printf("cannot tell whether a tray is already running: %v", err)
		return func() {}, true
	}
	return release, true
}
