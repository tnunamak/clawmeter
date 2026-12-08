package antigravity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCLIUsageReadsStructuredUsageCommand(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("shell fake executable requires Unix")
	}
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args")
	bin := filepath.Join(dir, "agy")
	report := `{"status":"SUCCESS","num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"groups":[{"name":"New Pool","description":"Group description","buckets":[{"id":"new-weekly","name":"Limit","description":"Bucket description","window":"weekly","remaining_fraction":0,"reset_time":"2026-11-01T03:48:22Z"}]}]}}}`
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"" + argsPath + "\"\nprintf '%s' '" + report + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := New()
	p.lookPath = func(string) (string, error) { return bin, nil }
	p.now = func() time.Time { return time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC) }
	data, err := p.FetchUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(strings.TrimSpace(string(args)))
	if len(got) != 4 || got[0] != "--log-file" || !strings.HasSuffix(got[1], "agy.log") || strings.Contains(got[1], ".gemini") || got[2] != "usage" || got[3] != "--json" {
		t.Fatalf("argv = %q, want the usage subcommand with a private log file", got)
	}
	if data.Provider != "antigravity" || len(data.Windows) != 1 || data.Windows[0].Utilization != 100 {
		t.Fatalf("unexpected usage data: %#v", data)
	}
}

func TestCLIUsageRejectsInvalidReports(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("shell fake executable requires Unix")
	}
	valid := `{"status":"SUCCESS","num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"id":"x","window":"weekly","remaining_fraction":0}]}]}}}`
	for name, report := range map[string]string{
		"missing remaining":       strings.Replace(valid, `,"remaining_fraction":0`, "", 1),
		"null remaining":          strings.Replace(valid, `"remaining_fraction":0`, `"remaining_fraction":null`, 1),
		"invalid remaining":       strings.Replace(valid, `"remaining_fraction":0`, `"remaining_fraction":1.2`, 1),
		"nonzero turns":           strings.Replace(valid, `"num_turns":0`, `"num_turns":1`, 1),
		"missing turns":           strings.Replace(valid, `"num_turns":0,`, "", 1),
		"null turns":              strings.Replace(valid, `"num_turns":0`, `"num_turns":null`, 1),
		"nonzero tokens":          strings.Replace(valid, `"total_tokens":0`, `"total_tokens":1`, 1),
		"null tokens":             strings.Replace(valid, `"total_tokens":0`, `"total_tokens":null`, 1),
		"missing tokens":          strings.Replace(valid, `,"total_tokens":0`, "", 1),
		"thinking tokens":         strings.Replace(valid, `"total_tokens":0`, `"total_tokens":0,"thinking_tokens":1`, 1),
		"future activity counter": strings.Replace(valid, `"total_tokens":0`, `"total_tokens":0,"future_tokens":1`, 1),
		"wrong command":           strings.Replace(valid, `"name":"usage"`, `"name":"models"`, 1),
		"unsuccessful command":    strings.Replace(valid, `"status":"SUCCESS"`, `"status":"ERROR"`, 1),
		"disabled only":           strings.Replace(valid, `"remaining_fraction":0`, `"remaining_fraction":0,"disabled":true`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "agy")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s' '"+report+"'\n"), 0700); err != nil {
				t.Fatal(err)
			}
			p := New()
			p.lookPath = func(string) (string, error) { return bin, nil }
			p.now = func() time.Time { return time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC) }
			if _, err := p.fetchCLIUsage(context.Background()); err == nil {
				t.Fatal("expected invalid report error")
			}
		})
	}
}

func TestCLIUsageCleansRedirectedDescendantsAfterSuccess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process-state oracle")
	}
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "child.pid")
	bin := filepath.Join(dir, "agy")
	report := `{"status":"SUCCESS","num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"id":"x","window":"weekly","remaining_fraction":0}]}]}}}`
	script := fmt.Sprintf("#!/bin/sh\nsleep 30 >/dev/null 2>&1 &\necho $! > %q\nprintf '%%s' '%s'\n", pidPath, report)
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := New()
	p.lookPath = func(string) (string, error) { return bin, nil }
	if _, err := p.fetchCLIUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		// A process reaped during the read can return ESRCH instead of ENOENT.
		if os.IsNotExist(err) || errors.Is(err, syscall.ESRCH) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		end := strings.LastIndex(string(stat), ") ")
		if end >= 0 && strings.HasPrefix(string(stat)[end+2:], "Z ") {
			return
		}
	}
	process, _ := os.FindProcess(pid)
	if process != nil {
		_ = process.Kill()
	}
	t.Fatal("redirected CLI descendant survived successful report")
}

