package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tnunamak/clawmeter/internal/autostart"
	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/cli"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/diagnose"
	localhistory "github.com/tnunamak/clawmeter/internal/history"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/provider/alibabatoken"
	"github.com/tnunamak/clawmeter/internal/provider/all"
	"github.com/tnunamak/clawmeter/internal/shellpath"
	"github.com/tnunamak/clawmeter/internal/tray"
	"github.com/tnunamak/clawmeter/internal/update"
)

// Version is stamped by the release build with -X main.Version=<tag> (see
// Makefile and .github/workflows/semantic-release.yml), so it carries the
// v-prefixed tag that update.Check compares against GitHub's tag_name.
//
// A `go install github.com/tnunamak/clawmeter/cmd/clawmeter@latest` build gets
// no ldflags, so it kept this "dev" placeholder while actually being a tagged
// release. Two things then misbehaved: `clawmeter version` reported "dev", and
// `clawmeter update` refused outright ("self-update is not available for dev
// builds"). An external updater that compares reported version against the
// latest tag therefore reinstalled clawmeter on every run, forever.
//
// The module version is recorded in the binary either way, so read it when the
// placeholder survives. Go writes "(devel)" there for a build from a working
// tree, which is genuinely not a release — that case stays "dev".
// -X rewrites this variable's value after package initialization, so a release
// build's tag survives and resolveVersion below is only consulted when the
// placeholder is still in place.
var Version = defaultVersion

const defaultVersion = "dev"

func init() { Version = resolveVersion(Version, debug.ReadBuildInfo) }

// resolveVersion keeps an ldflags-stamped version and otherwise falls back to
// the module version the go tool embeds in the binary.
func resolveVersion(stamped string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if stamped != defaultVersion {
		return stamped
	}
	info, ok := readBuildInfo()
	if !ok || info == nil {
		return defaultVersion
	}
	return releaseVersionOrDev(info.Main.Version)
}

// releaseVersionOrDev accepts only a plain release tag such as "v0.34.4".
//
// Everything else the go tool can put in Main.Version describes a build that is
// not a release, and must keep reporting "dev" so `clawmeter update` stays
// disabled for it:
//   - ""          no module version recorded
//   - "(devel)"   the documented working-tree marker
//   - a pseudo-version like "v0.34.2-0.20260910012458-c0abf48acfd4", which the
//     go tool synthesizes for a commit that is not itself tagged
//   - any of the above with a "+dirty" suffix for uncommitted changes
//
// Checking the shape rather than listing the markers matters: a local build of
// this repo reports "v0.34.2-0.20260910012458-c0abf48acfd4+dirty", not
// "(devel)", so a marker list alone would let a dirty tree claim to be a
// release and try to self-update.
func releaseVersionOrDev(v string) string {
	// The Go tool adds this suffix to tags without a matching module major path.
	v = strings.TrimSuffix(v, "+incompatible")
	if !strings.HasPrefix(v, "v") {
		return defaultVersion
	}
	if strings.Contains(v, "+") {
		return defaultVersion
	}
	// A release tag is v<major>.<minor>.<patch>, optionally with a prerelease
	// suffix. A pseudo-version always carries a timestamp-and-hash segment,
	// which shows up as a hyphen followed by a digit run of that form.
	base := strings.TrimPrefix(v, "v")
	if strings.Count(base, ".") < 2 {
		return defaultVersion
	}
	if isPseudoVersion(base) {
		return defaultVersion
	}
	return v
}

// isPseudoVersion reports whether base looks like the go tool's synthesized
// <version>-<yyyymmddhhmmss>-<12-hex> form rather than a real tag.
// The timestamp and hash are the last two hyphen-separated segments, but the
// prerelease part before them varies ("v0.34.2-0.<stamp>-<hash>" splits into
// four segments, not three), so look for an adjacent stamp/hash PAIR anywhere
// rather than at fixed indices.
func isPseudoVersion(base string) bool {
	parts := strings.Split(base, "-")
	for i := 0; i+1 < len(parts); i++ {
		if isTimestamp(parts[i]) && isShortHash(parts[i+1]) {
			return true
		}
	}
	return false
}

