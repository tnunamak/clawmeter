package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/tnunamak/clawmeter/internal/browserext"
	"github.com/tnunamak/clawmeter/internal/claudeweb"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/provider/all"
	"github.com/tnunamak/clawmeter/internal/provider/anthropic"
)

const clawmeterStatuslineCommand = "clawmeter statusline"

type integrationResult struct {
	Name    string
	Status  string
	Detail  string
	Changed bool
}

func setupTmuxIntegration(dryRun bool) integrationResult {
	if runtime.GOOS == "windows" {
		return integrationResult{Name: "tmux", Status: "skipped", Detail: "tmux integration is not supported on Windows"}
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		return integrationResult{Name: "tmux", Status: "skipped", Detail: "tmux not found on PATH"}
	}
	if os.Getenv("TMUX") == "" {
		return integrationResult{Name: "tmux", Status: "skipped", Detail: "not running inside tmux"}
	}

	current, err := tmuxStatusRight()
	if err != nil {
		return integrationResult{Name: "tmux", Status: "error", Detail: err.Error()}
	}
	next, changed := tmuxStatusRightWithClawmeter(current)
	if !changed {
		return integrationResult{Name: "tmux", Status: "ok", Detail: "status-right already includes clawmeter"}
	}
	if dryRun {
		return integrationResult{Name: "tmux", Status: "would change", Detail: next, Changed: true}
	}

	backup, err := backupTmuxStatusRight(current)
	if err != nil {
		return integrationResult{Name: "tmux", Status: "error", Detail: fmt.Sprintf("backup status-right: %v", err)}
	}
	if backup != "" {
		fmt.Printf("tmux backup: %s\n", backup)
	}
	if _, err := runTmux("set", "-g", "status-right", next); err != nil {
		return integrationResult{Name: "tmux", Status: "error", Detail: fmt.Sprintf("set status-right: %v", err)}
	}
	detail := "prepended clawmeter statusline"
	if _, err := runTmux("refresh-client", "-S"); err != nil {
		detail += fmt.Sprintf("; refresh warning: %v", err)
	}
	return integrationResult{Name: "tmux", Status: "installed", Detail: detail, Changed: true}
}

func setupClaudeStatuslineIntegration(dryRun, force bool) integrationResult {
	path, err := claudeSettingsPath()
	if err != nil {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: err.Error()}
	}
	return setupClaudeStatuslineAt(path, dryRun, force)
}

// setupClaudeStatuslines writes to the accounts that were added to Clawmeter.
// When none was added, it writes to the normal login's folder, if that exists.
func setupClaudeStatuslines(cfg *config.Config, dryRun bool) []integrationResult {
	registry := provider.NewRegistry()
	all.Register(registry, cfg)
	paths := make(map[string]int)
	normalLogin := ""
	savedToken, noHome := false, false
	for _, source := range registry.GetFamily("claude") {
		p, ok := source.(*anthropic.Provider)
		if !ok {
			continue
		}
		dir := p.StatuslineDirectory()
		switch {
		case registry.IsDisabled(source):
		case p.ReadsWithSavedToken():
			savedToken = true
		case dir == "":
			noHome = true
		case p.IsEnrolledSource():
			paths[filepath.Join(dir, "settings.json")]++
		default:
			normalLogin = dir
		}
	}
	skipped := func(detail string) []integrationResult {
		return []integrationResult{{Name: "Claude Code statusline", Status: "skipped", Detail: detail}}
	}
	const tokenReason = "Clawmeter reads Claude with the token in its settings, so it cannot tell whose numbers the statusline has"
	if len(paths) == 0 {
		// Accounts that are turned off are not in the registry, so the reasons come from the settings.
		claude, _ := cfg.GetProvider("claude")
		switch {
		case cfg.IsProviderDisabled("claude"):
			return skipped("Claude is turned off in Clawmeter")
		case savedToken:
			return skipped(tokenReason)
		case noHome:
			return skipped("your home folder was not found")
		case len(claude.Sources) > 0:
			return skipped("every Claude account you added is turned off")
		}
		info, err := os.Stat(normalLogin)
		switch {
		case os.IsNotExist(err):
			return skipped(normalLogin + " does not exist; start Claude Code once, then run setup again")
		case err != nil:
			return []integrationResult{{Name: "Claude Code statusline", Status: "error", Detail: err.Error()}}
		case !info.IsDir():
			return []integrationResult{{Name: "Claude Code statusline", Status: "error", Detail: normalLogin + " is not a folder"}}
		}
		paths[filepath.Join(normalLogin, "settings.json")]++
	}
	order := make([]string, 0, len(paths))
	for path := range paths {
		order = append(order, path)
	}
	sort.Strings(order)
	results := make([]integrationResult, 0, len(order))
	for _, path := range order {
		if paths[path] != 1 {
			results = append(results, integrationResult{Name: "Claude Code statusline", Status: "error", Detail: path + "; more than one account uses this directory"})
			continue
		}
		results = append(results, setupClaudeStatuslineAt(path, dryRun, false))
	}
	if savedToken {
		results = append(results, skipped("the default login: "+tokenReason)...)
	} else if len(results) > 0 {
		// The added accounts can be set up without the normal login. Tell
		// the person about its missing folder without adding it to the setup.
		if path, err := claudeSettingsPath(); err == nil && paths[path] == 0 {
			if _, err := os.Stat(filepath.Dir(path)); os.IsNotExist(err) {
				results[0].Detail += "; the normal Claude Code login folder is missing; start Claude Code once if you use that login"
			}
		}
	}
	return results
}

