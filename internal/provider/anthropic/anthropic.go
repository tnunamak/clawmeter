// Package anthropic implements the Provider interface for Anthropic/Claude.
package anthropic

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tnunamak/clawmeter/internal/claudeweb"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

const (
	usageURL               = "https://api.anthropic.com/api/oauth/usage"
	betaHeader             = "oauth-2025-04-20"
	timeout                = 15 * time.Second
	maxCredentialsFileSize = 1 << 20
)

// usageEndpoint is a variable so tests can point it at a local server.
var usageEndpoint = usageURL

// Provider implements the provider.Provider interface for Anthropic/Claude.
type Provider struct {
	cfg                        config.ProviderConfig
	sessionEnvironmentResolver provider.SessionEnvironmentResolver
	sourceID                   string
	sourceLabel                string
	configDir                  string
	explicitSource             bool
	enrolledSource             bool
	// pinnedNative makes the native source ignore ambient CLAUDE_CONFIG_DIR and
	// CLAUDE_CODE_OAUTH_TOKEN. Set when other sources exist, so the Default
	// label cannot silently resolve to whichever account the shell is set up for.
	pinnedNative     bool
	usagePollSeconds int

	rawMu   sync.Mutex
	lastRaw *provider.RawResponse
}

// LastRawResponse returns the last usage endpoint response, or nil if this
// process made no request (for example during a rate-limit backoff).
func (p *Provider) LastRawResponse() *provider.RawResponse {
	p.rawMu.Lock()
	defer p.rawMu.Unlock()
	return p.lastRaw
}

func (p *Provider) recordRaw(status int, retryAfter, body string) {
	p.rawMu.Lock()
	defer p.rawMu.Unlock()
	p.lastRaw = &provider.RawResponse{Status: status, FetchedAt: time.Now(), RetryAfter: retryAfter, Body: body}
}

func (p *Provider) SetSessionEnvironmentResolver(resolver provider.SessionEnvironmentResolver) {
	p.sessionEnvironmentResolver = resolver
}

// New creates a new Anthropic provider.
func New(cfg config.ProviderConfig) *Provider {
	return &Provider{
		cfg: cfg,
	}
}

// NewNativeSource preserves the legacy Claude credential resolution chain while
// attaching an explicit identity to the compatibility default source.
func NewNativeSource(cfg config.ProviderConfig, source config.SourceConfig) *Provider {
	if strings.TrimSpace(source.Credential.Kind) == "" {
		source.Credential.Kind = "native"
	}
	p, _ := newSource(cfg, source)
	return p
}

func NewSource(cfg config.ProviderConfig, source config.SourceConfig) *Provider {
	p, _ := newSource(cfg, source)
	return p
}

func newSource(cfg config.ProviderConfig, source config.SourceConfig) (*Provider, error) {
	p, err := (&sourceCapability{}).NewSource(cfg, source)
	if err != nil {
		return nil, err
	}
	return p.(*Provider), nil
}

type sourceCapability struct{}

func (*Provider) SourceKinds() []provider.SourceKind { return (sourceCapability{}).SourceKinds() }
func (*Provider) DefaultSource() (config.SourceConfig, bool) {
	return (sourceCapability{}).DefaultSource()
}
func (*Provider) ValidateSource(source config.SourceConfig) error {
	return (sourceCapability{}).ValidateSource(source)
}
func (*Provider) NewSource(cfg config.ProviderConfig, source config.SourceConfig) (provider.Provider, error) {
	return (sourceCapability{}).NewSource(cfg, source)
}

func (sourceCapability) SourceKinds() []provider.SourceKind {
	return []provider.SourceKind{
		{Kind: "native", Summary: "Provider's legacy/default credential route"},
		{Kind: "config-dir", Summary: "Claude Code credential directory; absolute path required", RefUsage: "/absolute/path", RefRequired: true, RefIsPath: true},
	}
}

func (sourceCapability) DefaultSource() (config.SourceConfig, bool) {
	return config.SourceConfig{
		ID: "default", Label: "Default", Credential: config.CredentialRef{Kind: "native"},
	}, true
}

