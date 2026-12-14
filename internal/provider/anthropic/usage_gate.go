package anthropic

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/filelock"
	"github.com/tnunamak/clawmeter/internal/provider"
)

const gateFileMax = 2 << 20

var usageGateNow = time.Now

// SetUsagePollInterval uses the application's existing poll_interval for the
// endpoint budget too. All paths still have the five minute floor.
func (p *Provider) SetUsagePollInterval(seconds int) {
	p.usagePollSeconds = seconds
}

type usageGateState struct {
	ReservedUntil time.Time           `json:"reserved_until"`
	StartedAt     time.Time           `json:"started_at"`
	RetryUntil    time.Time           `json:"retry_until,omitempty"`
	Failures      int                 `json:"failures,omitempty"`
	LastFailure   bool                `json:"last_failure,omitempty"`
	Login         string              `json:"reading_login,omitempty"`
	Reading       *provider.UsageData `json:"reading,omitempty"`
}

func usageGatePaths(creds *Credentials) ([]string, string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return nil, "", err
	}
	dir = filepath.Join(dir, "clawmeter", "anthropic-usage")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	// Use the same key for aliases and the same bearer copied to another
	// route, plus a stable credential-slot key so routine renewal does not
	// reset the interval. No token or profile path is written to disk.
	login := fmt.Sprintf("%x", sha256.Sum256([]byte("anthropic-usage-login\x00"+creds.AccessToken())))
	keys := []string{"login:" + login}
	if creds.readPath != "" {
		keys = append(keys, "file:"+provider.CanonicalPath(creds.readPath))
	} else if creds.fromKeychain {
		keys = append(keys, "keychain:claude-code")
	}
	paths := make([]string, 0, len(keys))
	for _, key := range keys {
		digest := sha256.Sum256([]byte(usageEndpoint + "\x00" + key))
		paths = append(paths, filepath.Join(dir, fmt.Sprintf("%x.json", digest)))
	}
	return paths, login, nil
}

func readUsageGate(path string) (usageGateState, error) {
	var s usageGateState
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, gateFileMax+1))
	if err != nil {
		return s, err
	}
	if len(b) > gateFileMax {
		return s, errors.New("oversized usage state")
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	if s.StartedAt.IsZero() || s.ReservedUntil.Before(s.StartedAt) || s.Failures < 0 || s.Failures > 5 {
		return s, errors.New("invalid usage reservation")
	}
	return s, nil
}

func writeUsageGate(paths []string, s usageGateState) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if len(b) > gateFileMax {
		return errors.New("oversized usage state")
	}
	for _, path := range paths {
		if err := replaceUsageGate(path, b); err != nil {
			return err
		}
	}
	return nil
}

func replaceUsageGate(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".usage-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func usageGateMerge(a, b usageGateState, login string) usageGateState {
	if a.StartedAt.Before(b.StartedAt) {
		a.StartedAt = b.StartedAt
		a.LastFailure = b.LastFailure
	} else if a.StartedAt.Equal(b.StartedAt) {
		a.LastFailure = a.LastFailure || b.LastFailure
	}
	if a.ReservedUntil.Before(b.ReservedUntil) {
		a.ReservedUntil = b.ReservedUntil
	}
	if a.RetryUntil.Before(b.RetryUntil) {
		a.RetryUntil = b.RetryUntil
	}
	a.Failures = max(a.Failures, b.Failures)
	if b.Login == login && b.Reading != nil && (a.Reading == nil || a.Reading.FetchedAt.Before(b.Reading.FetchedAt)) {
		a.Reading, a.Login = b.Reading, b.Login
	}
	return a
}

func (p *Provider) heldUsage(s usageGateState, warning string) *provider.UsageData {
	if s.Reading == nil {
		return &provider.UsageData{Provider: p.Name(), SourceID: p.SourceID(), SourceLabel: p.SourceLabel(), Error: warning}
	}
	data := s.Reading.Clone()
	data.Provider, data.SourceID, data.SourceLabel = p.Name(), p.SourceID(), p.SourceLabel()
	if warning != "" {
		data.MarkStale(warning)
	}
	return data
}