func setupClaudeStatuslineAt(path string, dryRun, force bool) integrationResult {
	target, err := resolveClaudeSettingsTarget(path)
	if err != nil {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: err.Error()}
	}
	var data []byte
	if existing, err := os.ReadFile(target); err == nil {
		data = existing
	} else if !errors.Is(err, os.ErrNotExist) {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: err.Error()}
	}

	detail := path
	legacy := filepath.Join(filepath.Dir(path), "settings.local.json")
	if old, err := os.ReadFile(legacy); err == nil {
		var settings map[string]any
		if json.Unmarshal(old, &settings) == nil {
			if _, exists := settings["statusLine"]; exists {
				detail += "; existing statusLine in " + legacy + " left unchanged"
			}
		}
	}
	next, changed, err := mergeClaudeStatusLine(data, force)
	if err != nil {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: path + ": " + err.Error()}
	}
	if !changed {
		if hasCustomClaudeStatusLine(data) {
			return integrationResult{Name: "Claude Code statusline", Status: "skipped", Detail: detail + "; unsupported statusLine left unchanged"}
		}
		return integrationResult{Name: "Claude Code statusline", Status: "ok", Detail: detail}
	}
	if dryRun {
		return integrationResult{Name: "Claude Code statusline", Status: "would change", Detail: detail, Changed: true}
	}

	if len(data) > 0 {
		backup, err := backupFile(path, "before-clawmeter-statusline")
		if err != nil {
			return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: fmt.Sprintf("backup Claude settings: %v", err)}
		}
		fmt.Printf("Claude backup: %s\n", backup)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: err.Error()}
	}
	if err := writeClaudeSettings(target, next); err != nil {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: err.Error()}
	}
	return integrationResult{Name: "Claude Code statusline", Status: "installed", Detail: detail, Changed: true}
}

// resolveClaudeSettingsTarget follows a linked settings file, so that setup
// updates the real file and keeps the link. A link to nothing is an error.
func resolveClaudeSettingsTarget(path string) (string, error) {
	target, err := filepath.EvalSymlinks(path)
	if err == nil {
		return target, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
			return path, nil
		}
	}
	return "", fmt.Errorf("resolve Claude settings: %w", err)
}

// A status-right counts as installed only when a #( ) command in it runs
// clawmeter statusline. Plain text with those words runs nothing. The
// command may have a path, quotes, options after it, or sit inside a
// longer command.
var tmuxStatuslinePattern = regexp.MustCompile(`(?:^|[\s;&|(` + "`" + `])(?:[A-Za-z_][A-Za-z0-9_]*=\S+\s+)*["']?(?:[^\s"']*/)?clawmeter(?:\.exe)?["']?\s+statusline(?:\s|$|["';|&)])`)