// isTimestamp accepts the 14-digit UTC stamp, with or without the "<n>."
// prefix the go tool emits when the base version is itself a prerelease. A real
// pseudo-version for an untagged commit after v0.34.2 reads
// "v0.34.2-0.20260910012458-c0abf48acfd4", where the middle segment is
// "0.20260910012458" rather than a bare 14-digit run.
func isTimestamp(s string) bool {
	if i := strings.LastIndex(s, "."); i >= 0 {
		s = s[i+1:]
	}
	if len(s) != 14 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isShortHash(s string) bool {
	if len(s) != 12 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func main() {
	os.Exit(run())
}

func run() int {
	// Argument-only update requests must not touch the installed files, even
	// through the otherwise routine startup cleanup of a previous executable.
	if len(os.Args) > 2 && os.Args[1] == "update" {
		return updateArgs(os.Args[2:])
	}
	if handled, code := update.HandleRestartHelper(os.Args[1:]); handled {
		return code
	}

	update.CleanupOld()

	if len(os.Args) < 2 {
		return cli.Status(false, false, false)
	}

	// Handle documented top-level status flags (for example:
	// clawmeter --json, clawmeter --plain, clawmeter --all).
	if isStatusShortcutFlag(os.Args[1]) {
		return statusCmd(os.Args[1:])
	}

	switch os.Args[1] {
	case "status":
		return statusCmd(os.Args[2:])
	case "statusline":
		return statuslineCmd(os.Args[2:])
	case "setup":
		return setupCmd(os.Args[2:])
	case "doctor":
		return doctorCmd(os.Args[2:])
	case "tray":
		return trayCmd(os.Args[2:])
	case "hub":
		return hubCmd(os.Args[2:])
	case "history":
		return historyCmd(os.Args[2:])
	case "config":
		return configCmd(os.Args[2:])
	case "providers":
		return providersCmd(os.Args[2:])
	case "update":
		return updateCmd()
	case "version", "--version", "-v":
		fmt.Println("clawmeter " + Version)
		return 0
	case "help", "--help", "-h":
		if len(os.Args) == 3 {
			// Only commands that answer --help without doing anything.
			switch os.Args[2] {
			case "status":
				return statusCmd([]string{"--help"})
			case "statusline":
				return statuslineCmd([]string{"--help"})
			case "setup":
				return setupCmd([]string{"--help"})
			case "config":
				return configCmd([]string{"--help"})
			case "providers":
				return providersCmd([]string{"--help"})
			}
		}
		printHelp(os.Stdout)
		return 0
	default:
		// Check if it's a provider name (e.g., "clawmeter claude --json")
		if providerName, ok := all.CanonicalName(os.Args[1]); ok {
			return providerCmd(providerName, os.Args[2:])
		}
		fmt.Fprintf(os.Stderr, "clawmeter: unknown command %q\n", os.Args[1])
		printHelp(os.Stderr)
		return 1
	}
}

func isStatusShortcutFlag(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	switch name {
	case "--json", "-json",
		"--plain", "-plain",
		"--agent", "-agent",
		"--check", "-check",
		"--all", "-all",
		"--provider", "-provider",
		"--source", "-source",
		"--no-history", "-no-history":
		return true
	default:
		return false
	}
}

// newRegistry creates a registry with all providers registered.
func newRegistry(cfg *config.Config) *provider.Registry {
	registry := provider.NewRegistry()
	all.Register(registry, cfg)
	return registry
}

func statusCmd(args []string) int {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	jsonMode := fs.Bool("json", false, "output JSON")
	plainMode := fs.Bool("plain", false, "plain text (no color)")
	agentMode := fs.Bool("agent", false, "token-efficient all-quota summary for AI agents")
	checkMode := fs.Bool("check", false, "exit 0=healthy, 1=warning, 2=critical/expired/error")
	providerFlag := fs.String("provider", "", "show only specific provider")
	sourceFlag := fs.String("source", "", "show only the source id")
	showAll := fs.Bool("all", false, "show all providers including unavailable ones")
	noHistory := fs.Bool("no-history", false, "do not record this refresh in local history")
	fs.Parse(args)
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "clawmeter: status does not take %q; to show one provider, use --provider NAME\n", fs.Arg(0))
		return 2
	}

	if *sourceFlag != "" && *providerFlag == "" {
		fmt.Fprintln(os.Stderr, "clawmeter: --source requires --provider NAME")
		return 2
	}
	if *checkMode {
		if *providerFlag != "" {
			return cli.CheckSource(*providerFlag, *sourceFlag, *noHistory)
		}
		return cli.Check(*noHistory)
	}
	if *agentMode {
		if *providerFlag != "" {
			return cli.StatusAgentSource(*providerFlag, *sourceFlag, *noHistory)
		}
		return cli.StatusAgent(*showAll, *noHistory)
	}
	if *providerFlag != "" {
		return cli.SingleProviderStatusSource(*providerFlag, *sourceFlag, *jsonMode, *plainMode, *noHistory)
	}
	return cli.Status(*jsonMode, *plainMode, *showAll, *noHistory)
}

func historyCmd(args []string) int {
	fs := flag.NewFlagSet("history", flag.ExitOnError)
	jsonMode := fs.Bool("json", false, "output JSON Lines")
	sinceFlag := fs.String("since", "", "include readings within a duration such as 168h or 7d")
	providerFlag := fs.String("provider", "", "include only one provider")
	fs.Parse(args)
	if fs.NArg() != 0 || !*jsonMode {
		fmt.Fprintln(os.Stderr, "Usage: clawmeter history --json [--since DURATION] [--provider NAME]")
		return 1
	}
	var since time.Time
	if *sinceFlag != "" {
		duration, err := parseHistoryDuration(*sinceFlag)
		if err != nil || duration <= 0 {
			fmt.Fprintf(os.Stderr, "clawmeter: invalid --since duration %q\n", *sinceFlag)
			return 1
		}
		since = time.Now().Add(-duration)
	}
	providerName := ""
	if *providerFlag != "" {
		var ok bool
		providerName, ok = all.CanonicalName(*providerFlag)
		if !ok {
			fmt.Fprintf(os.Stderr, "clawmeter: unknown provider %q\n", *providerFlag)
			return 1
		}
	}
	dir, err := cache.Path("history")
	if err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
		return 1
	}
	readings, err := localhistory.Read(dir, since, providerName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: read history: %v\n", err)
		return 1
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	for _, reading := range readings {
		if err := encoder.Encode(reading); err != nil {
			fmt.Fprintf(os.Stderr, "clawmeter: write history: %v\n", err)
			return 1
		}
	}
	return 0
}

func parseHistoryDuration(value string) (time.Duration, error) {
	if strings.HasSuffix(value, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(value, "d"))
		if err != nil || days <= 0 || days > 36500 {
			return 0, fmt.Errorf("invalid day duration")
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return time.ParseDuration(value)
}

// How long the status line waits for its input. Claude Code writes it at once;
// a caller that holds the pipe open and writes nothing must not hang the line.
const statuslineInputWait = time.Second

func statuslineCmd(args []string) int {
	fs := flag.NewFlagSet("statusline", flag.ExitOnError)
	showAll := fs.Bool("all", false, "include unavailable providers")
	chain := fs.String("chain", "", "preserve the prior Claude Code statusline command")
	fs.Parse(args)
	if fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "clawmeter: statusline does not take positional arguments; use --help for options")
		return 2
	}
	var input io.Reader
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice == 0 {
		input = os.Stdin
	}
	payload := cli.ReadStatuslineInputWithin(input, statuslineInputWait)
	if *chain == "" {
		return cli.StatusLineWithInput(*showAll, bytes.NewReader(payload))
	}
	code := cli.StatusLineWithInput(*showAll, bytes.NewReader(payload))
	if previous, ok := decodeStatuslineChain(*chain); ok {
		runPriorStatusline(previous, payload)
	}
	return code
}

func providerCmd(providerName string, args []string) int {
	fs := flag.NewFlagSet(providerName, flag.ExitOnError)
	jsonMode := fs.Bool("json", false, "output JSON")
	plainMode := fs.Bool("plain", false, "plain text (no color)")
	sourceFlag := fs.String("source", "", "show only the source id")
	noHistory := fs.Bool("no-history", false, "do not record this refresh in local history")
	fs.Parse(args)
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "clawmeter: %s does not take positional arguments; use --help for options\n", providerName)
		return 2
	}

	return cli.SingleProviderStatusSource(providerName, *sourceFlag, *jsonMode, *plainMode, *noHistory)
}

