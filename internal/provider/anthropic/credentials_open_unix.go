//go:build !windows

package anthropic

import (
	"os"

	"golang.org/x/sys/unix"
)

func openCredentialsFile(path string) (*os.File, error) {
	// A path replacement between stat and open must not stall before fstat.
	return os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
}
