package anthropic

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

const gateFixtureBody = `{"five_hour":{"utilization":24,"resets_at":"2034-01-01T04:00:00Z"}}`
const gateFakeEndpoint = "https://claude-usage-fixture.invalid/local-only"

type gateTransport func(*http.Request) (*http.Response, error)

func (f gateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func setGateTestTransport(t *testing.T, fn gateTransport) {
	t.Helper()
	oldEndpoint, oldTransport := usageEndpoint, http.DefaultTransport
	usageEndpoint, http.DefaultTransport = gateFakeEndpoint, fn
	t.Cleanup(func() { usageEndpoint, http.DefaultTransport = oldEndpoint, oldTransport })
}

func testUsageReply(status int, after string) *http.Response {
	header := make(http.Header)
	if after != "" {
		header.Set("Retry-After", after)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(gateFixtureBody))}
}

func gateTestEnv(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	t.Setenv("USERPROFILE", home)
}

func TestUsageGateProcess(t *testing.T) {
	if os.Getenv("CLAWMETER_TEST_USAGE_CHILD") == "1" {
		events := os.Getenv("CLAWMETER_TEST_USAGE_EVENTS")
		if epoch := os.Getenv("CLAWMETER_TEST_GATE_TIME"); epoch != "" {
			seconds, err := strconv.ParseInt(epoch, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			oldClock := usageGateNow
			usageGateNow = func() time.Time { return time.Unix(seconds, 0) }
			t.Cleanup(func() { usageGateNow = oldClock })
		}
		answer429 := os.Getenv("CLAWMETER_TEST_GATE_429") == "1"
		setGateTestTransport(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != gateFakeEndpoint || r.Method != http.MethodGet {
				return nil, errors.New("unexpected fixture endpoint")
			}
			log, err := os.OpenFile(events, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				return nil, err
			}
			_, err = log.WriteString("request\n")
			closeErr := log.Close()
			if err != nil || closeErr != nil {
				return nil, errors.Join(err, closeErr)
			}
			time.Sleep(40 * time.Millisecond)
			if answer429 {
				return testUsageReply(429, "900"), nil
			}
			return testUsageReply(200, ""), nil
		})
		p := New(config.ProviderConfig{OAuthToken: os.Getenv("CLAWMETER_TEST_GATE_LOGIN")})
		if _, err := p.FetchUsage(t.Context()); err != nil {
			var limited *provider.RateLimitError
			if !answer429 || !errors.As(err, &limited) {
				t.Fatal(err)
			}
		}
		return
	}

	home := t.TempDir()
	gateTestEnv(t, home)
	t.Setenv("CLAWMETER_TEST_USAGE_CHILD", "1")
	events := filepath.Join(home, "requests")
	t.Setenv("CLAWMETER_TEST_USAGE_EVENTS", events)
	t.Setenv("CLAWMETER_TEST_GATE_LOGIN", "synthetic-login-one")

	const processes = 6
	done := make(chan error, processes)
	for range processes {
		go func() {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUsageGateProcess$")
			out, err := cmd.CombinedOutput()
			if err != nil {
				err = errors.New(err.Error() + ": " + string(out))
			}
			done <- err
		}()
	}
	for range processes {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	result, err := os.ReadFile(events)
	if err != nil || strings.Count(string(result), "request\n") != 1 {
		t.Fatalf("same credential: requests=%q err=%v, want one call across six processes", result, err)
	}
	t.Setenv("CLAWMETER_TEST_GATE_LOGIN", "synthetic-login-two")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUsageGateProcess$")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("other credential failed: %v %s", err, out)
	}
	result, err = os.ReadFile(events)
	if err != nil || strings.Count(string(result), "request\n") != 2 {
		t.Fatalf("separate credential: requests=%q err=%v, want one more", result, err)
	}

	// A 429 in one process must block a fresh process past the regular
	// five-minute interval and allow a new attempt at Retry-After.
	t.Setenv("CLAWMETER_TEST_GATE_LOGIN", "synthetic-login-three")
	t.Setenv("CLAWMETER_TEST_GATE_429", "1")
	epoch := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	run := func(elapsed int64, want int) {
		t.Helper()
		t.Setenv("CLAWMETER_TEST_GATE_TIME", strconv.FormatInt(epoch+elapsed, 10))
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUsageGateProcess$")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("after %ds: %v %s", elapsed, err, out)
		}
		result, err := os.ReadFile(events)
		if err != nil || strings.Count(string(result), "request\n") != want {
			t.Fatalf("after %ds: requests=%q err=%v, want %d calls", elapsed, result, err, want)
		}
	}
	run(0, 3)
	run(600, 3)
	t.Setenv("CLAWMETER_TEST_GATE_429", "0")
	run(900, 4)
}