func trayCmd(args []string) int {
	fs := flag.NewFlagSet("tray", flag.ExitOnError)
	install := fs.Bool("install", false, "enable launch at login")
	uninstall := fs.Bool("uninstall", false, "disable launch at login")
	fs.Parse(args)
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "clawmeter: tray does not take %q\n", fs.Arg(0))
		return 2
	}
	if *install && *uninstall {
		fmt.Fprintln(os.Stderr, "clawmeter: use either --install or --uninstall, not both")
		return 1
	}

	if *install {
		if err := autostart.Install(); err != nil {
			fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
			return 1
		}
		if runtime.GOOS == "darwin" {
			fmt.Println("clawmeter login entry installed; if previously disabled, check Login Items in System Settings")
		} else {
			fmt.Println("clawmeter will start at login")
		}
		return 0
	}
	if *uninstall {
		if err := autostart.Uninstall(); err != nil {
			fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
			return 1
		}
		if (runtime.GOOS == "darwin" || runtime.GOOS == "linux") && os.Getuid() == 0 {
			fmt.Println("clawmeter autostart removed for root; the desktop user's entry was not touched. Run clawmeter tray --uninstall as that user, without sudo.")
		} else {
			fmt.Println("clawmeter autostart removed")
		}
		return 0
	}

	prepareTrayConsole()
	return tray.Run(Version)
}

func setupCmd(args []string) int {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	allFlag := fs.Bool("all", false, "install the Claude statusline only; use --tmux and --browser-extension separately")
	tmuxFlag := fs.Bool("tmux", false, "install tmux status-right integration")
	claudeFlag := fs.Bool("claude-statusline", false, "install Claude Code statusline integration")
	extensionFlag := fs.Bool("browser-extension", false, "install the browser extension that reads Claude resets and API credits")
	dryRun := fs.Bool("dry-run", false, "show changes without writing files or tmux settings")
	fs.Bool("force", false, "compatibility flag; existing Claude Code commands are still preserved")
	fs.Parse(args)
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "clawmeter: setup does not take positional arguments\n")
		return 1
	}

	if *allFlag {
		*claudeFlag = true
	}
	if *tmuxFlag || *claudeFlag || *extensionFlag {
		fmt.Println("Clawmeter setup")
		fmt.Println()
		exitCode := 0
		printResult := func(result integrationResult) {
			printIntegrationResult(result)
			if result.Status == "error" {
				exitCode = 1
			}
		}
		if *tmuxFlag {
			printResult(setupTmuxIntegration(*dryRun))
		}
		if *claudeFlag {
			cfg, err := config.LoadReadOnly(all.SourceValidator())
			if err != nil {
				printResult(integrationResult{Name: "Claude Code statusline", Status: "error", Detail: err.Error()})
			} else {
				for _, result := range setupClaudeStatuslines(cfg, *dryRun) {
					printResult(result)
				}
			}
		}
		if *extensionFlag {
			printResult(setupBrowserExtension(*dryRun))
		}
		fmt.Println()
		if *allFlag {
			fmt.Println("--all selects the Claude statusline; for other integrations, run `clawmeter setup --tmux` or `clawmeter setup --browser-extension`.")
		}
		fmt.Println("Agent pull command: clawmeter status --agent")
		fmt.Println("Run `clawmeter doctor` to verify provider auth and integrations.")
		return exitCode
	}

	fmt.Println("Clawmeter setup")
	fmt.Println()
	fmt.Println("Install the Claude statusline:")
	fmt.Println("  clawmeter setup --all  (Claude statusline only)")
	fmt.Println()
	fmt.Println("Install individual or advanced integrations:")
	fmt.Println("  clawmeter setup --claude-statusline")
	fmt.Println("  clawmeter setup --tmux")
	fmt.Println("  clawmeter setup --browser-extension")
	fmt.Println()
	fmt.Println("Start surfaces:")
	fmt.Println("  clawmeter tray --install")
	fmt.Println("  clawmeter statusline")
	fmt.Println("  clawmeter status --agent")
	fmt.Println()
	fmt.Println("Use `--dry-run` to preview setup writes.")
	fmt.Println("Run `clawmeter doctor` to verify provider auth and integrations.")
	return 0
}

func doctorCmd(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	fs.Parse(args)
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "clawmeter: doctor does not take positional arguments\n")
		return 1
	}

	fmt.Println("Clawmeter doctor")
	fmt.Println()
	if next := doctorNextStep(); next != "" {
		fmt.Println(next)
		fmt.Println()
	}
	exitCode := providersCmd(nil)
	fmt.Println("Integrations:")
	for _, result := range []integrationResult{tmuxIntegrationStatus(), claudeStatuslineStatus(), browserExtensionStatus()} {
		printIntegrationResult(result)
		if result.Status == "error" {
			exitCode = 1
		}
	}
	fmt.Println("  statusline command:      clawmeter statusline")
	fmt.Println("  agent pull command:      clawmeter status --agent")
	return exitCode
}

func configCmd(args []string) int {
	if len(args) < 1 {
		printConfigHelp(os.Stderr)
		return 1
	}

	switch args[0] {
	case "help", "--help", "-h":
		printConfigHelp(os.Stdout)
		return 0
	case "show":
		return configShowCmd(args[1:])
	case "set":
		return configSetCmd(args[1:])
	case "enable":
		return configEnableCmd(args[1:], true)
	case "disable":
		return configEnableCmd(args[1:], false)
	default:
		printConfigHelp(os.Stderr)
		return 1
	}
}

