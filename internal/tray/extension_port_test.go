//go:build tray

package tray

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"
)

type fakeListener struct{ net.Listener }

func TestExtensionPortIsTakenOnceItIsFree(t *testing.T) {
	tries := 0
	listen := func() (net.Listener, error) {
		if tries++; tries < 3 {
			return nil, errors.New("address already in use")
		}
		return fakeListener{}, nil
	}
	retry := make(chan time.Time, 2)
	retry <- time.Now()
	retry <- time.Now()
	var said []string
	_, ok := listenWhenFree(context.Background(), listen, retry,
		func() { said = append(said, "down") }, func() { said = append(said, "up") })
	if !ok || !slices.Equal(said, []string{"down", "up"}) {
		t.Fatalf("listening = %v after %d tries, menu told %v; want the port, told down then up", ok, tries, said)
	}
}

func TestExtensionPortRetryEndsWithTheTray(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	listen := func() (net.Listener, error) { return nil, errors.New("address already in use") }
	if _, ok := listenWhenFree(ctx, listen, make(chan time.Time), cancel, func() {}); ok {
		t.Fatal("a listener from a port that never opened")
	}
}
