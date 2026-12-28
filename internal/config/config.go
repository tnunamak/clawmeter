// Package config handles configuration for multiple providers.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// MinimumPollIntervalSeconds bounds automatic tray polling. Manual refreshes
// remain available when the user needs an immediate reading.
const MinimumPollIntervalSeconds = 300

// MaximumPollIntervalSeconds is one day. A longer interval is a typing error:
// the tray would stop refreshing without a word.
const MaximumPollIntervalSeconds = 86400

// ReadingSlack is operational slack on top of two poll intervals. It covers the
// poll's network deadline, the tray's scheduling jitter, and the gap between a
// fetch and its observation. It is not a guarantee: a suspended machine can
// exceed it, and then the reading is reported stale.
const ReadingSlack = time.Minute

// ReadingMaxAge is the age past which a reading is no longer fresh: the hub
// stops serving it as current and the view stops calling it fresh. Two poll
// intervals tolerate one missed poll.
func ReadingMaxAge(pollSeconds int) time.Duration {
	return 2*PollInterval(pollSeconds) + ReadingSlack
}

// PollInterval is how often the tray polls for a configured number of
// seconds, which is never below the minimum.
func PollInterval(seconds int) time.Duration {
	if seconds < MinimumPollIntervalSeconds {
		seconds = MinimumPollIntervalSeconds
	}
	// Leave room for two intervals and the slack in ReadingMaxAge.
	const maxSeconds = (((1 << 63) - 1) - int64(ReadingSlack)) / 2 / int64(time.Second)
	if int64(seconds) > maxSeconds {
		return time.Duration(maxSeconds) * time.Second
	}
	return time.Duration(seconds) * time.Second
}

// Config holds the application configuration.
type Config struct {
	ProviderKeysVersion int `yaml:"provider_keys_version,omitempty"`

	// Providers configuration - keys are provider names (claude, openai, etc.)
	Providers map[string]ProviderConfig `yaml:"providers,omitempty"`

	// Global settings
	Settings GlobalSettings `yaml:"settings,omitempty"`
}

// ProviderConfig holds configuration for a single provider.
type ProviderConfig struct {
	// Enabled determines if this provider is active
	Enabled bool `yaml:"enabled"`

	// APIKey for services that use API key authentication
	APIKey string `yaml:"api_key,omitempty"`

	// OAuthToken for services that use OAuth
	OAuthToken string `yaml:"oauth_token,omitempty"`

	// Extra holds provider-specific configuration
	Extra map[string]interface{} `yaml:"extra,omitempty"`

	// Sources are explicit credential or quota-observation routes. They are
	// displayed independently; Clawmeter never infers that their quotas combine.
	// The credential reference is opaque to the core and interpreted by the
	// provider adapter that owns it.
	Sources []SourceConfig `yaml:"sources,omitempty"`
}

type CredentialRef struct {
	Kind string `yaml:"kind"`
	Ref  string `yaml:"ref,omitempty"`
}

type SourceConfig struct {
	ID         string        `yaml:"id"`
	Label      string        `yaml:"label,omitempty"`
	Enabled    *bool         `yaml:"enabled,omitempty"`
	Credential CredentialRef `yaml:"credential"`
}

// SourceValidator applies provider-owned selector rules without coupling the
// neutral config package to provider implementations.
type SourceValidator func(family string, sources []SourceConfig) error

func (s SourceConfig) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

func Bool(value bool) *bool { return &value }

var sourceIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

var sensitiveMetadataPrefixes = []string{
	"akia", "asia", "aiza", "eyj", "ghp_", "github_pat_", "glpat-",
	"sk-", "sk_", "sk-ant-", "xoxb-", "xoxp-", "xoxa-", "xoxr-", "ya29.",
}

func looksSensitiveMetadata(value string) bool {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	for _, prefix := range sensitiveMetadataPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	if strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return false
	}
	compact := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, value)
	if len(compact) < 24 {
		return false
	}
	hasLetter, hasDigit := false, false
	for _, r := range compact {
		hasLetter = hasLetter || unicode.IsLetter(r)
		hasDigit = hasDigit || unicode.IsDigit(r)
	}
	return hasLetter && hasDigit
}

