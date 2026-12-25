package diagnose

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/provider"
)

// TestMain keeps every test away from the user's cache, because a diagnostic
// saves the reading it brought.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "clawmeter-diagnose-test-")
	if err != nil {
		panic(err)
	}
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CACHE_HOME", "LOCALAPPDATA"} {
		if err := os.Setenv(key, dir); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func (p *fakeProvider) LastRawResponse() *provider.RawResponse { return nil }

// A diagnostic uses up the login's next request, so it leaves its good reading
// for everyone else. A failure is not saved. When the login is not due, the
// diagnostic says it did not ask and does not call that an error.
func TestDiagnosticSharesItsReading(t *testing.T) {
	ready := provider.SetupStatus{State: provider.SetupReady}
	good := &provider.UsageData{Provider: "claude", FetchedAt: time.Now(),
		Windows: []provider.UsageWindow{{Name: "5h", Utilization: 42, ResetsAt: time.Now().Add(time.Hour)}}}
	run := func(p provider.Provider) {
		Run(context.Background(), []provider.Provider{p}, func(string) string { return "" }, func(string) bool { return true })
	}
	raw := func(p provider.Provider) { Raw(context.Background(), []provider.Provider{p}) }
	for _, tc := range []struct {
		name  string
		p     *fakeProvider
		probe func(provider.Provider)
		saved bool
	}{
		{"reading", &fakeProvider{name: "claude", setup: ready, data: good}, run, true},
		{"raw reading", &fakeProvider{name: "claude", setup: ready, data: good}, raw, true},
		{"failure", &fakeProvider{name: "claude", setup: ready, err: context.DeadlineExceeded}, run, false},
		{"not due", &fakeProvider{name: "claude", setup: ready, err: &provider.NotDueError{Next: time.Now().Add(time.Minute)}}, run, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("XDG_CACHE_HOME", dir)
			t.Setenv("LOCALAPPDATA", dir)
			tc.probe(tc.p)
			entry, err := cache.Read()
			saved := err == nil && entry.ProviderData["claude"] != nil && entry.ProviderData["claude"].Windows[0].Utilization == 42
			if saved != tc.saved {
				t.Fatalf("saved = %v, want %v (%v)", saved, tc.saved, err)
			}
		})
	}

	notDue := &fakeProvider{name: "claude", setup: ready, err: &provider.NotDueError{Next: time.Now().Add(time.Minute)}}
	out := Run(context.Background(), []provider.Provider{notDue}, func(string) string { return "" }, func(string) bool { return true })
	if got := out.Diagnostics[0].Probe; got.Attempted || got.Outcome != "skipped" || got.ErrorCategory != "" || got.Message == "" {
		t.Fatalf("not-due probe = %+v, want skipped with a reason and no error", got)
	}
}
