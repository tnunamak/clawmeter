package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testSpacing = 4 * time.Minute

func claimed(t *testing.T, token string) bool {
	t.Helper()
	_, err := ClaimRequest("svc", token, testSpacing)
	var notDue *NotDueError
	if err != nil && !errors.As(err, &notDue) {
		t.Fatalf("err = %v, want a NotDueError", err)
	}
	return err == nil
}

func TestClaimRequestSpacesRequestsPerLogin(t *testing.T) {
	clock := isolateBackoff(t)
	if !claimed(t, "a") {
		t.Fatal("the first request was refused")
	}
	*clock = clock.Add(testSpacing - time.Second)
	if claimed(t, "a") {
		t.Fatal("a second request was allowed within the spacing")
	}
	// The service counts by token, so a renewed login has its own allowance.
	if !claimed(t, "renewed") {
		t.Fatal("a renewed login waited for the old one")
	}
	*clock = clock.Add(time.Second)
	if !claimed(t, "a") {
		t.Fatal("a request was refused after the spacing")
	}
	*clock = clock.Add(-time.Hour)
	if !claimed(t, "a") {
		t.Fatal("a clock set back stopped requests")
	}
}

func TestClaimRequestAllowsOneOfManyAtOnce(t *testing.T) {
	isolateBackoff(t)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ClaimRequest("svc", "a", testSpacing); err == nil {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 1 {
		t.Fatalf("%d of 20 simultaneous requests were allowed, want 1", allowed.Load())
	}
}

func TestClaimIsGivenBackOnlyWhenTheServiceWasNotReached(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		again bool
	}{
		{"offline", fmt.Errorf("request failed: %w", &net.OpError{Op: "dial", Err: errors.New("no route")}), true},
		{"answer lost", &net.OpError{Op: "read", Err: errors.New("reset")}, false},
		{"answered", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateBackoff(t)
			sent, err := ClaimRequest("svc", "a", testSpacing)
			if err != nil {
				t.Fatal(err)
			}
			sent(tc.err)
			if got := claimed(t, "a"); got != tc.again {
				t.Fatalf("next request allowed = %v, want %v", got, tc.again)
			}
		})
	}
}

func TestClaimFileHoldsNoTokenAndDropsOldClaims(t *testing.T) {
	clock := isolateBackoff(t)
	claimed(t, "secret-token")
	*clock = clock.Add(askedKept + time.Second)
	claimed(t, "next")
	path, _ := askedPath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret-token") {
		t.Fatal("the token is stored")
	}
	if asked := loadAsked(); len(asked) != 1 {
		t.Fatalf("%d claims kept, want only the recent one", len(asked))
	}
}

// refusingService answers each login from a small allowance that refills over
// time, and refuses the rest with "retry-after: 0", as Claude's usage service does.
type refusingService struct {
	mu                sync.Mutex
	now               func() time.Time
	refill            time.Duration
	size, left        float64
	last              time.Time
	accepted, refused int
}

func (s *refusingService) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.last.IsZero() {
		s.left = s.size
	} else {
		s.left = min(s.size, s.left+float64(now.Sub(s.last))/float64(s.refill))
	}
	s.last = now
	if s.left < 1 {
		s.refused++
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	s.left--
	s.accepted++
}

// serviceProvider asks a refusingService, claiming each request when paced.
type serviceProvider struct {
	limitedProvider
	url     string
	spacing time.Duration
}

func (p *serviceProvider) FetchUsage(ctx context.Context) (*UsageData, error) {
	sent, err := ClaimRequest("svc", "token", p.spacing)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	sent(err)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := RateLimitFromResponse(resp); err != nil {
		return nil, err
	}
	return &UsageData{Windows: []UsageWindow{{Name: "5h", Utilization: 10}}}, nil
}