func TestCLIUsageBoundsAndRedactsFailures(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("shell fake executable requires Unix")
	}
	for name, script := range map[string]string{
		"stderr":   "echo private-account-detail >&2; exit 4",
		"oversize": "head -c 1048577 /dev/zero",
	} {
		t.Run(name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "agy")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			p := New()
			p.lookPath = func(string) (string, error) { return bin, nil }
			_, err := p.fetchCLIUsage(context.Background())
			if err == nil || strings.Contains(err.Error(), "private-account-detail") {
				t.Fatalf("error=%v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := New()
	p.lookPath = func(string) (string, error) { return "/bin/sh", nil }
	if _, err := p.fetchCLIUsage(ctx); err == nil {
		t.Fatal("ignored cancelled caller")
	}
}

func TestNativeCLIFailureDoesNotUseIncompleteRemoteSummary(t *testing.T) {
	p := New()
	p.lookPath = func(string) (string, error) { return "", os.ErrNotExist }
	p.client = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("fell back to incomplete remote summary")
		return nil, nil
	})
	if _, err := p.FetchUsage(context.Background()); err == nil {
		t.Fatal("missing CLI returned healthy usage")
	}
}

// writeFakeAgy writes a Unix shell script standing in for agy. It appends each
// argv to <dir>/args, one invocation per line.
func writeFakeAgy(t *testing.T, body string) (bin, argsPath string) {
	t.Helper()
	if os.PathSeparator == '\\' {
		t.Skip("shell fake executable requires Unix")
	}
	dir := t.TempDir()
	argsPath = filepath.Join(dir, "args")
	bin = filepath.Join(dir, "agy")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + argsPath + "\"\n" + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return bin, argsPath
}

const proPlanReport = `{"conversation_id":"","status":"SUCCESS","response":"","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"description":"Within each group, models share a weekly limit.","groups":[` +
	`{"name":"Gemini Models","description":"Models within this group: Gemini 4 Neon, Gemini 4 Carbon, Gemini 4 Hydrogen, Orchestrator (Neon)","buckets":[` +
	`{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.9761,"reset_time":"2026-12-14T21:00:00Z"},` +
	`{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9608,"reset_time":"2026-12-08T02:00:00Z"}]},` +
	`{"name":"Claude and GPT models","description":"Models within this group: Claude Opus 5.5, Claude Sonnet 5.5","buckets":[` +
	`{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},` +
	`{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`

func TestCLIUsageReadsNeonPlanPools(t *testing.T) {
	bin, _ := writeFakeAgy(t, "printf '%s' '"+proPlanReport+"'")
	p := New()
	p.lookPath = func(string) (string, error) { return bin, nil }
	p.now = func() time.Time { return time.Date(2026, 12, 7, 22, 0, 0, 0, time.UTC) }
	data, err := p.FetchUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Windows) != 4 {
		t.Fatalf("windows = %+v", data.Windows)
	}
	byName := map[string]int{}
	for i, w := range data.Windows {
		byName[w.Name] = i
	}
	weekly, session := data.Windows[byName["7d Gemini"]], data.Windows[byName["5h Gemini"]]
	if weekly.Length != 7*24*time.Hour || weekly.DisplayName != "7 days (Gemini)" || !strings.Contains(weekly.Scope, "Gemini 4 Neon") {
		t.Fatalf("Gemini weekly pool = %+v", weekly)
	}
	if session.Length != 5*time.Hour || session.DisplayName != "5 hours (Gemini)" || session.Utilization < 3.9 || session.Utilization > 4 {
		t.Fatalf("Gemini five-hour pool = %+v", session)
	}
	for _, name := range []string{"7d Claude + GPT", "5h Claude + GPT"} {
		w := data.Windows[byName[name]]
		if w.Utilization != 0 || !w.ResetsAt.IsZero() {
			t.Fatalf("an unstarted window must not claim a 1970 reset: %+v", w)
		}
	}
}