func configShowCmd(args []string) int {
	cfg, err := config.Load(all.SourceValidator())
	if err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
		return 1
	}

	fmt.Println("Providers (config entries):")
	if len(cfg.Providers) == 0 {
		fmt.Println("  (none — detected providers run by default)")
	}
	for name, pc := range cfg.Providers {
		state := "disabled"
		if pc.Enabled {
			state = "enabled"
		}
		marker := ""
		if !all.IsCanonicalName(name) {
			marker = "  (unknown provider name — ignored)"
		}
		fmt.Printf("  %s: %s%s\n", name, state, marker)
		if pc.APIKey != "" {
			show := pc.APIKey
			if len(show) > 4 {
				show = show[:4] + "****"
			}
			fmt.Printf("    API key: %s\n", show)
		}
		if pc.OAuthToken != "" {
			show := pc.OAuthToken
			if len(show) > 4 {
				show = show[:4] + "****"
			}
			fmt.Printf("    OAuth token: %s\n", show)
		}
	}

	fmt.Printf("\nSettings:\n")
	fmt.Printf("  Poll interval: %d seconds\n", cfg.Settings.PollInterval)
	fmt.Printf("  Check for updates: %t\n", cfg.ShouldCheckForUpdates())
	fmt.Printf("  Codex reset announcements: %t\n", cfg.Settings.CodexResetAnnouncements)
	fmt.Printf("  Notify when quota is available again: %t\n", cfg.Settings.NotifyQuotaAvailable)
	fmt.Printf("  Usage history: %t\n", cfg.Settings.ShouldRecordUsageHistory())
	fmt.Printf("  Warning threshold: %.0f%%\n", cfg.Settings.NotificationThresholds.Warning)
	fmt.Printf("  Critical threshold: %.0f%%\n", cfg.Settings.NotificationThresholds.Critical)

	return 0
}

func configSetCmd(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "Usage: clawmeter config set <key> <value>")
		fmt.Fprintln(os.Stderr, "  poll_interval <seconds>")
		fmt.Fprintln(os.Stderr, "  warning_threshold <percent>")
		fmt.Fprintln(os.Stderr, "  critical_threshold <percent>")
		fmt.Fprintln(os.Stderr, "  check_for_updates <true|false>")
		fmt.Fprintln(os.Stderr, "  codex_reset_announcements <true|false>")
		fmt.Fprintln(os.Stderr, "  notify_quota_available <true|false>")
		fmt.Fprintln(os.Stderr, "  usage_history <true|false>")
		return 1
	}

	key, value := args[0], args[1]
	err := config.Update(func(cfg *config.Config) error {
		switch key {
		case "poll_interval":
			seconds, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return fmt.Errorf("invalid value %q: %s takes a whole number of seconds", value, key)
			}
			if seconds < config.MinimumPollIntervalSeconds {
				return fmt.Errorf("poll_interval must be >= %d seconds", config.MinimumPollIntervalSeconds)
			}
			if seconds > config.MaximumPollIntervalSeconds {
				return fmt.Errorf("poll_interval must be <= %d seconds (one day)", config.MaximumPollIntervalSeconds)
			}
			cfg.Settings.PollInterval = seconds
		case "warning_threshold":
			pct, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				return fmt.Errorf("invalid value %q: %s takes a percentage from 0 to 100", value, key)
			}
			if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 || pct > 100 {
				return fmt.Errorf("warning_threshold must be 0-100")
			}
			if pct >= cfg.Settings.NotificationThresholds.Critical {
				return fmt.Errorf("warning_threshold must be less than critical_threshold (%.0f)", cfg.Settings.NotificationThresholds.Critical)
			}
			cfg.Settings.NotificationThresholds.Warning = pct
		case "critical_threshold":
			pct, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				return fmt.Errorf("invalid value %q: %s takes a percentage from 0 to 100", value, key)
			}
			if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 || pct > 100 {
				return fmt.Errorf("critical_threshold must be 0-100")
			}
			if pct <= cfg.Settings.NotificationThresholds.Warning {
				return fmt.Errorf("critical_threshold must be greater than warning_threshold (%.0f)", cfg.Settings.NotificationThresholds.Warning)
			}
			cfg.Settings.NotificationThresholds.Critical = pct
		case "check_for_updates":
			enabled, err := strconv.ParseBool(strings.TrimSpace(value))
			if err != nil {
				return fmt.Errorf("invalid value %q: %s takes true or false", value, key)
			}
			cfg.Settings.CheckForUpdates = &enabled
		case "codex_reset_announcements":
			enabled, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("invalid value %q: %s takes true or false", value, key)
			}
			cfg.Settings.CodexResetAnnouncements = enabled
		case "notify_quota_available":
			enabled, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("invalid value %q: %s takes true or false", value, key)
			}
			cfg.Settings.NotifyQuotaAvailable = enabled
		case "usage_history":
			enabled, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("invalid value %q: %s takes true or false", value, key)
			}
			cfg.Settings.UsageHistory = &enabled
		default:
			return fmt.Errorf("unknown config key %q", key)
		}
		return nil
	}, all.SourceValidator())
	if err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
		return 1
	}

	fmt.Printf("Set %s = %s\n", key, value)
	return 0
}

func configEnableCmd(args []string, enable bool) int {
	action := "enable"
	if !enable {
		action = "disable"
	}
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "Usage: clawmeter config %s <provider>\n", action)
		fmt.Fprintf(os.Stderr, "Known providers: %s\n", strings.Join(all.Names(), ", "))
		return 1
	}

	providerName, ok := all.CanonicalName(args[0])

	if !ok {
		fmt.Fprintf(os.Stderr, "clawmeter: unknown provider %q\n", args[0])
		if suggestion := all.Suggest(args[0]); suggestion != "" {
			fmt.Fprintf(os.Stderr, "  did you mean %q?\n", suggestion)
		}
		fmt.Fprintf(os.Stderr, "  known providers: %s\n", strings.Join(all.Names(), ", "))
		return 1
	}

	cfg, err := config.SetProviderEnabled(providerName, enable, all.SourceValidator())
	if err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
		return 1
	}

	verb := "Enabled"
	if !enable {
		verb = "Disabled"
	}
	fmt.Printf("%s provider: %s\n", verb, providerName)

	if enable {
		if p, ok := newRegistry(cfg).Get(providerName); ok {
			st := provider.GetSetupStatus(p)
			if !st.IsReady() {
				if st.Detail != "" {
					fmt.Printf("! %s: %s\n", providerName, st.Detail)
				} else {
					fmt.Printf("! %s: setup needed\n", providerName)
				}
				if url := p.DashboardURL(); url != "" {
					fmt.Printf("  dashboard: %s\n", url)
				}
			}
		}
	}
	return 0
}

func doctorNextStep() string {
	cfg, err := config.Load(all.SourceValidator())
	if err != nil {
		return "Clawmeter cannot use its settings; the error is shown with this report. Repair the settings file or move it away, then run this again."
	}
	registry := newRegistry(cfg)
	if anyProviderPolled(registry, cfg) {
		return ""
	}
	for _, p := range registry.GetAll() {
		if isUserFacingProvider(p) && strings.HasPrefix(describeProviderState(p, cfg), "enabled, setup needed") {
			return "No service is ready yet. The list below says what an enabled service still needs. Add it, then run this again."
		}
	}
	return "No service is active yet. Sign in to Claude Code or Codex, or enable a service below, then run this again."
}

