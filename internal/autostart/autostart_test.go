package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestIsSupportedOnSupportedPlatforms(t *testing.T) {
	// All three first-class platforms (linux, darwin, windows) must report
	// supported=true. Other platforms (freebsd, openbsd, etc.) fall through
	// to the build-tagged "other" file where supported=false.
	if !IsSupported() {
		t.Fatalf("autostart should be supported on this platform")
	}
}

// "Launch at login" shows ticked while the file exists, so a file the system
// would not take must not stay.
func TestAFailedSwitchOnLeavesNothingTicked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agents", "tray.plist")
	refused := errors.New("refused")

	if err := writeAndLoad(path, []byte("new"), func() error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("error = %v, want the system's", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("switching on failed and the file is still there (%v)", err)
	}

	// An entry that was there before a failed second attempt stays as it was.
	if err := writeAndLoad(path, []byte("old"), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := writeAndLoad(path, []byte("new"), func() error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("error = %v, want the system's", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Fatalf("earlier entry = %q, %v; want it unchanged", got, err)
	}
}

// Setting up a Mac over SSH, with nobody logged in, must keep the entry for the
// next login.
func TestSwitchOnWithoutADesktopSessionKeepsTheEntry(t *testing.T) {
	refused, none := errors.New("refused"), errors.New("no session")
	fail := func(err error) func() error { return func() error { return err } }
	for _, c := range []struct {
		name           string
		start, session error
		kept           bool
	}{
		{"started", nil, nil, true},
		{"no session", refused, none, true},
		{"refused in a session", refused, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tray.plist")
			err := writeAndLoad(path, []byte("new"), func() error { return startNow(fail(c.start), fail(c.session)) })
			_, statErr := os.Stat(path)
			if kept := statErr == nil; kept != c.kept || (err == nil) != c.kept {
				t.Fatalf("kept = %v, error = %v; want kept = %v", kept, err, c.kept)
			}
		})
	}
}