// Twelve hours of a tray every 5 minutes and a script every minute, one login,
// against a service that allows one request per 4 minutes. Unpaced, the two
// spend the allowance on each other and many requests are refused. Paced, none is,
// and a reading is still brought as often as the service allows.
func TestPacedAskersStayUnderTheServiceLimit(t *testing.T) {
	run := func(spacing time.Duration) (service *refusingService, worstGap time.Duration) {
		clock := isolateBackoff(t)
		service = &refusingService{now: func() time.Time { return *clock }, refill: 4 * time.Minute, size: 2}
		srv := httptest.NewServer(service)
		defer srv.Close()
		p := &serviceProvider{limitedProvider: limitedProvider{name: "claude"}, url: srv.URL, spacing: spacing}
		last := *clock
		for minute := range 12 * 60 {
			askers := 1
			if minute%5 == 0 {
				askers = 2
			}
			for range askers {
				data, err := FetchSource(context.Background(), p)
				if err != nil {
					t.Fatal(err)
				}
				if data.Error == "" {
					worstGap = max(worstGap, clock.Sub(last))
					last = *clock
				}
			}
			*clock = clock.Add(time.Minute)
		}
		return service, worstGap
	}
	free, _ := run(0)
	if free.refused*4 < free.accepted {
		t.Fatalf("unpaced: %d refused, %d accepted; the service is not refusing enough to test pacing", free.refused, free.accepted)
	}
	paced, gap := run(testSpacing)
	if paced.refused != 0 {
		t.Errorf("paced: %d refused of %d", paced.refused, paced.refused+paced.accepted)
	}
	if gap > 5*time.Minute {
		t.Errorf("paced: longest time without a reading = %v, want at most 5m", gap)
	}
	if paced.accepted < free.accepted {
		t.Errorf("paced brought %d readings, unpaced %d", paced.accepted, free.accepted)
	}
}

// A request that was not sent is not a refusal: it neither starts a wait nor
// ends one, and it is told apart from a 429.
func TestNotDueIsNeitherARefusalNorAReading(t *testing.T) {
	clock := isolateBackoff(t)
	service := &refusingService{now: func() time.Time { return *clock }, refill: time.Hour, size: 1}
	srv := httptest.NewServer(service)
	defer srv.Close()
	p := &serviceProvider{limitedProvider: limitedProvider{name: "claude"}, url: srv.URL, spacing: testSpacing}
	fetch := func() *UsageData {
		data, err := FetchSource(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if data := fetch(); data.Error != "" {
		t.Fatalf("first reading: %q", data.Error)
	}
	if data := fetch(); !IsNotDue(data) || IsRateLimited(data) || !strings.HasSuffix(data.Error, nextTryLabel(clock.Add(testSpacing), *clock)) {
		t.Fatalf("second reading = %q, want not due with its next time", data.Error)
	}
	if _, ok := readBackoff(backoffKey(p)); ok {
		t.Fatal("a request that was not sent started a backoff")
	}
	*clock = clock.Add(testSpacing)
	if data := fetch(); !IsRateLimited(data) || IsNotDue(data) {
		t.Fatalf("refused reading = %q", data.Error)
	}
	before, _ := readBackoff(backoffKey(p))
	*clock = clock.Add(backoffFloor)
	fetch() // sent and refused again
	if after, _ := readBackoff(backoffKey(p)); after.Failures != before.Failures+1 {
		t.Fatalf("failures = %d after %d", after.Failures, before.Failures)
	}
}

// The wait the service names is honoured in full and kept on file.
func TestBackoffKeepsWhatTheServiceAsked(t *testing.T) {
	isolateBackoff(t)
	p := &limitedProvider{name: "claude", err: &RateLimitError{RetryAfter: 40 * time.Minute}}
	fetchExpectingCalls(t, p, 1, "refused")
	state, ok := readBackoff(backoffKey(p))
	if !ok || state.RetryAfter != 2400 || !state.Until.Equal(backoffNow().Add(40*time.Minute)) {
		t.Fatalf("state = %+v", state)
	}
}