func (p *Provider) limitedUsage(ctx context.Context, creds *Credentials, fetch func() (*provider.UsageData, error)) (*provider.UsageData, error) {
	paths, login, err := usageGatePaths(creds)
	if err != nil {
		return nil, fmt.Errorf("Claude usage request not sent: shared rate-limit state unavailable: %w", err)
	}
	// Every process locks in the same order. Keep both locks until the
	// response's backoff and last good reading are committed.
	order := slices.Clone(paths)
	slices.Sort(order)
	var state usageGateState
	for _, path := range order {
		release, err := filelock.Acquire(path+".lock", 0)
		if errors.Is(err, filelock.ErrBusy) {
			// Atomic replacement means a reader sees one complete state.
			// A failed read here is only a cache miss, never a reason to fetch.
			for _, p := range paths {
				if s, err := readUsageGate(p); err == nil {
					state = usageGateMerge(state, s, login)
				}
			}
			return p.heldUsage(state, "Claude usage refresh is already in progress"), nil
		}
		if err != nil {
			return nil, fmt.Errorf("Claude usage request not sent: shared rate-limit lock unavailable: %w", err)
		}
		defer release()
	}
	for _, path := range paths {
		s, err := readUsageGate(path)
		if err != nil {
			return nil, fmt.Errorf("Claude usage request not sent: cannot read shared rate-limit state: %w", err)
		}
		state = usageGateMerge(state, s, login)
	}

	now := usageGateNow()
	interval := config.PollInterval(p.usagePollSeconds)
	next := maxTime(state.ReservedUntil, state.StartedAt.Add(interval), state.RetryUntil)
	if now.Before(next) {
		warning := ""
		switch {
		case now.Before(state.RetryUntil):
			warning = "rate limited (429), next try " + next.Local().Format(time.DateTime)
		case state.LastFailure || state.Reading == nil:
			warning = "Claude usage refresh deferred until " + next.Local().Format(time.DateTime)
		}
		return p.heldUsage(state, warning), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Record the attempt before sending, so even a process exit before it
	// receives a response cannot immediately cause another request.
	state.StartedAt, state.ReservedUntil = now, now.Add(interval)
	state.LastFailure = true
	if err := writeUsageGate(paths, state); err != nil {
		return nil, fmt.Errorf("Claude usage request not sent: cannot record shared rate limit: %w", err)
	}

	data, err := fetch()
	var limited *provider.RateLimitError
	warning := "Claude usage refresh did not produce a new reading"
	if errors.As(err, &limited) {
		state.Failures = min(state.Failures+1, 5)
		floor := min(5*time.Minute<<(state.Failures-1), time.Hour)
		delay := max(floor, limited.RetryAfter)
		state.RetryUntil = maxTime(state.RetryUntil, usageGateNow().Add(delay))
		warning = "rate limited (429), next try " + maxTime(state.RetryUntil, state.ReservedUntil).Local().Format(time.DateTime)
	}
	if err == nil && data != nil && data.Error == "" && !data.IsExpired && data.HasPresentableUsage() {
		state.Reading, state.Login = data.Clone(), login
		state.Failures, state.RetryUntil, state.LastFailure = 0, time.Time{}, false
	}
	if data != nil && (data.IsExpired || data.InvalidatesPriorUsage) {
		// Do not carry usage forward when the account is invalidated.
		state.Reading, state.Login = nil, ""
	}
	if writeErr := writeUsageGate(paths, state); writeErr != nil {
		return nil, fmt.Errorf("Claude usage: could not commit shared rate-limit state: %w", writeErr)
	}
	if state.LastFailure && state.Reading != nil {
		return p.heldUsage(state, warning), nil
	}
	return data, err
}

func maxTime(a time.Time, times ...time.Time) time.Time {
	for _, t := range times {
		if a.Before(t) {
			a = t
		}
	}
	return a
}