func TestCLIUsageFallsBackToPrintModeForOlderCLI(t *testing.T) {
	report := `{"status":"SUCCESS","num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"id":"x","window":"weekly","remaining_fraction":0.5}]}]}}}`
	bin, argsPath := writeFakeAgy(t, `case "$*" in *" usage --json") echo 'Error: unexpected argument "usage".' >&2; exit 2;; esac
printf '%s' '`+report+`'`)
	p := New()
	p.lookPath = func(string) (string, error) { return bin, nil }
	data, err := p.FetchUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Windows) != 1 || data.Windows[0].Utilization != 50 {
		t.Fatalf("data = %+v", data)
	}
	raw, _ := os.ReadFile(argsPath)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 || lines[1] != "--print /usage --output-format json --print-timeout 20s" {
		t.Fatalf("invocations = %q", lines)
	}
}

func TestCLIUsageSignedOutReadsAsSignInNeeded(t *testing.T) {
	for name, body := range map[string]string{
		"usage subcommand": "echo 'Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.' >&2; exit 1",
		"print mode":       `printf '%s' '{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out","finished_reason":"error"}'; echo "Error: authentication required. Run 'agy' to log in, then retry." >&2; exit 1`,
	} {
		t.Run(name, func(t *testing.T) {
			bin, _ := writeFakeAgy(t, body)
			p := New()
			p.lookPath = func(string) (string, error) { return bin, nil }
			data, err := p.FetchUsage(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !data.IsExpired || !data.InvalidatesPriorUsage || !strings.Contains(data.Error, "run `agy` to sign in") || len(data.Windows) != 0 {
				t.Fatalf("data = %+v", data)
			}
		})
	}
}

func TestCLIUsageAuthTimeoutKeepsPriorReading(t *testing.T) {
	bin, _ := writeFakeAgy(t, `printf '%s' '{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out","finished_reason":"error"}'; exit 1`)
	p := New()
	p.lookPath = func(string) (string, error) { return bin, nil }
	data, err := p.FetchUsage(context.Background())
	if err == nil || data != nil {
		t.Fatalf("an authentication timeout must stay a transient failure, got %+v", data)
	}
}

func TestCLIUsageDoesNotRetryAfterSessionStarted(t *testing.T) {
	bin, argsPath := writeFakeAgy(t, `printf '%s' '{"status":"ERROR","error":"unexpected argument in tool call"}'; echo 'unexpected argument' >&2; exit 2`)
	p := New()
	p.lookPath = func(string) (string, error) { return bin, nil }
	if _, err := p.FetchUsage(context.Background()); err == nil {
		t.Fatal("expected failure")
	}
	raw, _ := os.ReadFile(argsPath)
	if n := len(strings.Split(strings.TrimSpace(string(raw)), "\n")); n != 1 {
		t.Fatalf("CLI ran %d times; a failure with output must not trigger the print-mode retry", n)
	}
}

func TestCLIUsageExplainsKnownRefusalsWithoutCLIText(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"api key":  {"echo 'Account usage is not available with a Gemini API key; see AI Studio.' >&2; exit 2", "Gemini API key"},
		"location": {"echo 'Antigravity is not currently available in your location (user@example.com).' >&2; exit 1", "not available in this location"},
		"other":    {"echo 'user@example.com /home/someone failure' >&2; exit 1", "usage command failed"},
	} {
		t.Run(name, func(t *testing.T) {
			bin, _ := writeFakeAgy(t, tc.body)
			p := New()
			p.lookPath = func(string) (string, error) { return bin, nil }
			_, err := p.FetchUsage(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "example.com") || strings.Contains(err.Error(), "/home/") {
				t.Fatalf("error = %v, want %q without CLI text", err, tc.want)
			}
		})
	}
}
