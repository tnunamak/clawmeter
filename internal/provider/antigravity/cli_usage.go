package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

const cliUsageTimeout = 25 * time.Second

// fetchCLIUsage reads the CLI's structured built-in usage command. It does not
// ask the model to produce a report. The CLI owns its normal login, wherever it
// keeps it (OS keyring or token file), and its settings.
func (p *Provider) fetchCLIUsage(ctx context.Context) (*provider.UsageData, error) {
	path, err := p.executablePath("agy")
	if err != nil {
		return nil, fmt.Errorf("Antigravity CLI unavailable")
	}

	runCtx, cancel := context.WithTimeout(ctx, cliUsageTimeout)
	defer cancel()
	tmp, err := os.MkdirTemp("", "clawmeter-antigravity-usage-")
	if err != nil {
		return nil, fmt.Errorf("cannot create private Antigravity CLI workspace")
	}
	defer os.RemoveAll(tmp)
	if err := installBrowserBlockers(tmp); err != nil {
		return nil, fmt.Errorf("cannot isolate Antigravity CLI browser launchers")
	}
	// `agy usage` (1.5.22+) can never become a model prompt. Its log goes to
	// the private directory, so polling adds no files to the CLI's own log
	// folder. An older CLI rejects the subcommand or flag before doing
	// anything; only then use the print-mode slash command.
	run, err := runQuotaCommand(runCtx, path, tmp, "--log-file", filepath.Join(tmp, "agy.log"), "usage", "--json")
	if err == nil && run.rejectedArguments() {
		run, err = runQuotaCommand(runCtx, path, tmp, "--print", "/usage", "--output-format", "json", "--print-timeout", "20s")
	}
	if err != nil {
		return nil, err
	}
	if run.overflow {
		return nil, fmt.Errorf("Antigravity CLI usage output exceeded limit")
	}
	if run.exitErr != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("Antigravity CLI usage command timed out or was cancelled")
		}
		if run.signInNeeded() {
			return signInNeededUsage(p.now()), nil
		}
		return nil, run.failure()
	}
	var report struct {
		Status   string          `json:"status"`
		NumTurns *int            `json:"num_turns"`
		Usage    map[string]*int `json:"usage"`
		Command  struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Buckets     []struct {
						ID          string   `json:"id"`
						Name        string   `json:"name"`
						Description string   `json:"description"`
						Window      string   `json:"window"`
						Remaining   *float64 `json:"remaining_fraction"`
						Reset       string   `json:"reset_time"`
						Disabled    bool     `json:"disabled"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(run.stdout, &report); err != nil {
		return nil, fmt.Errorf("invalid Antigravity CLI usage report")
	}
	zero := func(n *int) bool { return n != nil && *n == 0 }
	accountingValid := zero(report.NumTurns) && zero(report.Usage["input_tokens"]) && zero(report.Usage["output_tokens"]) && zero(report.Usage["total_tokens"])
	for _, count := range report.Usage {
		accountingValid = accountingValid && zero(count)
	}
	if !strings.EqualFold(report.Status, "SUCCESS") || !accountingValid || !strings.EqualFold(report.Command.Name, "usage") || report.Command.Data.Groups == nil {
		return nil, fmt.Errorf("Antigravity CLI did not return a successful usage report")
	}
	summary := quotaSummary{}
	for _, group := range report.Command.Data.Groups {
		g := quotaGroup{DisplayName: group.Name, Description: group.Description}
		for _, bucket := range group.Buckets {
			g.Buckets = append(g.Buckets, quotaBucket{BucketID: bucket.ID, DisplayName: bucket.Name, Description: bucket.Description, RemainingFraction: bucket.Remaining, ResetTime: bucket.Reset, Window: bucket.Window, Disabled: bucket.Disabled})
		}
		summary.Groups = append(summary.Groups, g)
	}
	body, err := json.Marshal(summary)
	if err != nil {
		return nil, fmt.Errorf("cannot normalize Antigravity CLI usage report")
	}
	windows, err := parseQuotaSummary(body, p.now())
	if err != nil {
		return nil, err
	}
	return &provider.UsageData{Provider: p.Name(), FetchedAt: p.now(), Windows: windows}, nil
}

func installBrowserBlockers(dir string) error {
	for _, name := range []string{"xdg-open", "open"} {
		path := dir + string(os.PathSeparator) + name
		body := "#!/bin/sh\nexit 1\n"
		mode := os.FileMode(0700)
		if runtime.GOOS == "windows" {
			path += ".cmd"
			body = "@exit /b 1\r\n"
			mode = 0600
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			return err
		}
	}
	return nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.Len()
	if remaining <= 0 {
		b.overflow = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.overflow = true
		_, _ = b.Buffer.Write(p[:remaining])
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

// quotaRun is one finished CLI invocation. stderr and stdout are read only to
// classify a failure by fixed phrases; neither is ever shown to the user, as
// they can contain account and local path details.
type quotaRun struct {
	stdout   []byte
	stderr   []byte
	overflow bool
	exitErr  error
	exitCode int
}

const quotaStderrLimit = 16 << 10

func runQuotaCommand(ctx context.Context, path, dir string, args ...string) (quotaRun, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	configureQuotaCommand(cmd)
	cmd.WaitDelay = time.Second
	hideSubprocessWindow(cmd)
	cmd.Dir = dir
	// No standard input: agy reads a prompt from stdin when one is piped.
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(), "AGY_CLI_DISABLE_AUTO_UPDATE=true", "BROWSER=/bin/false", "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	stdout := &limitedBuffer{limit: maxResponseBytes}
	stderr := &limitedBuffer{limit: quotaStderrLimit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cleanup, err := startQuotaCommand(cmd)
	if err != nil {
		return quotaRun{}, fmt.Errorf("Antigravity CLI usage command could not start")
	}
	defer cleanup()
	run := quotaRun{exitErr: cmd.Wait()}
	run.stdout, run.stderr, run.overflow = stdout.Bytes(), stderr.Bytes(), stdout.overflow
	var exit *exec.ExitError
	if errors.As(run.exitErr, &exit) {
		run.exitCode = exit.ExitCode()
	}
	return run, nil
}

func (r quotaRun) text() string {
	return strings.ToLower(string(r.stderr) + "\n" + string(r.stdout))
}

// rejectedArguments reports a CLI too old for the usage subcommand or the log
// flag. Its argument parser exits 2 with a usage error on stderr and prints
// nothing on stdout; a started session would have written a JSON envelope.
func (r quotaRun) rejectedArguments() bool {
	if r.exitCode != 2 || len(bytes.TrimSpace(r.stdout)) != 0 {
		return false
	}
	stderr := strings.ToLower(string(r.stderr))
	return strings.Contains(stderr, "unexpected argument") || strings.Contains(stderr, "provided but not defined")
}

// signInNeeded matches the CLI's signed-out answers: `agy usage` says "Please
// sign in to view account usage"; print mode adds "authentication required.
// Run 'agy' to log in". Print mode's JSON "authentication failed or timed out"
// alone is not enough, because it also covers a timeout.
func (r quotaRun) signInNeeded() bool {
	if r.exitCode != 1 {
		return false
	}
	text := r.text()
	return strings.Contains(text, "please sign in") || strings.Contains(text, "authentication required") || strings.Contains(text, "not logged in")
}

func (r quotaRun) failure() error {
	text := r.text()
	switch {
	case strings.Contains(text, "available in your location") || strings.Contains(text, "available in your country"):
		return fmt.Errorf("Antigravity is not available in this location")
	case r.exitCode == 2 && (strings.Contains(text, "api key") || strings.Contains(text, "api_key")):
		// A Gemini API key has no plan quota; its usage is in AI Studio.
		return fmt.Errorf("Antigravity uses a Gemini API key; key usage is in AI Studio")
	}
	return fmt.Errorf("Antigravity CLI usage command failed")
}

// signInNeededUsage replaces any earlier reading: the signed-in account may
// differ after the user signs in again.
func signInNeededUsage(now time.Time) *provider.UsageData {
	return &provider.UsageData{
		Provider:              "antigravity",
		FetchedAt:             now,
		IsExpired:             true,
		Error:                 "Antigravity sign-in needed; run `agy` to sign in",
		InvalidatesPriorUsage: true,
	}
}
