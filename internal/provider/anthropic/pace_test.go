package anthropic

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

// However many callers ask at once, one usage request per login leaves this
// machine within the spacing.
func TestUsageIsAskedOncePerLoginWithinTheSpacing(t *testing.T) {
	p := newTestProvider(t, `{"five_hour":{"utilization":12,"resets_at":"2099-01-01T00:00:00Z"}}`, http.StatusOK, "")
	requestSpacing = time.Minute
	t.Cleanup(func() { requestSpacing = 0 })

	const callers = 8
	results := make(chan *provider.UsageData, callers)
	for range callers {
		go func() {
			data, _ := provider.FetchSource(context.Background(), p)
			results <- data
		}()
	}
	read, notDue := 0, 0
	for range callers {
		switch data := <-results; {
		case provider.IsNotDue(data):
			notDue++
		case data != nil && data.Error == "":
			read++
		}
	}
	if got := requests.Load(); got != 1 || read != 1 || notDue != callers-1 {
		t.Fatalf("requests=%d readings=%d not due=%d, want 1, 1 and %d", got, read, notDue, callers-1)
	}
}

const pacedReading = `{"five_hour":{"utilization":%d,"resets_at":"2099-01-01T00:00:00Z"}}`

// pacedLogins returns a source with an expired login, real spacing, and a usage
// service that answers per token: status and utilization. Each token asked with
// is recorded. onRequest runs while a request is in flight.
func pacedLogins(t *testing.T, status map[string]int, used map[string]int, onRequest func(p *Provider, token string)) (*Provider, *[]string) {
	t.Helper()
	p, _, _, _ := renewalTestProvider(t)
	requestSpacing = 4 * time.Minute
	t.Cleanup(func() { requestSpacing = 0 })
	var asked []string
	http.DefaultTransport = renewalTransport(func(r *http.Request) (*http.Response, error) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		asked = append(asked, token)
		if onRequest != nil {
			onRequest(p, token)
		}
		code := status[token]
		if code == 0 {
			code = http.StatusOK
		}
		body := fmt.Sprintf(pacedReading, used[token])
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return p, &asked
}

func renewTo(t *testing.T, p *Provider, token string) {
	doctorRunner = func(context.Context, string, []string) error {
		writeRenewalLogin(t, p.configDir, token, token+"-refresh", time.Now().Add(8*time.Hour))
		return nil
	}
}

// The login can change while its usage is being asked about. When the check itself
// renewed it, or the file was rewritten with the same token, the answer belongs to
// the login the source now has and is kept, without a second request. When the
// source was switched to another account, the first answer is dropped and the new
// account is asked.
func TestLoginChangedDuringTheCheck(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    map[string]int
		setup     func(t *testing.T, p *Provider)
		onRequest func(t *testing.T, p *Provider)
		wantAsked string
		wantUsed  float64 // -1 means no reading
		check     func(*provider.UsageData) bool
	}{
		{name: "renewed", wantAsked: "renewed", wantUsed: 12,
			setup: func(t *testing.T, p *Provider) { renewTo(t, p, "renewed") }},
		{name: "renewed but rejected", status: map[string]int{"renewed": http.StatusUnauthorized}, wantAsked: "renewed", wantUsed: -1,
			setup: func(t *testing.T, p *Provider) { renewTo(t, p, "renewed") },
			check: func(data *provider.UsageData) bool { return data.IsExpired }},
		{name: "rewritten with the same token", wantAsked: "renewed", wantUsed: 12,
			setup: func(t *testing.T, p *Provider) {
				writeRenewalLogin(t, p.configDir, "renewed", "r1", time.Now().Add(time.Hour))
			},
			onRequest: func(t *testing.T, p *Provider) {
				writeRenewalLogin(t, p.configDir, "renewed", "r2", time.Now().Add(2*time.Hour))
			}},
		{name: "switched to another account", wantAsked: "first other", wantUsed: 77,
			setup: func(t *testing.T, p *Provider) {
				writeRenewalLogin(t, p.configDir, "first", "r1", time.Now().Add(time.Hour))
			},
			onRequest: func(t *testing.T, p *Provider) {
				writeRenewalLogin(t, p.configDir, "other", "r2", time.Now().Add(3*time.Hour))
			}},
		{name: "renewed, then switched", wantAsked: "renewed other", wantUsed: 77,
			setup: func(t *testing.T, p *Provider) { renewTo(t, p, "renewed") },
			onRequest: func(t *testing.T, p *Provider) {
				writeRenewalLogin(t, p.configDir, "other", "r2", time.Now().Add(3*time.Hour))
			}},
		{name: "switched to an account asked a moment ago", wantAsked: "first", wantUsed: -1,
			setup: func(t *testing.T, p *Provider) {
				writeRenewalLogin(t, p.configDir, "first", "r1", time.Now().Add(time.Hour))
				if _, err := provider.ClaimRequest(context.Background(), "claude-usage", "other", requestSpacing); err != nil {
					t.Fatal(err)
				}
			},
			onRequest: func(t *testing.T, p *Provider) {
				writeRenewalLogin(t, p.configDir, "other", "r2", time.Now().Add(3*time.Hour))
			},
			check: provider.IsNotDue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hook func(*Provider, string)
			if tc.onRequest != nil {
				hook = func(p *Provider, token string) {
					if token != "other" { // the login changes once
						tc.onRequest(t, p)
					}
				}
			}
			p, asked := pacedLogins(t, tc.status, map[string]int{"first": 12, "renewed": 12, "other": 77}, hook)
			renewalNow = time.Now
			tc.setup(t, p)
			result := provider.FetchProvidersParallel(context.Background(), []provider.Provider{p})
			data := result.Results["claude:work"]
			if got := strings.Join(*asked, " "); got != tc.wantAsked {
				t.Errorf("asked with %q, want %q", got, tc.wantAsked)
			}
			if data == nil {
				t.Fatal("no result")
			}
			if tc.wantUsed >= 0 && (data.Error != "" || len(data.Windows) != 1 || data.Windows[0].Utilization != tc.wantUsed) {
				t.Errorf("reading = %+v, want %v%%", data, tc.wantUsed)
			}
			if tc.wantUsed < 0 && (len(data.Windows) != 0 || !tc.check(data)) {
				t.Errorf("result = %+v", data)
			}
			if _, notDue := result.NotDue["claude:work"]; notDue != provider.IsNotDue(data) {
				t.Errorf("NotDue = %v beside error %q", result.NotDue, data.Error)
			}
			if got := result.SourceRevisions["claude:work"]; got != p.SourceRevision() {
				t.Error("the reading is not filed under the current login")
			}
		})
	}
}