// anyProviderPolled reports whether Clawmeter has a service to ask for quota.
func anyProviderPolled(registry *provider.Registry, cfg *config.Config) bool {
	for _, p := range registry.GetAll() {
		if st := describeProviderState(p, cfg); isUserFacingProvider(p) && (st == "enabled" || st == "detected") {
			return true
		}
	}
	return false
}

func providersCmd(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "enable":
			return configEnableCmd(args[1:], true)
		case "disable":
			return configEnableCmd(args[1:], false)
		case "diagnose":
			return providersDiagnoseCmd(args[1:])
		case "connect":
			return providersConnectCmd(args[1:])
		case "source":
			return providerSourceCmd(args[1:])
		case "help", "--help", "-h":
			fmt.Println("Usage: clawmeter providers [enable|disable <provider>|source list [provider]|source add <provider> <id> <kind> <ref> [--label <label>]|source remove <provider> <id>|connect <provider> [--force]|diagnose <provider|all>]")
			fmt.Println()
			fmt.Println("Without arguments, lists provider auth status.")
			fmt.Println("Detected providers run automatically. Enable is for opt-in providers or manual overrides.")
			fmt.Println("Examples:")
			fmt.Println("  clawmeter providers")
			fmt.Println("  clawmeter grok")
			fmt.Println("  clawmeter providers enable openrouter")
			fmt.Println("  clawmeter providers disable codex")
			fmt.Println("  clawmeter providers connect token-plan")
			fmt.Println("  clawmeter providers diagnose codex --pretty")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "clawmeter: unknown providers command %q\n", args[0])
			fmt.Fprintln(os.Stderr, "Usage: clawmeter providers [enable|disable <provider>|connect <provider> [--force]|diagnose <provider|all>]")
			return 1
		}
	}

	cfg, err := config.Load(all.SourceValidator())
	if err != nil {
		fmt.Fprintln(os.Stderr, "clawmeter:", err)
		return 1
	}
	registry := newRegistry(cfg)

	fmt.Println("Available providers:")
	fmt.Println()

	experimentalLearnMore := ""
	for _, p := range registry.GetAll() {
		if !isUserFacingProvider(p) {
			continue
		}
		st := describeProviderState(p, cfg)

		indicator := "○"
		if st == "enabled" || st == "detected" {
			indicator = "●"
		}

		maturity := provider.GetMaturity(p.Name())
		maturityLabel := ""
		if maturity.Experimental {
			maturityLabel = ", experimental"
			experimentalLearnMore = maturity.LearnMore
		}
		fmt.Printf("  %s %s (%s%s)\n", indicator, p.DisplayName(), st, maturityLabel)
		fmt.Printf("      %s\n", p.Description())
		fmt.Println()
	}
	if experimentalLearnMore != "" {
		fmt.Printf("Experimental integrations: %s\n\n", experimentalLearnMore)
	}

	fmt.Println("Legend:")
	fmt.Println("  detected      credentials found, will be polled")
	fmt.Println("  enabled       explicitly enabled in config, will be polled")
	fmt.Println("  available     credentials found; enable to poll")
	fmt.Println("  setup needed  installed or enabled, but missing usable auth")
	fmt.Println("  disabled      explicitly disabled in config, will NOT be polled")
	fmt.Println("  no credentials  no credentials detected; nothing to poll")
	fmt.Println()
	fmt.Println("Detected/enabled providers are polled automatically.")
	fmt.Println("Use 'clawmeter providers enable <provider>' to opt available providers in,")
	fmt.Println("or 'clawmeter providers disable <provider>' to opt out.")
	return 0
}

func providerSourceCmd(args []string) int {
	if len(args) == 0 {
		return providerSourceListCmd(nil)
	}
	if args[0] == "list" {
		return providerSourceListCmd(args[1:])
	}
	switch args[0] {
	case "add":
		return providerSourceAddCmd(args[1:])
	case "remove":
		return providerSourceRemoveCmd(args[1:])
	case "help", "--help", "-h":
		fmt.Println("Usage: clawmeter providers source list [provider]")
		fmt.Println("       clawmeter providers source add <provider> <id> <kind> [ref] [--label <label>]")
		fmt.Println("       clawmeter providers source remove <provider> <id>")
		return providerSourceHelpCmd(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "clawmeter: unknown source command %q\n", args[0])
		return 1
	}
}

func providerSourceHelpCmd(args []string) int {
	if len(args) > 1 {
		fmt.Fprintln(os.Stderr, "clawmeter: source help accepts at most one provider")
		return 1
	}
	if len(args) == 0 {
		fmt.Println("Supported source kinds:")
		for _, name := range all.Names() {
			if capability, ok := all.SourceCapability(name); ok {
				printSourceKinds(os.Stdout, name, capability)
			}
		}
		return 0
	}
	family, ok := all.CanonicalName(args[0])
	if !ok {
		fmt.Fprintf(os.Stderr, "clawmeter: unknown provider %q\n", args[0])
		return 1
	}
	capability, ok := all.SourceCapability(family)
	if !ok {
		fmt.Fprintf(os.Stderr, "clawmeter: provider %q does not support enrolled sources\n", family)
		fmt.Fprintln(os.Stderr, "  enrolled sources are not available for this provider")
		return 1
	}
	printSourceKinds(os.Stdout, family, capability)
	return 0
}

func printSourceKinds(w io.Writer, family string, capability provider.SourceCapability) {
	fmt.Fprintf(w, "Supported source kinds for %s:\n", family)
	for _, kind := range capability.SourceKinds() {
		ref := "no ref"
		if kind.RefRequired {
			ref = "ref: " + kind.RefUsage
		}
		fmt.Fprintf(w, "  %-10s %s (%s)\n", kind.Kind, kind.Summary, ref)
	}
}

