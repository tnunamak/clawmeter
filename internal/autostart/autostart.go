// Package autostart manages launch-at-login for the clawmeter tray on Linux
// (XDG .desktop), macOS (LaunchAgent), and Windows (registry Run key).
//
// Each platform-specific file (autostart_linux.go, autostart_darwin.go,
// autostart_windows.go) implements the same three primitives:
// install(bin string), uninstall(), isInstalled() bool. This file holds the
// public API and the bin-path resolution that's the same everywhere.
package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// IsSupported reports whether autostart is implemented for the current OS.
// Tray UI uses this to decide whether to expose the toggle at all.
func IsSupported() bool {
	return supported
}

// Install enables launch-at-login for the current executable.
func Install() error {
	if err := userError("--install", runtime.GOOS, os.Getuid()); err != nil {
		return err
	}
	bin, err := execPath()
	if err != nil {
		return err
	}
	return install(bin)
}

// A launch agent belongs to the desktop login, not root's home directory.
func userError(option, goos string, uid int) error {
	if uid == 0 && (goos == "darwin" || goos == "linux") {
		message := "run clawmeter tray " + option + " as the logged-in desktop user, without sudo"
		if option == "--uninstall" {
			message = "no login entry was found for root; " + message
		}
		return errors.New(message)
	}
	return nil
}

// IsInstalled reports whether the autostart entry currently exists.
func IsInstalled() bool {
	return isInstalled()
}

// Uninstall removes the autostart entry. An older version could write one for
// root, so root is only sent away when there is nothing of its own to remove.
func Uninstall() error {
	if !isInstalled() {
		if err := userError("--uninstall", runtime.GOOS, os.Getuid()); err != nil {
			return err
		}
	}
	return uninstall()
}

func execPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		// On Windows, EvalSymlinks can fail for paths that contain no
		// symlinks at all (older bug in stdlib); fall back to the raw
		// exe path, which is already an absolute path on every OS that
		// os.Executable() supports.
		return exe, nil
	}
	return resolved, nil
}

// startNow runs start, which starts the entry in the desktop session. Without a
// session, as over SSH with nobody logged in, there is nothing to start: the
// file alone takes effect at the next login, so that is no failure.
func startNow(start, session func() error) error {
	err := start()
	if err != nil && session() != nil {
		return nil
	}
	return err
}

// writeAndLoad writes an autostart file, then runs load, which hands it to the
// system. If load fails the file is put back as it was: IsInstalled goes by the
// file, so one the system would not take must not be left behind.
func writeAndLoad(path string, content []byte, load func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	earlier, readErr := os.ReadFile(path)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return err
	}
	err := load()
	if err == nil {
		return nil
	}
	if readErr == nil {
		return errors.Join(err, os.WriteFile(path, earlier, 0o644))
	}
	return errors.Join(err, os.Remove(path))
}