func (c *Config) ValidateSources(validators ...SourceValidator) error {
	for family, pc := range c.Providers {
		if len(pc.Sources) == 0 {
			continue
		}
		seenIDs := map[string]bool{}
		seenRefs := map[string]bool{}
		for _, source := range pc.Sources {
			id := strings.TrimSpace(source.ID)
			if !sourceIDPattern.MatchString(id) || id != strings.ToLower(id) || looksSensitiveMetadata(id) {
				return fmt.Errorf("provider %q has an invalid source id", family)
			}
			if seenIDs[id] {
				return fmt.Errorf("provider %q has duplicate source id %q", family, id)
			}
			seenIDs[id] = true
			label := strings.TrimSpace(source.Label)
			if source.Label != label || utf8.RuneCountInString(label) > 40 || strings.ContainsAny(label, "/\\@:=\r\n\t") || strings.IndexFunc(label, unicode.IsControl) >= 0 || looksSensitiveMetadata(label) {
				return fmt.Errorf("provider %q source %q has an unsafe display label", family, id)
			}
			kind := strings.TrimSpace(source.Credential.Kind)
			if kind == "" {
				return fmt.Errorf("provider %q source %q has empty credential kind", family, id)
			}
			ref := strings.TrimSpace(source.Credential.Ref)
			if ref != "" {
				if looksSensitiveMetadata(ref) && !filepath.IsAbs(ref) && !strings.ContainsAny(ref, `/\\`) {
					return fmt.Errorf("provider %q source %q has unsafe credential reference", family, id)
				}
				canonical := ref
				if filepath.IsAbs(ref) {
					canonical = filepath.Clean(ref)
					if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
						canonical = resolved
					}
				}
				if seenRefs[canonical] {
					return fmt.Errorf("provider %q has duplicate credential reference", family)
				}
				seenRefs[canonical] = true
			}
		}
		for _, validator := range validators {
			if validator != nil {
				if err := validator(family, pc.Sources); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// GlobalSettings holds application-wide settings.
type GlobalSettings struct {
	// PollInterval for the tray (in seconds)
	PollInterval int `yaml:"poll_interval,omitempty"`

	// CheckForUpdates controls automatic GitHub release checks from the tray.
	CheckForUpdates *bool `yaml:"check_for_updates,omitempty"`

	// NotificationThresholds for usage warnings
	NotificationThresholds NotificationConfig `yaml:"notification_thresholds"`

	// CodexResetAnnouncements opts into reading the third-party
	// codex-resets.com feed. Off by default; when off, no request is made.
	CodexResetAnnouncements bool `yaml:"codex_reset_announcements,omitempty"`

	// NotifyQuotaAvailable opts into a desktop notification when an account
	// the tray saw run out has quota again. Off by default.
	NotifyQuotaAvailable bool `yaml:"notify_quota_available,omitempty"`

	// UsageHistory controls local quota history. Nil keeps the default on.
	UsageHistory *bool `yaml:"usage_history,omitempty"`
}

// ShouldRecordUsageHistory reports whether local quota history is enabled.
func (s GlobalSettings) ShouldRecordUsageHistory() bool {
	return s.UsageHistory == nil || *s.UsageHistory
}

// NotificationConfig holds notification settings.
type NotificationConfig struct {
	Warning  float64 `yaml:"warning"`  // Default: 80%; persist explicit zero.
	Critical float64 `yaml:"critical"` // Default: 95%; persist explicit zero.
}

// DefaultConfig returns a default configuration.
func DefaultConfig() *Config {
	return &Config{
		Providers: make(map[string]ProviderConfig),
		Settings: GlobalSettings{
			PollInterval: MinimumPollIntervalSeconds,
			NotificationThresholds: NotificationConfig{
				Warning:  80,
				Critical: 95,
			},
		},
	}
}

// GetProvider returns the config for a specific provider.
func (c *Config) GetProvider(name string) (ProviderConfig, bool) {
	pc, ok := c.Providers[name]
	return pc, ok
}

// IsProviderDisabled reports whether the user has explicitly turned this
// provider off. Providers with no config entry are treated as auto-enabled
// (so detected credentials work without manual setup).
func (c *Config) IsProviderDisabled(name string) bool {
	pc, ok := c.Providers[name]
	if !ok {
		return false
	}
	return !pc.Enabled
}

// IsProviderExplicitlyEnabled reports whether the user has explicitly opted a
// provider into polling in config.
func (c *Config) IsProviderExplicitlyEnabled(name string) bool {
	pc, ok := c.Providers[name]
	return ok && pc.Enabled
}

// configPath returns the canonical path to the config file: the
// platform-appropriate user config dir, plus clawmeter/config.yaml.
//
// On Linux this is $XDG_CONFIG_HOME/clawmeter/config.yaml (typically
// ~/.config/clawmeter/config.yaml); on macOS it is
// ~/Library/Application Support/clawmeter/config.yaml; on Windows it is
// %APPDATA%\clawmeter\config.yaml.
// ShouldCheckForUpdates reports whether automatic GitHub release checks are enabled.
func (c *Config) ShouldCheckForUpdates() bool {
	return c.Settings.CheckForUpdates == nil || *c.Settings.CheckForUpdates
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("user config dir: %w", err)
	}
	return filepath.Join(dir, "clawmeter", "config.yaml"), nil
}

// legacyConfigPath returns the path clawmeter used before it adopted the
// platform-native config dir: ~/.config/clawmeter/config.yaml on every OS.
// On Linux this is identical to configPath(); on macOS/Windows it is not,
// and Load() migrates one-time.
func legacyConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("home dir: %w", err)
	}
	return filepath.Join(home, ".config", "clawmeter", "config.yaml"), nil
}