func TestUsageGateRetryAfterAndReadingAge(t *testing.T) {
	gateTestEnv(t, t.TempDir())
	now := time.Now()
	old := usageGateNow
	usageGateNow = func() time.Time { return now }
	t.Cleanup(func() { usageGateNow = old })
	calls := 0
	setGateTestTransport(t, func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 2 {
			return testUsageReply(429, strconv.Itoa(int((70 * time.Minute).Seconds()))), nil
		}
		return testUsageReply(200, ""), nil
	})
	first := New(config.ProviderConfig{OAuthToken: "fictional-for-retry-test"})
	first.SetUsagePollInterval(600)
	second := New(config.ProviderConfig{OAuthToken: "fictional-for-retry-test"})
	fresh, err := first.FetchUsage(context.Background())
	if err != nil || fresh == nil || fresh.Stale || !fresh.HasPresentableUsage() || calls != 1 {
		t.Fatalf("first reading=%+v requests=%d err=%v", fresh, calls, err)
	}
	now = now.Add(5 * time.Minute)
	got, err := second.FetchUsage(t.Context())
	if err != nil || got == nil || got.Stale || !fresh.FetchedAt.Equal(got.FetchedAt) || calls != 1 {
		t.Fatalf("cross-reader configured interval: got=%+v requests=%d err=%v", got, calls, err)
	}
	now = now.Add(5 * time.Minute)
	got, err = second.FetchUsage(t.Context())
	if err != nil || got == nil || !got.Stale || !fresh.FetchedAt.Equal(got.FetchedAt) || calls != 2 {
		t.Fatalf("after 429: got=%+v requests=%d err=%v", got, calls, err)
	}
	now = now.Add(69 * time.Minute)
	got, err = first.FetchUsage(t.Context())
	if err != nil || got == nil || !got.Stale || !fresh.FetchedAt.Equal(got.FetchedAt) || calls != 2 {
		t.Fatalf("Retry-After still running: got=%+v requests=%d err=%v", got, calls, err)
	}
	now = now.Add(time.Minute)
	got, err = first.FetchUsage(t.Context())
	if err != nil || got == nil || got.Stale || calls != 3 {
		t.Fatalf("retry at floor: got=%+v requests=%d err=%v", got, calls, err)
	}
}

func TestUsageGateCooldownSticksToCanonicalProfileOnRenewal(t *testing.T) {
	home := t.TempDir()
	gateTestEnv(t, home)
	creds := func(token, path string) *Credentials {
		c := &Credentials{readPath: path}
		c.ClaudeAiOauth.AccessToken = token
		return c
	}
	one := creds("fixture-ant-old", filepath.Join(home, "actual-credentials"))
	two := creds("fixture-ant-renewed", one.readPath)
	p := New(config.ProviderConfig{})
	calls := 0
	usage := func() (*provider.UsageData, error) {
		calls++
		return &provider.UsageData{FetchedAt: time.Now(), Windows: []provider.UsageWindow{{Name: "5h", ResetsAt: time.Now().Add(time.Hour)}}}, nil
	}
	if _, err := p.limitedUsage(t.Context(), one, usage); err != nil {
		t.Fatal(err)
	}
	data, err := p.limitedUsage(t.Context(), two, usage)
	if err != nil || data == nil || data.HasPresentableUsage() || calls != 1 {
		t.Fatalf("renewed profile skipped, no old reading reassignment: got=%+v requests=%d err=%v", data, calls, err)
	}
}