func tmuxStatusRightRunsClawmeter(statusRight string) bool {
	for {
		start := strings.Index(statusRight, "#(")
		if start < 0 {
			return false
		}
		rest := statusRight[start+2:]
		depth, quote, end := 1, byte(0), -1
		for i := 0; i < len(rest); i++ {
			switch c := rest[i]; {
			case quote != 0:
				if c == quote {
					quote = 0
				}
			case c == '"' || c == '\'':
				quote = c
			case c == '(':
				depth++
			case c == ')':
				depth--
				if depth == 0 {
					end = i
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return false
		}
		if tmuxStatuslinePattern.MatchString(rest[:end]) {
			return true
		}
		statusRight = rest[end+1:]
	}
}

func tmuxStatusRightWithClawmeter(existing string) (string, bool) {
	if tmuxStatusRightRunsClawmeter(existing) {
		return existing, false
	}
	prefix := "#[fg=#9ece6a]#(" + clawmeterStatuslineCommand + ") #[fg=#565f89]| "
	return prefix + existing, true
}

func tmuxStatusRight() (string, error) {
	out, err := runTmux("show", "-gqv", "status-right")
	if err != nil {
		return "", fmt.Errorf("read tmux status-right: %w", err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

// How long a tmux call may take. A tmux server that no longer answers
// must not hang setup or doctor for ever.
var tmuxTimeout = 5 * time.Second

func runTmux(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tmux", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("tmux did not answer within %s", tmuxTimeout)
	}
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("%w: %s", err, message)
		}
		return nil, err
	}
	return out, nil
}

func backupTmuxStatusRight(current string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "clawmeter", "tmux-status-right.before-clawmeter")
	if _, err := os.Stat(path); err == nil {
		return "", nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".tmux-status-right-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	published := false
	if err := writeTmuxBackup(file, current, func() error {
		err := os.Link(file.Name(), path)
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		published = err == nil
		return err
	}); err != nil {
		return "", err
	}
	if !published {
		return "", nil
	}
	return path, nil
}

func writeTmuxBackup(file io.WriteCloser, current string, publish func() error) error {
	n, err := io.WriteString(file, current)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if n != len(current) {
		return io.ErrShortWrite
	}
	if closeErr != nil {
		return closeErr
	}
	return publish()
}

func claudeSettingsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

func mergeClaudeStatusLine(data []byte, _ bool) ([]byte, bool, error) {
	settings := map[string]any{}
	if len(bytes.TrimSpace(data)) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&settings); err != nil {
			return nil, false, fmt.Errorf("parse Claude settings: %w", err)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, false, fmt.Errorf("parse Claude settings: trailing data")
		}
	}

	if settings == nil {
		settings = map[string]any{}
	}

	statusLine := map[string]any{"type": "command", "command": clawmeterStatuslineCommand}
	if value, exists := settings["statusLine"]; exists {
		line, ok := value.(map[string]any)
		if !ok {
			return data, false, nil
		}
		command, ok := line["command"].(string)
		if line["type"] != "command" || !ok || !validPriorStatuslineCommand(command) {
			return data, false, nil
		}
		if isInstalledClaudeStatusline(command) {
			return data, false, nil
		}
		// Store the previous command as opaque data, not as shell syntax
		// interpolated together with the generated command.
		line["command"] = statuslineChainPrefix + base64.RawURLEncoding.EncodeToString([]byte(command))
		statusLine = line
	}

	settings["statusLine"] = statusLine
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return appendTrailingNewline(out), true, nil
}

func appendTrailingNewline(data []byte) []byte {
	if len(data) == 0 || data[len(data)-1] == '\n' {
		return data
	}
	out := make([]byte, 0, len(data)+1)
	out = append(out, data...)
	out = append(out, '\n')
	return out
}

func backupFile(path, suffix string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	// The name keeps its start and date. A second backup in the same
	// second takes the next free name instead of failing, and an
	// existing copy is never overwritten.
	base := fmt.Sprintf("%s.%s.%s", path, suffix, time.Now().Format("20060102150405"))
	backup := base
	var file *os.File
	for attempt := 2; ; attempt++ {
		var err error
		file, err = os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if info, statErr := os.Stat(backup); statErr == nil && info.IsDir() {
			// A folder in the way is not an earlier copy.
			return "", err
		}
		backup = fmt.Sprintf("%s-%d", base, attempt)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		os.Remove(backup)
		return "", err
	}
	if err := file.Close(); err != nil {
		os.Remove(backup)
		return "", err
	}
	return backup, nil
}