// Load reads configuration from the config file.
// Returns default config if file doesn't exist.
//
// If the canonical path is missing but the legacy path
// (~/.config/clawmeter/config.yaml) is present and differs, Load migrates
// by copying the legacy file to the canonical path. The legacy file is
// left in place so a rollback to an older binary still works.
func Load(validators ...SourceValidator) (*Config, error) {
	return load(true, validators...)
}

// LoadReadOnly resolves the same configuration without migrating files.
func LoadReadOnly(validators ...SourceValidator) (*Config, error) {
	return load(false, validators...)
}

func load(migrate bool, validators ...SourceValidator) (*Config, error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}

	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if !migrate {
			if legacy, err := legacyConfigPath(); err == nil {
				path = legacy
			}
		} else if migrated, mErr := migrateLegacyConfig(path); mErr != nil {
			fmt.Fprintf(os.Stderr, "clawmeter: legacy config migration failed: %v\n", mErr)
		} else if migrated {
			fmt.Fprintf(os.Stderr, "clawmeter: migrated config to %s\n", path)
		}
	}

	cfg := DefaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("read config: %w", err)
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]ProviderConfig)
	}
	// Unversioned files predate the distinct OpenCode account key unless both
	// OpenCode entries already make the intent explicit. Save stamps the new layout.
	if cfg.ProviderKeysVersion == 0 {
		legacy, hasLegacy := cfg.Providers["opencode"]
		_, hasFree := cfg.Providers["opencode_free"]
		if hasLegacy && !hasFree {
			cfg.Providers["opencode_free"] = legacy
			delete(cfg.Providers, "opencode")
		}
	}
	if err := cfg.ValidateSources(validators...); err != nil {
		return nil, fmt.Errorf("check config %s: %w", path, err)
	}

	return cfg, nil
}

// migrateLegacyConfig copies the legacy config to the canonical path when
// the latter is absent and the two differ. Returns (true, nil) when a copy
// was performed, (false, nil) when no migration was needed, and
// (false, err) when migration was attempted but failed.
func migrateLegacyConfig(canonical string) (bool, error) {
	legacy, err := legacyConfigPath()
	if err != nil {
		return false, err
	}
	if legacy == canonical {
		return false, nil
	}
	data, err := os.ReadFile(legacy)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("read legacy config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(canonical), 0o755); err != nil {
		return false, fmt.Errorf("create config dir: %w", err)
	}
	if err := os.WriteFile(canonical, data, 0o600); err != nil {
		return false, fmt.Errorf("write canonical config: %w", err)
	}
	return true, nil
}

// Save writes configuration to the config file.
func (c *Config) Save(validators ...SourceValidator) error {
	if err := c.ValidateSources(validators...); err != nil {
		return err
	}
	path, err := configPath()
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	persisted := *c
	if persisted.ProviderKeysVersion < 1 {
		persisted.ProviderKeysVersion = 1
	}
	data, err := yaml.Marshal(&persisted)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return fmt.Errorf("create temporary config: %w", err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("set config permissions: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}

	return nil
}

// EnsureProvider creates or updates a provider config.
func (c *Config) EnsureProvider(name string, enabled bool) ProviderConfig {
	if c.Providers == nil {
		c.Providers = make(map[string]ProviderConfig)
	}
	pc, exists := c.Providers[name]
	if !exists {
		pc = ProviderConfig{}
	}
	pc.Enabled = enabled
	c.Providers[name] = pc
	return pc
}

// SetProviderEnabled loads the saved config, turns one provider on or off and
// saves it. `clawmeter providers enable|disable` and the tray both use it. It
// returns the saved config.
func SetProviderEnabled(name string, enabled bool, validators ...SourceValidator) (*Config, error) {
	var cfg *Config
	err := Update(func(latest *Config) error {
		latest.EnsureProvider(name, enabled)
		cfg = latest
		return nil
	}, validators...)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}
