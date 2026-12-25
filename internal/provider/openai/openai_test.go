package openai

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

func TestParseRateLimitsLabelsWeeklyOnlyPrimaryByResetHorizon(t *testing.T) {
	now := time.Now()
	reset := now.Add(6 * 24 * time.Hour).Unix()
	raw := `{"id":3,"result":{"rateLimits":{"primary":{"usedPercent":25,"resetsAt":` + itoa64(reset) + `}}}}`

	data, err := New(config.ProviderConfig{}).parseRateLimits([]byte(raw), &accountResponse{})
	if err != nil {
		t.Fatalf("parseRateLimits() error = %v", err)
	}
	if len(data.Windows) != 1 {
		t.Fatalf("windows = %d, want 1", len(data.Windows))
	}
	if got := data.Windows[0].Name; got != "7d" {
		t.Fatalf("window name = %q, want 7d", got)
	}
	if got := data.Windows[0].DisplayName; got != "7 days" {
		t.Fatalf("window display name = %q, want 7 days", got)
	}
}

func TestCodexWindowLabelsKeepFiveHourWindow(t *testing.T) {
	now := time.Now()
	name, displayName := codexWindowLabels(0, now.Add(2*time.Hour), now)
	if name != "5h" || displayName != "5h" {
		t.Fatalf("codexWindowLabels() = %q/%q, want 5h/5h", name, displayName)
	}
}

func TestParseRateLimitsUsesDeclaredWeeklyDurationNearReset(t *testing.T) {
	now := time.Now()
	reset := now.Add(2 * time.Hour).Unix()
	raw := `{"id":3,"result":{"rateLimits":{"primary":{"usedPercent":96,"windowDurationMins":10080,"resetsAt":` + itoa64(reset) + `}}}}`

	data, err := New(config.ProviderConfig{}).parseRateLimits([]byte(raw), &accountResponse{})
	if err != nil {
		t.Fatalf("parseRateLimits() error = %v", err)
	}
	if len(data.Windows) != 1 {
		t.Fatalf("windows = %d, want 1", len(data.Windows))
	}
	if got := data.Windows[0].Name; got != "7d" {
		t.Fatalf("window name = %q, want 7d", got)
	}
}

func TestParseRateLimitsDoesNotTurnMissingUsageIntoZero(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Unix()
	for _, raw := range []string{
		`{"id":3,"result":{"rateLimits":{"primary":{"resetsAt":` + itoa64(reset) + `}}}}`,
		`{"id":3,"result":{"rateLimits":{"primary":{"usedPercent":null,"resetsAt":` + itoa64(reset) + `}}}}`,
	} {
		data, err := New(config.ProviderConfig{}).parseRateLimits([]byte(raw), &accountResponse{})
		if err != nil {
			t.Fatal(err)
		}
		if len(data.Windows) != 0 || data.Error == "" {
			t.Fatalf("data = %#v, want unavailable usage", data)
		}
	}
}

func TestParseRateLimitsExplicitUpstreamStatus(t *testing.T) {
	for _, want := range []struct {
		status   int
		category string
	}{
		{401, "auth"}, {403, "auth"}, {429, "rate_limited"}, {500, "api"}, {503, "api"},
	} {
		t.Run(strconv.Itoa(want.status), func(t *testing.T) {
			raw := `{"id":3,"error":{"code":-1,"message":"failed to read rate limits: failed: ` + strconv.Itoa(want.status) + `"}}`
			data, err := New(config.ProviderConfig{}).parseRateLimits([]byte(raw), &accountResponse{})
			if err == nil || data != nil {
				t.Fatalf("explicit upstream status: data=%#v err=%v; want typed error", data, err)
			}
			if got := provider.ClassifyError(err); got != want.category {
				t.Fatalf("category=%s, want %s", got, want.category)
			}
			if want.status == 429 {
				var limited *provider.RateLimitError
				if !errors.As(err, &limited) {
					t.Fatalf("error=%T, want shared rate-limit error", err)
				}
			} else {
				var status *provider.HTTPError
				if !errors.As(err, &status) || status.StatusCode != want.status {
					t.Fatalf("error=%v, want typed HTTP status %d", err, want.status)
				}
			}
		})
	}
}

func TestParseRateLimitsKeepsTheAPIKeyExplanation(t *testing.T) {
	raw := `{"id":3,"error":{"code":-1,"message":"failed to read rate limits: failed: 403"}}`
	data, err := New(config.ProviderConfig{}).parseRateLimits([]byte(raw), &accountResponse{Account: &accountDetails{Type: "apiKey"}})
	if err != nil || data == nil || !strings.Contains(data.Error, "spends API credit") {
		t.Fatalf("data=%#v err=%v; want the API key explanation", data, err)
	}
}

func TestParseRateLimitsOperationNameIsNotThrottleEvidence(t *testing.T) {
	for _, raw := range []string{
		`{"id":3,"error":{"code":-1,"message":"failed to read rate limits: invalid response"}}`,
		`{"id":3,"error":{"code":-1,"message":"failed to fetch codex rate limits: error sending request"}}`,
		`{"id":3,"error":{"code":-1,"message":"failed to read rate limits: failed: 4290"}}`,
		`{"id":3,"result":{}}`,
	} {
		data, err := New(config.ProviderConfig{}).parseRateLimits([]byte(raw), &accountResponse{})
		if err != nil || data == nil || data.Error == "" {
			t.Fatalf("data=%#v err=%v; want unavailable usage", data, err)
		}
		if got := provider.ClassifyError(errors.New(data.Error)); got == "rate_limited" {
			t.Fatalf("operation failure classified as throttle: %s", data.Error)
		}
	}
}