func providerSourceListCmd(args []string) int {
	if len(args) > 1 {
		fmt.Fprintln(os.Stderr, "clawmeter: source list accepts at most one provider")
		return 1
	}
	cfg, err := config.Load(all.SourceValidator())
	if err != nil {
		fmt.Fprintln(os.Stderr, "clawmeter:", err)
		return 1
	}
	if err := cfg.ValidateSources(all.SourceValidator()); err != nil {
		fmt.Fprintln(os.Stderr, "clawmeter:", err)
		return 1
	}
	family := ""
	if len(args) == 1 {
		var ok bool
		family, ok = all.CanonicalName(args[0])
		if !ok {
			fmt.Fprintf(os.Stderr, "clawmeter: unknown provider %q\n", args[0])
			return 1
		}
	}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		pc := cfg.Providers[name]
		if family != "" && name != family {
			continue
		}
		sources := append([]config.SourceConfig(nil), pc.Sources...)
		sort.SliceStable(sources, func(i, j int) bool { return sources[i].ID < sources[j].ID })
		for _, source := range sources {
			label := source.Label
			if label == "" {
				label = source.ID
			}
			state := "enabled"
			if !source.IsEnabled() {
				state = "disabled"
			}
			fmt.Printf("%s\t%s\t%s\n", name, source.ID, label+" ("+state+")")
		}
	}
	return 0
}

