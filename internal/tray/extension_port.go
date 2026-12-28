//go:build tray

package tray

import (
	"context"
	"log"
	"net"
	"time"
)

// extensionRetryInterval is how often a taken extension port is tried again.
const extensionRetryInterval = time.Minute

// listenWhenFree opens the extension's port, trying again on each tick while
// another program, or a second tray, holds it. down and up tell the menu when
// that wait starts and ends. It gives up when ctx ends.
func listenWhenFree(ctx context.Context, listen func() (net.Listener, error), retry <-chan time.Time, down, up func()) (net.Listener, bool) {
	listener, err := listen()
	if err != nil {
		log.Printf("claude extension listener, trying again every %s: %v", extensionRetryInterval, err)
		down()
		for err != nil {
			select {
			case <-ctx.Done():
				return nil, false
			case <-retry:
				listener, err = listen()
			}
		}
		log.Print("claude extension listener started")
		up()
	}
	return listener, true
}