func TestParseRateLimitsPreservesExplicitZero(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Unix()
	raw := `{"id":3,"result":{"rateLimits":{"primary":{"usedPercent":0,"resetsAt":` + itoa64(reset) + `}}}}`
	data, err := New(config.ProviderConfig{}).parseRateLimits([]byte(raw), &accountResponse{})
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Windows) != 1 || data.Windows[0].Utilization != 0 {
		t.Fatalf("data = %#v, want explicit zero usage", data)
	}
}

func TestReadResponseReturnsSentinelOnEOF(t *testing.T) {
	scanner := bufio.NewScanner(strings.NewReader(""))
	_, err := readResponse(scanner)
	if !errors.Is(err, errNoResponse) {
		t.Fatalf("readResponse() error = %v, want errNoResponse", err)
	}
}

func TestFetchUsageRetriesTransientNoResponse(t *testing.T) {
	dir := t.TempDir()
	counterPath := filepath.Join(dir, "attempts")
	codexPath := filepath.Join(dir, "codex")
	resetPrimary := time.Now().Add(2 * time.Hour).Unix()
	resetSecondary := time.Now().Add(5 * 24 * time.Hour).Unix()
	script := `#!/bin/sh
counter_path="$1"
count=0
if [ -f "$counter_path" ]; then
  count="$(cat "$counter_path")"
fi
count=$((count + 1))
printf '%s' "$count" > "$counter_path"
if [ "$count" = "1" ]; then
  exit 0
fi
while IFS= read -r line; do
  case "$line" in
    *'"id":1'*) printf '{"id":1,"result":{}}\n' ;;
    *'"method":"initialized"'*) ;;
    *'"id":2'*) printf '{"id":2,"result":{"account":{"type":"chatgpt","email":"test@example.com","planType":"plus"},"requiresOpenaiAuth":false}}\n' ;;
    *'"id":3'*) printf '{"id":3,"result":{"rateLimits":{"primary":{"usedPercent":12,"resetsAt":__PRIMARY__},"secondary":{"usedPercent":34,"resetsAt":__SECONDARY__}}}}\n'; exit 0 ;;
  esac
done
`
	script = strings.ReplaceAll(script, "__PRIMARY__", itoa64(resetPrimary))
	script = strings.ReplaceAll(script, "__SECONDARY__", itoa64(resetSecondary))
	wrapper := "#!/bin/sh\nexec " + shellQuote(codexPath+".impl") + " " + shellQuote(counterPath) + "\n"
	if err := os.WriteFile(codexPath+".impl", []byte(script), 0755); err != nil {
		t.Fatalf("write fake codex impl: %v", err)
	}
	if err := os.WriteFile(codexPath, []byte(wrapper), 0755); err != nil {
		t.Fatalf("write fake codex wrapper: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	data, err := New(config.ProviderConfig{}).FetchUsage(context.Background())
	if err != nil {
		t.Fatalf("FetchUsage() error = %v", err)
	}
	if len(data.Windows) != 2 {
		t.Fatalf("FetchUsage() windows = %d, want 2", len(data.Windows))
	}
	if data.Windows[0].Utilization != 12 || data.Windows[1].Utilization != 34 {
		t.Fatalf("unexpected utilization: %+v", data.Windows)
	}
	attemptBytes, err := os.ReadFile(counterPath)
	if err != nil {
		t.Fatalf("read attempt counter: %v", err)
	}
	if got := strings.TrimSpace(string(attemptBytes)); got != "2" {
		t.Fatalf("attempts = %s, want 2", got)
	}
}

func TestFetchUsageRetriesStructuredTransportFailure(t *testing.T) {
	dir := t.TempDir()
	counterPath := filepath.Join(dir, "attempts")
	codexPath := filepath.Join(dir, "codex")
	reset := time.Now().Add(6 * 24 * time.Hour).Unix()
	script := `#!/bin/sh
counter_path="$1"
count=0
if [ -f "$counter_path" ]; then
  count="$(cat "$counter_path")"
fi
count=$((count + 1))
printf '%s' "$count" > "$counter_path"
while IFS= read -r line; do
  case "$line" in
    *'"id":1'*) printf '{"id":1,"result":{}}\n' ;;
    *'"method":"initialized"'*) ;;
    *'"id":2'*) printf '{"id":2,"result":{"account":{"type":"chatgpt"},"requiresOpenaiAuth":false}}\n' ;;
    *'"id":3'*)
      if [ "$count" = "1" ]; then
        printf '{"id":3,"error":{"code":-1,"message":"error sending request for url"}}\n'
      else
        printf '{"id":3,"result":{"rateLimits":{"primary":{"usedPercent":41,"resetsAt":__RESET__}}}}\n'
      fi
      exit 0 ;;
  esac
done
`
	script = strings.ReplaceAll(script, "__RESET__", itoa64(reset))
	wrapper := "#!/bin/sh\nexec " + shellQuote(codexPath+".impl") + " " + shellQuote(counterPath) + "\n"
	if err := os.WriteFile(codexPath+".impl", []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexPath, []byte(wrapper), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	data, err := New(config.ProviderConfig{}).FetchUsage(context.Background())
	if err != nil {
		t.Fatalf("FetchUsage() error = %v", err)
	}
	if len(data.Windows) != 1 || data.Windows[0].Utilization != 41 {
		t.Fatalf("FetchUsage() data = %#v", data)
	}
	if attempts, err := os.ReadFile(counterPath); err != nil || strings.TrimSpace(string(attempts)) != "2" {
		t.Fatalf("attempts = %q, %v; want 2", attempts, err)
	}
}

func itoa64(n int64) string {
	return strconv.FormatInt(n, 10)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