// Two rows signed in with one login get one request and the same answer, each
// under its own name. A row with another login is not touched.
func TestRowsWithTheSameLoginShareOneAnswer(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized} {
		p, asked := pacedLogins(t, map[string]int{"same": status}, map[string]int{"same": 12, "third": 33}, nil)
		var mu sync.Mutex
		answer := http.DefaultTransport
		http.DefaultTransport = renewalTransport(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			defer mu.Unlock()
			return answer.RoundTrip(r)
		})
		rows := []provider.Provider{p}
		for _, id := range []string{"copy", "third"} {
			dir := t.TempDir()
			rows = append(rows, NewSource(config.ProviderConfig{}, config.SourceConfig{ID: id, Label: id, Credential: config.CredentialRef{Kind: "config-dir", Ref: dir}}))
			writeRenewalLogin(t, dir, map[string]string{"copy": "same", "third": "third"}[id], "r", time.Now().Add(time.Hour))
		}
		renewalNow = time.Now
		writeRenewalLogin(t, p.configDir, "same", "r", time.Now().Add(time.Hour))
		result := provider.FetchProvidersParallel(context.Background(), rows)
		if len(*asked) != 2 || len(result.NotDue) != 0 {
			t.Errorf("asked with %v, not due %v; want one request per login and an answer for all", *asked, result.NotDue)
		}
		for id, used := range map[string]float64{"work": 12, "copy": 12, "third": 33} {
			data := result.Results["claude:"+id]
			if data == nil || data.SourceID != id {
				t.Fatalf("%s = %+v", id, data)
			}
			if rejected := status != http.StatusOK && id != "third"; rejected != data.IsExpired ||
				!rejected && (len(data.Windows) != 1 || data.Windows[0].Utilization != used) {
				t.Errorf("status %d: %s = %+v, want %v%%", status, id, data, used)
			}
		}
	}
}