func tmuxIntegrationStatus() integrationResult {
	if runtime.GOOS == "windows" {
		return integrationResult{Name: "tmux", Status: "skipped", Detail: "not supported on Windows"}
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		return integrationResult{Name: "tmux", Status: "not found", Detail: "tmux not found on PATH"}
	}
	if os.Getenv("TMUX") == "" {
		return integrationResult{Name: "tmux", Status: "available", Detail: "run setup inside tmux to install status-right"}
	}
	current, err := tmuxStatusRight()
	if err != nil {
		return integrationResult{Name: "tmux", Status: "error", Detail: err.Error()}
	}
	if tmuxStatusRightRunsClawmeter(current) {
		return integrationResult{Name: "tmux", Status: "installed", Detail: "status-right includes clawmeter"}
	}
	return integrationResult{Name: "tmux", Status: "available", Detail: "run clawmeter setup --tmux"}
}

func claudeStatuslineStatus() integrationResult {
	path, err := claudeSettingsPath()
	if err != nil {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: err.Error()}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return integrationResult{Name: "Claude Code statusline", Status: "available", Detail: "run clawmeter setup --claude-statusline"}
	}
	if err != nil {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: err.Error()}
	}
	_, changed, err := mergeClaudeStatusLine(data, false)
	if err != nil {
		return integrationResult{Name: "Claude Code statusline", Status: "error", Detail: path + ": " + err.Error()}
	}
	if !changed && hasCustomClaudeStatusLine(data) {
		// Setup leaves this form alone, so doctor says the same instead
		// of sending the person to setup and back.
		return integrationResult{Name: "Claude Code statusline", Status: "skipped", Detail: path + "; unsupported statusLine left unchanged"}
	}
	if !changed {
		return integrationResult{Name: "Claude Code statusline", Status: "installed", Detail: path}
	}
	return integrationResult{Name: "Claude Code statusline", Status: "available", Detail: "run clawmeter setup --claude-statusline"}
}

func printIntegrationResult(result integrationResult) {
	line := fmt.Sprintf("  %-24s %s", result.Name+":", result.Status)
	if result.Detail != "" {
		line += " - " + result.Detail
	}
	fmt.Println(line)
}

func hasCustomClaudeStatusLine(data []byte) bool {
	var settings map[string]any
	if json.Unmarshal(data, &settings) != nil {
		return false
	}
	value, exists := settings["statusLine"]
	if !exists {
		return false
	}
	line, ok := value.(map[string]any)
	if !ok || line["type"] != "command" {
		return true
	}
	command, _ := line["command"].(string)
	return !isInstalledClaudeStatusline(command)
}

func writeClaudeSettings(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".clawmeter-settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// setupBrowserExtension installs the unpacked browser extension that reads
// Claude resets and API credits, and prints how to load it.
func setupBrowserExtension(dryRun bool) integrationResult {
	const name = "Browser extension"
	dir, err := browserext.Dir()
	if err != nil {
		return integrationResult{Name: name, Status: "error", Detail: err.Error()}
	}
	if dryRun {
		return integrationResult{Name: name, Status: "would change", Detail: "write the extension to " + dir, Changed: true}
	}
	if _, err := browserext.Install(); err != nil {
		return integrationResult{Name: name, Status: "error", Detail: err.Error()}
	}
	detail := "load it in your browser:"
	for i, step := range browserext.Steps(dir) {
		detail += fmt.Sprintf("\n    %d. %s", i+1, step)
	}
	detail += "\n    Several Claude accounts, and more help: " + browserext.SetupURL(dir)
	return integrationResult{Name: name, Status: "installed", Detail: detail, Changed: true}
}

func browserExtensionStatus() integrationResult {
	const name = "Browser extension"
	if at := claudeweb.LastExtensionContact(); !at.IsZero() {
		return integrationResult{Name: name, Status: "connected", Detail: "last reading " + at.Local().Format("Jan 2 15:04")}
	}
	return integrationResult{Name: name, Status: "available", Detail: "run clawmeter setup --browser-extension (reads Claude resets and API credits)"}
}