func (sourceCapability) ValidateSource(source config.SourceConfig) error {
	kind := strings.TrimSpace(source.Credential.Kind)
	switch kind {
	case "native":
		if strings.TrimSpace(source.ID) != "default" || strings.TrimSpace(source.Credential.Ref) != "" {
			return fmt.Errorf("provider %q source %q cannot use native credentials", "claude", source.ID)
		}
	case "config-dir":
		ref := strings.TrimSpace(source.Credential.Ref)
		if ref == "" {
			return fmt.Errorf("provider %q source %q has empty config directory", "claude", source.ID)
		}
		if !filepath.IsAbs(ref) {
			return fmt.Errorf("provider %q source %q has relative config directory", "claude", source.ID)
		}
	default:
		return fmt.Errorf("provider %q source %q has unsupported credential kind %q", "claude", source.ID, kind)
	}
	return nil
}

func (sourceCapability) NewSource(cfg config.ProviderConfig, source config.SourceConfig) (provider.Provider, error) {
	if err := (sourceCapability{}).ValidateSource(source); err != nil {
		return nil, err
	}
	p := &Provider{cfg: cfg, sourceID: strings.TrimSpace(source.ID), sourceLabel: strings.TrimSpace(source.Label), enrolledSource: true}
	if source.Credential.Kind == "config-dir" {
		p.configDir = strings.TrimSpace(source.Credential.Ref)
		p.explicitSource = true
	} else if len(cfg.Sources) > 1 {
		p.pinnedNative = true
	}
	return p, nil
}

func (p *Provider) SourceID() string {
	if p.sourceID == "" {
		return "default"
	}
	return p.sourceID
}
func (p *Provider) SourceLabel() string    { return p.sourceLabel }
func (p *Provider) IsEnrolledSource() bool { return p.enrolledSource }
func (p *Provider) SourceRevision() string {
	if p.pinnedNative {
		// Pinned Default reads the first of a configured token, the macOS
		// Keychain and ~/.claude. Each route has its own revision, so a
		// process on one route never accepts a reading written on another,
		// and none matches the ambient route's (possibly another account).
		switch {
		case p.cfg.OAuthToken != "":
			return "native-pinned-token-" + provider.CredentialSourceRevision("claude-config-token", p.cfg.OAuthToken)
		case keychainFirst:
			return "native-pinned-keychain-" + credentialsFileRevision(homeCredentialsDir())
		default:
			return "native-pinned-" + credentialsFileRevision(homeCredentialsDir())
		}
	}
	if !p.explicitSource {
		return ""
	}
	return credentialsFileRevision(p.configDir)
}

// AccountBound reports whether SourceRevision identifies the login this
// source reads: a chosen config directory's file, or pinned Default's
// configured token or ~/.claude file. A Keychain login cannot be
// fingerprinted without reading it, and the ambient route has no revision.
func (p *Provider) AccountBound() bool {
	if p.explicitSource {
		return true
	}
	return p.pinnedNative && (p.cfg.OAuthToken != "" || !keychainFirst)
}

// keychainFirst is whether the Keychain is read before ~/.claude.
var keychainFirst = runtime.GOOS == "darwin"

// credentialsFileRevision fingerprints the Claude login in configDir's
// credentials file: its resolved path and a one-way hash of the login as
// readCredentials decodes it, so a file whose decoded token changes gets a
// new revision. It is read separately from the fetch, so it does not prove
// which token an in-flight request used. Claude Code rewrites the same file whenever it
// renews the token of one of its MCP servers, often several times an hour;
// those rewrites leave the Claude login, and so this revision, unchanged. A
// renewed or replaced Claude login changes it. An unreadable login gets a
// separate, opaque revision based on the file's metadata, never its contents.
func credentialsFileRevision(configDir string) string {
	path := filepath.Join(configDir, ".credentials.json")
	canonical, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = resolved
	}
	if creds, err := readCredentialsPath(canonical, configDir); err == nil && creds.ClaudeAiOauth.AccessToken != "" {
		if login, err := json.Marshal(creds.ClaudeAiOauth); err == nil {
			return fmt.Sprintf("%x", sha256.Sum256(append([]byte(canonical+"\x00login\x00"), login...)))
		}
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(canonical+"\x00unavailable")))
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00unusable\x00%d\x00%d\x00%o", canonical, info.Size(), info.ModTime().UnixNano(), info.Mode()))))
}

