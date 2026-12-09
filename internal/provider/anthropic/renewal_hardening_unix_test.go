//go:build !windows

package anthropic

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
	"golang.org/x/sys/unix"
)

// A wrapper shim (npm's claude.cmd on Windows, volta-style shims on Unix) runs
// the real CLI as a child. On timeout only the direct process is killed, so the
// child keeps running past the 30 s budget (and on Windows keeps the temp work
// dir busy, so RemoveAll fails and the dir leaks).
func TestDoctorTimeoutKillsShimChildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	shim := filepath.Join(dir, "claude")
	script := "#!/bin/sh\nsleep 30 &\necho $! > \"$PIDFILE\"\nwait\n"
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_ = doctorCommand(ctx, shim, dir, append(os.Environ(), "PIDFILE="+pidFile)).Run()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	time.Sleep(100 * time.Millisecond)
	if syscall.Kill(pid, 0) == nil {
		t.Fatalf("doctor child pid %d still running after timeout", pid)
	}
}

// A login file that is a FIFO, or a symlink to one, has no writer to wait
// for: fingerprinting it must return promptly with an opaque unavailable
// revision instead of stalling on open, and it must not reuse credit cached
// for the readable login it replaced.
func TestCloudCreditCacheDoesNotReuseAFIFOLoginFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".credentials.json")
	p := NewSource(config.ProviderConfig{}, config.SourceConfig{
		ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: dir},
	})
	const fixture = `{"claudeAiOauth":{"accessToken":"fixture-only","expiresAt":4102444800000}}`
	write := func() {
		t.Helper()
		if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	valid := p.SourceRevision()
	entry := &cache.Entry{
		ProviderData:    map[string]*provider.UsageData{"claude": {CreditGrants: []provider.UsageCreditGrant{{Name: "fixture credit"}}}},
		SourceRevisions: map[string]string{"claude": valid},
	}
	if valid == "" || !p.IsConfigured() {
		t.Fatal("the regular login fixture must be readable")
	}

	checkUnreadable := func(name string) {
		t.Helper()
		type result struct {
			revision   string
			configured bool
		}
		done := make(chan result, 1)
		go func() { done <- result{p.SourceRevision(), p.IsConfigured()} }()
		var got result
		select {
		case got = <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: fingerprinting blocked on a FIFO with no writer", name)
		}
		if got.configured {
			t.Fatalf("%s: FIFO login must not qualify to read credentials", name)
		}
		if got.revision == "" || got.revision == valid || strings.Contains(got.revision, dir) || strings.Contains(got.revision, "fixture-only") {
			t.Fatalf("%s: FIFO login must have an opaque unavailable revision, got %q", name, got.revision)
		}
		if entry.CoversCurrent([]string{"claude"}, map[string]string{"claude": got.revision}) {
			t.Fatalf("%s: FIFO login must not reuse previously cached credit", name)
		}
		if again := p.SourceRevision(); again != got.revision {
			t.Fatalf("%s: unchanged unavailable file revision must be stable: %q then %q", name, got.revision, again)
		}
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	checkUnreadable("FIFO")

	fifo := filepath.Join(dir, "login.fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fifo, path); err != nil {
		t.Fatal(err)
	}
	checkUnreadable("symlink to FIFO")

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	write()
	if !entry.CoversCurrent([]string{"claude"}, map[string]string{"claude": p.SourceRevision()}) || !p.IsConfigured() {
		t.Fatal("restoring the same readable login must restore its provenance")
	}
}