func providerSourceAddCmd(args []string) int {
	if len(args) < 3 {
		fmt.Fprintln(os.Stderr, "Usage: clawmeter providers source add <provider> <id> <kind> [ref] [--label <label>]")
		return 1
	}
	family, id, kind := args[0], strings.ToLower(strings.TrimSpace(args[1])), strings.TrimSpace(args[2])
	canonical, ok := all.CanonicalName(family)
	if !ok {
		fmt.Fprintf(os.Stderr, "clawmeter: unknown provider %q\n", family)
		return 1
	}
	family = canonical
	capability, ok := all.SourceCapability(family)
	if !ok {
		fmt.Fprintf(os.Stderr, "clawmeter: provider %q does not support enrolled sources\n", family)
		fmt.Fprintln(os.Stderr, "  enrolled sources are not available for this provider")
		return 1
	}
	var kindMetadata provider.SourceKind
	kindFound := false
	for _, candidate := range capability.SourceKinds() {
		if candidate.Kind == kind {
			kindMetadata = candidate
			kindFound = true
			break
		}
	}
	if !kindFound {
		fmt.Fprintf(os.Stderr, "clawmeter: provider %q does not support source kind %q\n", family, kind)
		printSourceKinds(os.Stderr, family, capability)
		return 1
	}
	ref := ""
	nextArg := 3
	if kindMetadata.RefRequired {
		if nextArg >= len(args) || strings.HasPrefix(args[nextArg], "--") {
			fmt.Fprintf(os.Stderr, "clawmeter: source kind %q requires a reference (%s)\n", kind, kindMetadata.RefUsage)
			return 1
		}
		ref = args[nextArg]
		nextArg++
	} else if nextArg < len(args) && !strings.HasPrefix(args[nextArg], "--") {
		fmt.Fprintf(os.Stderr, "clawmeter: source kind %q does not accept a reference\n", kind)
		return 1
	}
	label := ""
	for i := nextArg; i < len(args); i++ {
		if args[i] == "--label" {
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
				fmt.Fprintln(os.Stderr, "clawmeter: --label requires a value")
				return 1
			}
			label = strings.TrimSpace(args[i+1])
			i++
			continue
		}
		fmt.Fprintf(os.Stderr, "clawmeter: unknown source add argument %q\n", args[i])
		return 1
	}
	reportedError := errors.New("source error already reported")
	err := config.Update(func(cfg *config.Config) error {
		pc, existed := cfg.Providers[family]
		if !existed {
			pc.Enabled = true
		}
		if id == "" {
			return errors.New("source id cannot be empty")
		}
		if kindMetadata.RefIsPath {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			if ref == "~" {
				ref = home
			} else if strings.HasPrefix(ref, "~/") || strings.HasPrefix(ref, `~\`) {
				ref = filepath.Join(home, ref[2:])
			}
			if !filepath.IsAbs(ref) {
				ref, err = filepath.Abs(ref)
				if err != nil {
					return err
				}
			}
			ref = filepath.Clean(ref)
		}
		if err := capability.ValidateSource(config.SourceConfig{ID: id, Label: label, Credential: config.CredentialRef{Kind: kind, Ref: ref}}); err != nil {
			fmt.Fprintln(os.Stderr, "clawmeter:", err)
			printSourceKinds(os.Stderr, family, capability)
			return reportedError
		}
		if len(pc.Sources) == 0 && id != "default" {
			defaultSource, ok := capability.DefaultSource()
			if ok {
				native, err := capability.NewSource(pc, defaultSource)
				if err != nil {
					return fmt.Errorf("provider %q default source: %v", family, err)
				}
				if native.IsConfigured() {
					pc.Sources = append(pc.Sources, defaultSource)
				}
			}
		}
		pc.Sources = append(pc.Sources, config.SourceConfig{ID: id, Label: label, Credential: config.CredentialRef{Kind: kind, Ref: ref}})
		cfg.Providers[family] = pc
		return nil
	}, all.SourceValidator())
	if err != nil {
		if !errors.Is(err, reportedError) {
			fmt.Fprintln(os.Stderr, "clawmeter:", err)
		}
		return 1
	}

	fmt.Printf("Added %s source %s. Restart a running tray to apply.\n", family, id)
	return 0
}

func providerSourceRemoveCmd(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "Usage: clawmeter providers source remove <provider> <id>")
		return 1
	}
	family, id := args[0], strings.ToLower(strings.TrimSpace(args[1]))
	canonical, ok := all.CanonicalName(family)
	if !ok {
		fmt.Fprintf(os.Stderr, "clawmeter: unknown provider %q\n", family)
		return 1
	}
	family = canonical
	disabled := false
	err := config.Update(func(cfg *config.Config) error {
		if err := cfg.ValidateSources(all.SourceValidator()); err != nil {
			return err
		}
		pc, ok := cfg.Providers[family]
		if !ok {
			return fmt.Errorf("source %q not found for provider %q", id, family)
		}
		found := false
		kept := pc.Sources[:0]
		for _, source := range pc.Sources {
			if source.ID == id {
				found = true
				continue
			}
			kept = append(kept, source)
		}
		if !found {
			return fmt.Errorf("source %q not found for provider %q", id, family)
		}
		pc.Sources = kept
		if len(kept) == 0 {
			pc.Enabled = false
		}
		cfg.Providers[family] = pc
		disabled = len(kept) == 0
		return nil
	}, all.SourceValidator())
	if err != nil {
		fmt.Fprintln(os.Stderr, "clawmeter:", err)
		return 1
	}

	if disabled {
		fmt.Printf("Removed %s source %s and disabled the provider (credentials unchanged). Restart a running tray to apply.\n", family, id)
	} else {
		fmt.Printf("Removed %s source %s (credentials unchanged). Restart a running tray to apply.\n", family, id)
	}
	return 0
}

func providersConnectCmd(args []string) int {
	providerName := ""
	force := false
	for _, arg := range args {
		switch arg {
		case "--force":
			force = true
		case "help", "--help", "-h":
			fmt.Println("Usage: clawmeter providers connect <provider> [--force]")
			fmt.Println()
			fmt.Println("Connects provider quota access using an explicit browser authorization flow.")
			fmt.Println("Currently supported: token-plan (Alibaba Personal Token Plan)")
			return 0
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintf(os.Stderr, "clawmeter: unknown connect flag %q\n", arg)
				return 1
			}
			if providerName != "" {
				fmt.Fprintln(os.Stderr, "clawmeter: connect accepts one provider")
				return 1
			}
			providerName = arg
		}
	}
	if providerName == "" {
		fmt.Fprintln(os.Stderr, "clawmeter: connect requires a provider")
		fmt.Fprintln(os.Stderr, "Usage: clawmeter providers connect <provider> [--force]")
		return 1
	}

	canonical, ok := all.CanonicalName(providerName)
	if !ok {
		fmt.Fprintf(os.Stderr, "clawmeter: unknown provider %q\n", providerName)
		return 1
	}
	if canonical != "alibaba_token" {
		fmt.Fprintf(os.Stderr, "clawmeter: quota connect is not available for %s\n", providerName)
		fmt.Fprintln(os.Stderr, "Currently supported: token-plan (Alibaba Personal Token Plan)")
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	// The tray and desktop launchers may inherit a stale PATH that does not
	// include user-managed Node installations. Recover the login-shell PATH
	// before looking for Alibaba's `bl` CLI.
	shellpath.Init()
	if err := alibabatoken.Connect(ctx, force, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
		return 1
	}
	return 0
}

func providersDiagnoseCmd(args []string) int {
	selection := ""
	pretty := false
	raw := false
	for _, arg := range args {
		switch arg {
		case "--json":
			// JSON is the only diagnostic format; accept the flag for clarity.
		case "--raw":
			raw = true
		case "--pretty":
			pretty = true
		case "help", "--help", "-h":
			fmt.Println("Usage: clawmeter providers diagnose <provider|all> [--json] [--pretty] [--raw]")
			fmt.Println()
			fmt.Println("Runs a live provider probe and emits privacy-safe JSON.")
			fmt.Println("--raw instead prints, per source, the HTTP status, fetch time, and the provider's")
			fmt.Println("JSON body as received (emails, org and account IDs redacted). Opt-in; it makes one")
			fmt.Println("live request per source, or none while a rate-limit backoff is active.")
			return 0
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintf(os.Stderr, "clawmeter: unknown diagnose flag %q\n", arg)
				return 1
			}
			if selection != "" {
				fmt.Fprintln(os.Stderr, "clawmeter: diagnose accepts one provider or 'all'")
				return 1
			}
			selection = arg
		}
	}
	if selection == "" {
		fmt.Fprintln(os.Stderr, "clawmeter: diagnose requires a provider or 'all'")
		fmt.Fprintln(os.Stderr, "Usage: clawmeter providers diagnose <provider|all> [--json] [--pretty] [--raw]")
		return 1
	}

	cfg, err := config.Load(all.SourceValidator())
	if err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: load config: %v\n", err)
		return 1
	}
	registry := provider.NewRegistry()
	all.Register(registry, cfg)

	selected := userFacingProviders(registry.GetAll())
	probeNames := make(map[string]bool)
	if selection == "all" {
		for _, p := range registry.GetConfigured() {
			if !isUserFacingProvider(p) {
				continue
			}
			probeNames[p.Name()] = true
		}
	} else {
		name, ok := all.CanonicalName(selection)
		if !ok {
			fmt.Fprintf(os.Stderr, "clawmeter: unknown provider %q\n", selection)
			return 1
		}
		p, ok := registry.Get(name)
		if !ok {
			fmt.Fprintf(os.Stderr, "clawmeter: provider %q is not registered\n", name)
			return 1
		}
		selected = []provider.Provider{p}
		probeNames[name] = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if raw {
		var sources []provider.Provider
		if selection == "all" {
			sources = registry.GetConfigured()
		} else {
			sources = registry.GetFamily(selected[0].Name())
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(diagnose.Raw(ctx, sources)); err != nil {
			fmt.Fprintf(os.Stderr, "clawmeter: encode raw diagnostic: %v\n", err)
			return 1
		}
		return 0
	}
	output := diagnose.Run(
		ctx,
		selected,
		func(name string) string {
			p, _ := registry.Get(name)
			return providerPollingState(p, cfg)
		},
		func(name string) bool { return probeNames[name] },
	)
	encoder := json.NewEncoder(os.Stdout)
	if pretty {
		encoder.SetIndent("", "  ")
	}
	if err := encoder.Encode(output); err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: encode diagnostic: %v\n", err)
		return 1
	}
	return 0
}

// isUserFacingProvider hides supplemental sources (Claude browser reset
// observations) that are shown under another provider instead.
func isUserFacingProvider(p provider.Provider) bool {
	return p.Name() != "claude_web"
}

func userFacingProviders(providers []provider.Provider) []provider.Provider {
	filtered := make([]provider.Provider, 0, len(providers))
	for _, p := range providers {
		if isUserFacingProvider(p) {
			filtered = append(filtered, p)
		}
	}
	return filtered
}

func providerPollingState(p provider.Provider, cfg *config.Config) string {
	if p == nil {
		return "unavailable"
	}
	setup := provider.GetSetupStatus(p)
	return providerPollingStateForSetup(p, cfg, setup.IsReady(), setup.State == provider.SetupNeedsAuth)
}

func providerPollingStateForSetup(p provider.Provider, cfg *config.Config, ready, needsAuth bool) string {
	if p == nil {
		return "unavailable"
	}
	pc, hasEntry := cfg.Providers[p.Name()]
	switch {
	case hasEntry && !pc.Enabled:
		return "disabled"
	case hasEntry && pc.Enabled && ready:
		return "enabled"
	case hasEntry && pc.Enabled:
		return "setup_needed"
	case ready && provider.SafeForAutoPolling(p):
		return "detected"
	case ready:
		return "available"
	case needsAuth:
		return "setup_needed"
	default:
		return "unavailable"
	}
}

// describeProviderState returns the user-facing summary of how a provider will
// be treated by default polling and explicit config.
func describeProviderState(p provider.Provider, cfg *config.Config) string {
	setup := provider.GetSetupStatus(p)
	switch providerPollingStateForSetup(p, cfg, setup.IsReady(), setup.State == provider.SetupNeedsAuth) {
	case "disabled":
		return "disabled"
	case "enabled":
		return "enabled"
	case "detected":
		return "detected"
	case "available":
		return "available, enable to poll"
	case "setup_needed":
		if cfg.IsProviderExplicitlyEnabled(p.Name()) {
			if setup.Detail != "" {
				return "enabled, setup needed: " + setup.Detail
			}
			return "enabled, setup needed"
		}
		if setup.Detail != "" {
			return "setup needed: " + setup.Detail
		}
		return "setup needed"
	default:
		return "no credentials"
	}
}

func updateArgs(args []string) int {
	const usage = "Usage: clawmeter update [--help]"
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Fprintln(os.Stdout, usage)
		fmt.Fprintln(os.Stdout, "Self-update to the latest release.")
		return 0
	}
	fmt.Fprintf(os.Stderr, "clawmeter: unexpected update arguments %q\n", args)
	fmt.Fprintln(os.Stderr, usage)
	return 1
}

func updateCmd() int {
	return updateCmdWith(update.CheckSelfUpdateAllowed, update.Check, update.Apply)
}

func updateCmdWith(preflight func() error, check func(context.Context, string) (*update.Release, error), apply func(context.Context, string) error) int {
	if err := preflight(); err != nil {
		fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
		return 1
	}
	if Version == "dev" {
		fmt.Fprintln(os.Stderr, "clawmeter: self-update is not available for dev builds")
		return 1
	}

	fmt.Printf("Current version: %s\n", Version)
	fmt.Print("Checking for updates... ")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rel, err := check(ctx, Version)
	if err != nil {
		fmt.Println()
		fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
		return 1
	}
	if rel == nil {
		fmt.Println("already up to date.")
		return 0
	}

	fmt.Printf("found %s\n", rel.Version)
	fmt.Printf("Downloading and installing %s... ", rel.Version)

	if err := apply(ctx, rel.URL); errors.Is(err, update.ErrNotNewer) {
		fmt.Println()
		fmt.Println("already up to date: a newer version is installed. Restart any running tray instances.")
		return 0
	} else if err != nil {
		fmt.Println()
		fmt.Fprintf(os.Stderr, "clawmeter: %v\n", err)
		return 1
	}

	fmt.Println("done.")
	fmt.Printf("Updated to %s. Restart any running tray instances.\n", rel.Version)
	return 0
}

func printHelp(w io.Writer) {
	fmt.Fprintln(w, `Usage: clawmeter [command] [flags]

Commands:
  status                    Show usage for all configured providers (default)
  statusline                Print a compact statusline segment
  <provider>                Show usage for a specific provider
  providers                 List, connect, or configure providers
  setup                     Install or show local integrations
  doctor                    Check provider and integration readiness
  tray                      Run as system tray icon
  hub                       Serve cached Claude and Codex quotas to T3 Code
  history                   Read local quota history as JSON Lines
  config                    Manage configuration
  update                    Self-update to the latest release
  version                   Show version
  help                      Show this help

Status flags:
  --json                    Output as JSON
  --plain                   Plain text, no color codes
  --agent                   Token-efficient quota summary for AI agents (supports --provider and --source)
  --check                   Exit 0=healthy, 1=warning, 2=critical/error (supports --provider and --source)
  --provider <name>         Show only specific provider
  --source <id>             With --provider, show only one enrolled source
  --all                     Include unavailable providers
  --no-history              Do not record this refresh locally

Config commands:
  config show               Show current configuration
  config set <key> <value>  Set a configuration value
  config enable <provider>  Enable a provider
  config disable <provider> Disable a provider
  providers enable <provider>
                            Enable a provider alias from provider listing
  providers connect <provider> [--force]
                            Connect provider quota access (currently token-plan)

Tray flags:
  --install                 Enable launch at login
  --uninstall               Disable launch at login

Examples:
  clawmeter                          # Show all providers
  clawmeter statusline               # Compact shell/tmux/statusline segment
  clawmeter status --agent           # Token-efficient all-quota summary
  clawmeter claude --json            # Show Claude usage as JSON
  clawmeter --check                  # Exit code for monitoring
  clawmeter setup --all              # Install the Claude statusline only
  clawmeter setup --browser-extension # Install the extension for Claude resets and API credits
  clawmeter codex                    # Show Codex quota
  clawmeter grok                     # Show Grok quota after grok login
  clawmeter providers                # List available providers`)
}

func printConfigHelp(w io.Writer) {
	fmt.Fprintln(w, `Usage: clawmeter config <command>

Commands:
  show                      Show current configuration
  set <key> <value>         Set a configuration value
  enable <provider>         Enable a provider
  disable <provider>        Disable a provider

Settable keys:
  poll_interval <seconds>   Tray polling interval (default: 300)
  warning_threshold <%>     Notification warning threshold (default: 80)
  critical_threshold <%>    Notification critical threshold (default: 95)
  check_for_updates <bool>  Automatic GitHub release checks (default: true)
  codex_reset_announcements <bool>
                            Show announced Codex resets from codex-resets.com,
                            an unofficial third-party feed (default: false)
  notify_quota_available <bool>
                            Notify when an account the tray saw run out has
                            quota again (default: false)
  usage_history <bool>      Record quota readings locally (default: true)

Examples:
  clawmeter config show
  clawmeter config set poll_interval 600
  clawmeter config set check_for_updates false
  clawmeter config enable openrouter
  clawmeter providers enable openrouter
  clawmeter config disable claude`)
}