// ClaudeOrganizationUUID returns the organization Claude Code recorded for
// this profile (oauthAccount.organizationUuid in its .claude.json), or "".
// Extension reset readings use it to file results under the matching source.
func (p *Provider) ClaudeOrganizationUUID() string {
	// A token override can belong to any account, and nothing local records
	// its organization, so it can't receive browser reset results.
	if p.usesTokenOverride() {
		return ""
	}
	var paths []string
	switch {
	case p.explicitSource:
		paths = []string{filepath.Join(p.configDir, ".claude.json")}
		// Claude Code keeps the default profile's record at ~/.claude.json,
		// beside ~/.claude rather than inside it.
		if home, err := os.UserHomeDir(); err == nil && provider.CanonicalPath(p.configDir) == provider.CanonicalPath(filepath.Join(home, ".claude")) {
			paths = append([]string{filepath.Join(home, ".claude.json")}, paths...)
		}
	case !p.pinnedNative && strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")) != "":
		paths = []string{filepath.Join(strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")), ".claude.json")}
	default:
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		paths = []string{filepath.Join(home, ".claude.json"), filepath.Join(home, ".claude", ".claude.json")}
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var profile struct {
			OAuthAccount struct {
				OrganizationUUID string `json:"organizationUuid"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(data, &profile) != nil {
			continue
		}
		if org := strings.TrimSpace(profile.OAuthAccount.OrganizationUUID); org != "" {
			return org
		}
	}
	return ""
}

// CredentialRoute names the config dir this source reads, so a repointed
// source, or the native Default under another CLAUDE_CONFIG_DIR, keeps its own
// rate-limit backoff. Unlike SourceRevision it ignores a renewed Claude login, so
// a token refresh does not end a backoff.
func (p *Provider) CredentialRoute() string {
	switch {
	case p.explicitSource:
		return "config-dir\x00" + provider.CanonicalPath(p.configDir)
	case p.pinnedNative:
		return "native-pinned\x00" + provider.CanonicalPath(homeCredentialsDir())
	default:
		return "native\x00" + provider.CanonicalPath(legacyCredentialsDir())
	}
}

// Name returns the provider identifier.
func (p *Provider) Name() string {
	return "claude"
}

// DisplayName returns the human-readable name.
func (p *Provider) DisplayName() string {
	return "Claude"
}

// Description returns a short human-readable description.
func (p *Provider) Description() string {
	return "Anthropic Claude (via Claude Code credentials)"
}

// DashboardURL returns the web dashboard URL.
func (p *Provider) DashboardURL() string {
	return "https://claude.ai/settings/usage"
}

// IsConfigured returns true if credentials are available.
func (p *Provider) IsConfigured() bool {
	_, err := p.readCredentials()
	return err == nil
}

// FetchUsage retrieves usage data from Anthropic's API.
func (p *Provider) FetchUsage(ctx context.Context) (*provider.UsageData, error) {
	creds, err := p.readCredentials()
	if err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	}

	if creds.IsExpired() {
		if fresh := p.renewLogin(ctx, creds); fresh != nil {
			creds = fresh
		} else {
			return p.expiredUsage(), nil
		}
	}

	p.rawMu.Lock()
	p.lastRaw = nil
	p.rawMu.Unlock()
	return p.limitedUsage(ctx, creds, func() (*provider.UsageData, error) {
		return p.fetchUsageEndpoint(ctx, creds)
	})
}

func (p *Provider) fetchUsageEndpoint(ctx context.Context, creds *Credentials) (*provider.UsageData, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", usageEndpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+creds.AccessToken())
	req.Header.Set("anthropic-beta", betaHeader)

	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	duetOrg, duetLogin := p.ClaudeOrganizationUUID(), p.SourceRevision()
	requestedAt := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	// A truncated/error body must not discard a 429's Retry-After.
	if err != nil {
		if limit := provider.RateLimitFromResponse(resp); limit != nil {
			p.recordRaw(resp.StatusCode, resp.Header.Get("Retry-After"), "")
			return nil, limit
		}
		return nil, fmt.Errorf("read response: %w", err)
	}
	p.recordRaw(resp.StatusCode, resp.Header.Get("Retry-After"), string(body))

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized {
			return p.expiredUsage(), nil
		}
		if err := provider.RateLimitFromResponse(resp); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("API returned %d", resp.StatusCode)
	}

	var apiResp usageResponse
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	data := &provider.UsageData{
		Provider: p.Name(), SourceID: p.SourceID(), SourceLabel: p.SourceLabel(),
		FetchedAt: time.Now(),
		Windows:   make([]provider.UsageWindow, 0),
	}

	// Note when Anthropic fills in the Duet bonus here, for the account this
	// login and profile named on both sides of the request. It is shown,
	// never used to allow Duet work.
	if duetOrg != "" && p.ClaudeOrganizationUUID() == duetOrg && p.SourceRevision() == duetLogin {
		_ = claudeweb.RecordOAuthDuet(provider.SourceKey(p), duetOrg, apiResp.MapleSundial, requestedAt)
	}

	if grant := apiResp.IguanaNecktie; grant != nil {
		used, limit, pct := provider.CreditAmount(grant.UsedDollars), provider.CreditAmount(grant.LimitDollars), provider.CreditAmount(grant.Utilization)
		if used != nil || limit != nil || pct != nil {
			data.CreditGrants = append(data.CreditGrants, provider.UsageCreditGrant{
				Name: "cloud_sessions", DisplayName: "Cloud session credits",
				Scope: "cloud_sessions", Currency: "USD", Used: used, Limit: limit,
				Utilization: pct, ExpiresAt: grant.ResetsAt,
			})
		}
	}
	if apiResp.usageUnavailable() {
		data.Error = "usage unavailable"
		return data, nil
	}
	addUsageWindows(data, apiResp)
	for i := range data.Windows {
		// The response may have been in flight when a local hook observed
		// this same window. The request start is the conservative stamp.
		data.Windows[i].ObservedAt = requestedAt.UTC()
		data.Windows[i].ObservationSource = "api"
	}

	// Extra usage (overage) — only show if enabled
	if apiResp.ExtraUsage != nil && apiResp.ExtraUsage.IsEnabled {
		utilization, ok := apiResp.ExtraUsage.utilization()
		if ok {
			data.Windows = append(data.Windows, provider.UsageWindow{
				Name:        "extra",
				Length:      30 * 24 * time.Hour,
				DisplayName: "Extra usage",
				Utilization: utilization,
				Used:        cents(apiResp.ExtraUsage.UsedCredits),
				Limit:       cents(apiResp.ExtraUsage.MonthlyLimit),
				Currency:    apiResp.ExtraUsage.currency(),
			})
		}
	}
	if len(data.Windows) == 0 && len(data.CreditGrants) == 0 {
		data.Error = "no complete usage data"
	}

	return data, nil
}

func addUsageWindows(data *provider.UsageData, apiResp usageResponse) {
	seen := make(map[string]bool)
	type namedWindow struct {
		name, display string
		w             *usageWindow
	}
	for _, nw := range []namedWindow{
		{"5h", "5 hours", apiResp.FiveHour},
		{"7d All", "7 days (all models)", apiResp.SevenDay},
		{"7d OAuth", "7 days (OAuth apps)", apiResp.SevenDayOAuthApps},
		{"7d Opus", "7 days (Opus)", apiResp.SevenDayOpus},
		{"7d Sonnet", "7 days (Sonnet)", apiResp.SevenDaySonnet},
	} {
		if nw.w != nil && validUtilization(nw.w.Utilization) && !nw.w.ResetsAt.IsZero() {
			data.Windows = append(data.Windows, provider.UsageWindow{
				Name:        nw.name,
				Length:      provider.WindowLengthFromName(nw.name),
				DisplayName: nw.display,
				Utilization: *nw.w.Utilization,
				ResetsAt:    nw.w.ResetsAt,
			})
			seen[nw.name] = true
		}
	}
	addLimitWindows(data, apiResp.Limits, seen)
}

func addLimitWindows(data *provider.UsageData, limits []usageLimit, seen map[string]bool) {
	for _, limit := range limits {
		name, display, ok := limitWindowName(limit)
		if !ok || seen[name] || !validUtilization(limit.Percent) || limit.ResetsAt.IsZero() {
			continue
		}
		data.Windows = append(data.Windows, provider.UsageWindow{
			Name:        name,
			Length:      provider.WindowLengthFromName(name),
			DisplayName: display,
			Utilization: *limit.Percent,
			ResetsAt:    limit.ResetsAt,
		})
		seen[name] = true
	}
}

func limitWindowName(limit usageLimit) (string, string, bool) {
	switch limit.Kind {
	case "session":
		return "5h", "5 hours", true
	case "weekly_all":
		return "7d All", "7 days (all models)", true
	case "weekly_scoped":
		if limit.Scope == nil || limit.Scope.Model == nil || strings.TrimSpace(limit.Scope.Model.DisplayName) == "" {
			return "", "", false
		}
		modelName := strings.TrimSpace(limit.Scope.Model.DisplayName)
		return "7d " + modelName, "7 days (" + modelName + ")", true
	default:
		return "", "", false
	}
}

// Credentials holds OAuth credentials for Anthropic.
type Credentials struct {
	ClaudeAiOauth struct {
		AccessToken      string   `json:"accessToken"`
		RefreshToken     string   `json:"refreshToken"`
		ExpiresAt        int64    `json:"expiresAt"`
		Scopes           []string `json:"scopes"`
		SubscriptionType string   `json:"subscriptionType"`
		RateLimitTier    string   `json:"rateLimitTier"`
	} `json:"claudeAiOauth"`

	tokenOnly     string // set when credentials come from env var or raw keychain value
	readPath      string
	readConfigDir string
	fromKeychain  bool
}

// AccessToken returns the OAuth access token.
func (c *Credentials) AccessToken() string {
	if c.tokenOnly != "" {
		return c.tokenOnly
	}
	return c.ClaudeAiOauth.AccessToken
}

// IsExpired checks if the token is expired.
func (c *Credentials) IsExpired() bool {
	if c.tokenOnly != "" {
		return false // can't check expiry for raw tokens
	}
	return renewalNow().UnixMilli() >= c.ClaudeAiOauth.ExpiresAt
}

// usesTokenOverride reports whether readCredentials would use a bare OAuth
// token from config or the environment instead of a Claude profile.
func (p *Provider) usesTokenOverride() bool {
	if p.explicitSource {
		return false
	}
	if p.cfg.OAuthToken != "" {
		return true
	}
	if p.pinnedNative {
		return false
	}
	if p.sessionEnvironmentResolver != nil {
		values := p.sessionEnvironmentResolver.ResolveSessionEnvironment(provider.SessionEnvironmentRequest{
			EnvNames: []string{"CLAUDE_CODE_OAUTH_TOKEN"}, AllowSessionEnvironmentFallback: true,
		})
		return values["CLAUDE_CODE_OAUTH_TOKEN"] != ""
	}
	return os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != ""
}

// readCredentials tries multiple sources to find credentials.
func (p *Provider) readCredentials() (*Credentials, error) {
	if p.explicitSource {
		return p.readCredentialsFile(p.configDir)
	}
	// 1. Config file (explicit OAuth token)
	if p.cfg.OAuthToken != "" {
		return &Credentials{tokenOnly: p.cfg.OAuthToken}, nil
	}

	// 2. Environment variable (for backward compatibility). Skipped for a
	// pinned native source: the ambient token belongs to whichever account
	// the calling shell is set up for, not necessarily the Default one.
	if p.pinnedNative {
		// fall through to keychain / ~/.claude
	} else if p.sessionEnvironmentResolver != nil {
		values := p.sessionEnvironmentResolver.ResolveSessionEnvironment(provider.SessionEnvironmentRequest{
			EnvNames: []string{"CLAUDE_CODE_OAUTH_TOKEN"}, AllowSessionEnvironmentFallback: true,
		})
		if token := values["CLAUDE_CODE_OAUTH_TOKEN"]; token != "" {
			return &Credentials{tokenOnly: token}, nil
		}
	} else if token := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); token != "" {
		return &Credentials{tokenOnly: token}, nil
	}

	// 3. macOS Keychain
	if runtime.GOOS == "darwin" {
		if creds, err := p.readKeychain(); err == nil {
			return creds, nil
		}
	}

	// 4. Credentials file (Linux/Claude Code default)
	if p.pinnedNative {
		return p.readCredentialsFile(homeCredentialsDir())
	}
	return p.readCredentialsFile(legacyCredentialsDir())
}

// homeCredentialsDir is Claude Code's default config directory, ignoring
// CLAUDE_CONFIG_DIR.
func homeCredentialsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".claude")
	}
	return filepath.Join(home, ".claude")
}

// keychainRead is a variable so tests never touch the real macOS Keychain.
var keychainRead = func() ([]byte, error) {
	return exec.Command("security", "find-generic-password",
		"-s", "Claude Code-credentials", "-w").Output()
}

func (p *Provider) readKeychain() (*Credentials, error) {
	out, err := keychainRead()
	if err != nil {
		return nil, fmt.Errorf("keychain: %w", err)
	}
	data := strings.TrimSpace(string(out))
	if data == "" {
		return nil, fmt.Errorf("keychain: empty value")
	}
	var creds Credentials
	if err := json.Unmarshal([]byte(data), &creds); err != nil {
		// Might be a raw token string
		return &Credentials{tokenOnly: data}, nil
	}
	creds.fromKeychain = true
	return &creds, nil
}

func (p *Provider) readCredentialsFile(configDir string) (*Credentials, error) {
	path := filepath.Join(configDir, ".credentials.json")
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if absolute, err := filepath.Abs(configDir); err == nil {
		configDir = absolute
	}
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	return readCredentialsPath(path, configDir)
}

var errCredentialsFileUnavailable = errors.New("read credentials: credentials file unavailable")

func acceptableCredentialsFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Size() <= maxCredentialsFileSize
}

func readCredentialsPath(path, configDir string) (*Credentials, error) {
	// Reject non-files before opening, then check the actual descriptor in case
	// the path changed. Cap the read itself as a regular file can grow after stat.
	info, err := os.Stat(path)
	if err != nil || !acceptableCredentialsFile(info) {
		return nil, errCredentialsFileUnavailable
	}
	file, err := openCredentialsFile(path)
	if err != nil {
		return nil, errCredentialsFileUnavailable
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !acceptableCredentialsFile(info) {
		return nil, errCredentialsFileUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(file, maxCredentialsFileSize+1))
	if err != nil || len(data) > maxCredentialsFileSize {
		return nil, errCredentialsFileUnavailable
	}
	var creds Credentials
	if err := json.Unmarshal(data, &creds); err != nil {
		return nil, fmt.Errorf("parse credentials: credentials file invalid")
	}
	creds.readPath = path
	creds.readConfigDir = configDir
	return &creds, nil
}

func legacyCredentialsDir() string {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".claude")
	}
	return filepath.Join(home, ".claude")
}

// Internal API response types.
type usageResponse struct {
	FiveHour          *usageWindow      `json:"five_hour,omitempty"`
	SevenDay          *usageWindow      `json:"seven_day,omitempty"`
	SevenDayOAuthApps *usageWindow      `json:"seven_day_oauth_apps,omitempty"`
	SevenDayOpus      *usageWindow      `json:"seven_day_opus,omitempty"`
	SevenDaySonnet    *usageWindow      `json:"seven_day_sonnet,omitempty"`
	IguanaNecktie     *cloudCreditGrant `json:"iguana_necktie,omitempty"`
	ExtraUsage        *extraUsageWindow `json:"extra_usage,omitempty"`
	Limits            []usageLimit      `json:"limits,omitempty"`
	// MapleSundial is the Claude Duet weekly bonus. It is null for every
	// account as of 2026-12-07; see claudeweb.RecordOAuthDuet.
	MapleSundial json.RawMessage `json:"maple_sundial,omitempty"`
}

func (r usageResponse) usageUnavailable() bool {
	return r.FiveHour != nil &&
		r.SevenDay != nil &&
		validUtilization(r.FiveHour.Utilization) &&
		validUtilization(r.SevenDay.Utilization) &&
		*r.FiveHour.Utilization == 0 &&
		*r.SevenDay.Utilization == 0 &&
		hasResetlessModelWindow(r)
}

func hasResetlessModelWindow(r usageResponse) bool {
	for _, w := range []*usageWindow{
		r.SevenDayOAuthApps,
		r.SevenDayOpus,
		r.SevenDaySonnet,
	} {
		if w != nil && w.ResetsAt.IsZero() {
			return true
		}
	}
	return false
}

type usageWindow struct {
	Utilization *float64  `json:"utilization"`
	ResetsAt    time.Time `json:"resets_at"`
}

// Anthropic's wire field is called resets_at, but this one-time credit
// expires. The promotion is separate from the normal session/weekly limits.
type cloudCreditGrant struct {
	Utilization  *float64  `json:"utilization"`
	UsedDollars  *float64  `json:"used_dollars"`
	LimitDollars *float64  `json:"limit_dollars"`
	ResetsAt     time.Time `json:"resets_at"`
}

type usageLimit struct {
	Kind     string           `json:"kind"`
	Percent  *float64         `json:"percent"`
	ResetsAt time.Time        `json:"resets_at"`
	Scope    *usageLimitScope `json:"scope"`
}

type usageLimitScope struct {
	Model *usageLimitModelScope `json:"model"`
}

type usageLimitModelScope struct {
	DisplayName string `json:"display_name"`
}

type extraUsageWindow struct {
	IsEnabled    bool     `json:"is_enabled"`
	MonthlyLimit *float64 `json:"monthly_limit"`
	UsedCredits  *float64 `json:"used_credits"`
	Utilization  *float64 `json:"utilization"`
	Currency     string   `json:"currency"`
}

func validUtilization(percent *float64) bool {
	return percent != nil && *percent >= 0 && *percent <= 100
}

// utilization returns the extra-usage percent. Anthropic documents it as a
// whole percent for the bearer's own monthly cap. When spend exceeds the cap the
// real ratio is reported (above 100), not hidden.
func (w extraUsageWindow) utilization() (float64, bool) {
	computed, hasComputed := 0.0, false
	if w.MonthlyLimit != nil && w.UsedCredits != nil && *w.MonthlyLimit > 0 && *w.UsedCredits >= 0 {
		computed, hasComputed = *w.UsedCredits / *w.MonthlyLimit * 100, true
	}
	if hasComputed && computed > 100 {
		return computed, true
	}
	if validUtilization(w.Utilization) {
		return *w.Utilization, true
	}
	return computed, hasComputed
}

// currency returns the upper-case ISO currency, defaulting to USD when the
// API omits it (the only currency Anthropic documents for this field).
func (w extraUsageWindow) currency() string {
	if c := strings.ToUpper(strings.TrimSpace(w.Currency)); c != "" {
		return c
	}
	return "USD"
}

// cents reads an extra_usage amount. The API contract gives these fields in
// cents already; do not scale them.
func cents(value *float64) int {
	if value == nil || *value <= 0 {
		return 0
	}
	return int(math.Round(*value))
}

// Register registers the Anthropic provider with the registry.
func Register(registry *provider.Registry, cfg *config.Config) error {
	providerCfg, _ := cfg.GetProvider("claude")
	return provider.RegisterConfigured(registry, providerCfg, New(providerCfg))
}

var _ provider.SourceCapability = (*Provider)(nil)
