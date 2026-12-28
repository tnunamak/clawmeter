// Package provider defines the interface and types for AI service providers.
package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tnunamak/clawmeter/internal/config"
)

// Provider is the interface that all AI service providers must implement.
type Provider interface {
	// Name returns the unique identifier for this provider (e.g., "claude", "openai")
	Name() string

	// DisplayName returns the human-readable name (e.g., "Claude", "OpenAI")
	DisplayName() string

	// Description returns a short human-readable description of the provider
	Description() string

	// DashboardURL returns the URL to the provider's web dashboard
	DashboardURL() string

	// IsConfigured returns true if this provider has valid credentials/config
	IsConfigured() bool

	// FetchUsage retrieves current usage data from the provider's API
	FetchUsage(ctx context.Context) (*UsageData, error)
}

// UsageSource is an optional capability implemented by providers with an
// explicitly enrolled source instance. Existing providers are the legacy
// default source and need not implement it.
type UsageSource interface {
	SourceID() string
	SourceLabel() string
}

// ProviderFamilyCapability lets an implementation-only source inherit the
// user's enablement policy from its public provider family.
type ProviderFamilyCapability interface{ ProviderFamily() string }

func FamilyName(p Provider) string {
	if family, ok := p.(ProviderFamilyCapability); ok && strings.TrimSpace(family.ProviderFamily()) != "" {
		return strings.TrimSpace(family.ProviderFamily())
	}
	return p.Name()
}

// SourceRevision is an optional non-secret identity of the credential source.
type SourceRevisionCapability interface{ SourceRevision() string }

// AccountBoundCapability marks a source whose SourceRevision changes whenever
// the login it reads could belong to another account. A reader that only sees
// cached readings, such as the T3 hub, serves only these sources.
type AccountBoundCapability interface{ AccountBound() bool }

// IsAccountBound reports whether p declares AccountBoundCapability.
func IsAccountBound(p Provider) bool {
	source, ok := p.(AccountBoundCapability)
	return ok && source.AccountBound()
}

// AccountIdentity names the login a source reads, as its provider reports it.
// A consumer such as T3 matches it with its own logins, so it must come from
// the same credential as the source's readings.
type AccountIdentity struct {
	Email string
	// WorkspaceID and PlanType are the ChatGPT account and plan of a Codex
	// login; Claude sources leave them empty.
	WorkspaceID string
	PlanType    string
}

// AccountIdentityCapability reads the identity of the login a source reads.
// It may ask the provider, but it never renews or writes a credential.
type AccountIdentityCapability interface {
	AccountIdentity(ctx context.Context) (AccountIdentity, error)
}

// AccountKeyCapability names the account a source reads, from local files and
// the environment only. The value stays the same when the login is renewed and
// changes with the account or API key. It holds no secret. It is empty when the
// source cannot tell.
type AccountKeyCapability interface{ AccountKey() string }

// AccountKey returns p's account key, or "".
func AccountKey(p Provider) string {
	if source, ok := p.(AccountKeyCapability); ok {
		return source.AccountKey()
	}
	return ""
}

// KeyAccount is the account key of a source read with these API keys, tokens
// or identifiers: a digest, or "" when all are empty.
func KeyAccount(secrets ...string) string {
	joined := strings.Join(secrets, "\x00")
	if strings.Trim(joined, "\x00") == "" {
		return ""
	}
	return CredentialSourceRevision("account", joined)
}

// CredentialSourceRevision returns a stable, one-way credential fingerprint.
// API credentials are high-entropy secrets; hashing lets separate Clawmeter
// processes validate the private (0600) cache without persisting the secret.
func CredentialSourceRevision(route, credential string) string {
	if credential == "" {
		credential = "unavailable"
	}
	revision := sha256.Sum256([]byte(route + "\x00" + credential))
	return fmt.Sprintf("%x", revision)
}

// EnrolledSourceCapability marks a source the user explicitly put in config.
// Enrolled sources remain visible when credentials become temporarily unreadable.
type EnrolledSourceCapability interface{ IsEnrolledSource() bool }

// SourceKind describes one provider-owned, non-secret source selector.
type SourceKind struct {
	Kind               string
	Summary            string
	RefUsage           string
	RefRequired        bool
	RefIsPath          bool
	RefCaseInsensitive bool
}

// SourceCapability is implemented by providers that can safely bind an
// enrolled source to an independent credential route.
type SourceCapability interface {
	SourceKinds() []SourceKind
	DefaultSource() (config.SourceConfig, bool)
	ValidateSource(config.SourceConfig) error
	NewSource(config.ProviderConfig, config.SourceConfig) (Provider, error)
}

// SourceCapabilityOf returns the provider-owned source capability, if any.
func SourceCapabilityOf(p Provider) (SourceCapability, bool) {
	capability, ok := p.(SourceCapability)
	return capability, ok
}

// ValidateSourceConfigs applies provider-owned selector validation and rejects
// two source IDs that resolve to the same credential route.
func ValidateSourceConfigs(capability SourceCapability, sources []config.SourceConfig) error {
	seenRefs := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		if err := capability.ValidateSource(source); err != nil {
			return err
		}
		ref := canonicalSourceReference(capability, source)
		if ref == "" {
			continue
		}
		if _, exists := seenRefs[ref]; exists {
			return fmt.Errorf("duplicate credential reference")
		}
		seenRefs[ref] = struct{}{}
	}
	return nil
}

func canonicalSourceReference(capability SourceCapability, source config.SourceConfig) string {
	ref := strings.TrimSpace(source.Credential.Ref)
	if ref == "" {
		return ""
	}
	for _, kind := range capability.SourceKinds() {
		if kind.Kind != source.Credential.Kind {
			continue
		}
		if kind.RefIsPath {
			ref = canonicalPath(ref)
		}
		if kind.RefCaseInsensitive {
			ref = strings.ToLower(ref)
		}
		break
	}
	return ref
}

func canonicalPath(path string) string {
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

// RegisterConfigured registers a legacy provider or its explicitly enrolled
// sources. Source construction is provider-owned; core code only expands
// identity and applies the common registration rules.
func RegisterConfigured(registry *Registry, cfg config.ProviderConfig, base Provider) error {
	if len(cfg.Sources) == 0 {
		return registry.Register(base)
	}

	capability, ok := SourceCapabilityOf(base)
	if !ok {
		return fmt.Errorf("provider %q does not support enrolled sources", base.Name())
	}
	if err := ValidateSourceConfigs(capability, cfg.Sources); err != nil {
		return fmt.Errorf("provider %q sources: %w", base.Name(), err)
	}

	sources := append([]config.SourceConfig(nil), cfg.Sources...)
	sort.SliceStable(sources, func(i, j int) bool { return sources[i].ID < sources[j].ID })
	for _, source := range sources {
		if !source.IsEnabled() {
			continue
		}
		sourced, err := capability.NewSource(cfg, source)
		if err != nil {
			return fmt.Errorf("provider %q source %q: %w", base.Name(), source.ID, err)
		}
		if err := registry.Register(sourced); err != nil {
			return err
		}
	}
	return nil
}

func SourceID(p Provider) string {
	if source, ok := p.(UsageSource); ok && strings.TrimSpace(source.SourceID()) != "" {
		return strings.TrimSpace(source.SourceID())
	}
	return "default"
}
func SourceLabel(p Provider) string {
	if source, ok := p.(UsageSource); ok && strings.TrimSpace(source.SourceLabel()) != "" {
		return strings.TrimSpace(source.SourceLabel())
	}
	return ""
}
func SourceKey(p Provider) string {
	id := SourceID(p)
	if id == "default" {
		return p.Name()
	}
	return p.Name() + ":" + id
}

// UsageDataMatchesSource reports whether usage data can be shown for the
// requested provider source. Older default-source cache entries may not carry
// source metadata; explicitly named sources must carry their exact ID.
func UsageDataMatchesSource(data *UsageData, providerName, sourceID string) bool {
	if data == nil {
		return false
	}
	if data.Provider != "" && data.Provider != providerName {
		return false
	}
	expected := strings.TrimSpace(sourceID)
	actual := strings.TrimSpace(data.SourceID)
	if expected == "" || expected == "default" {
		return actual == "" || actual == "default"
	}
	return actual == expected
}

func SourceRevision(p Provider) string {
	if source, ok := p.(SourceRevisionCapability); ok {
		return source.SourceRevision()
	}
	return ""
}

func IsEnrolledSource(p Provider) bool {
	if source, ok := p.(EnrolledSourceCapability); ok {
		return source.IsEnrolledSource()
	}
	return false
}

// SessionEnvironmentRequest describes one provider's explicit session-environment
// lookup. Resolvers return values only for EnvNames and never mutate the
// process environment.
type SessionEnvironmentRequest struct {
	EnvNames                        []string
	AllowSessionEnvironmentFallback bool
}

// SessionEnvironmentResolver resolves explicitly requested session environment values.
// Providers call it lazily after their native/configured credential sources.
type SessionEnvironmentResolver interface {
	ResolveSessionEnvironment(SessionEnvironmentRequest) map[string]string
}

// SessionExecutableResolver is an optional extension for resolving CLI tools
// from the user's interactive/session PATH when a GUI process inherited a
// reduced environment.
type SessionExecutableResolver interface {
	ResolveSessionExecutable(string) (string, error)
}

// SessionEnvironmentResolverConsumer accepts the process-local resolver during
// provider registration. Providers that do not use environment credentials
// do not implement it.
type SessionEnvironmentResolverConsumer interface {
	SetSessionEnvironmentResolver(SessionEnvironmentResolver)
}

// UsageWindow represents a single usage limit window.
type UsageWindow struct {
	Name          string        `json:"name"`                            // e.g., "5h", "7d", "daily", "monthly"
	DisplayName   string        `json:"display_name,omitempty"`          // e.g., "5 hours", "7 days", "Daily", "Monthly"
	Scope         string        `json:"scope,omitempty"`                 // Provider-described models or uses sharing this pool.
	Description   string        `json:"description,omitempty"`           // Provider's explanation of this limit.
	Utilization   float64       `json:"utilization"`                     // 0-100 percentage
	Length        time.Duration `json:"-"`                               // Total window duration; JSON uses seconds.
	LengthUnknown bool          `json:"window_length_unknown,omitempty"` // Explicit unknown; disables legacy name inference.
	AssumedLength bool          `json:"window_length_assumed,omitempty"` // Length is an assumption, not a published or measured one; forecasts say so.
	ResetsAt      time.Time     `json:"resets_at"`                       // When this window resets
	// ObservedAt and ObservationSource describe this particular window when
	// several observations were combined for one account.
	ObservedAt        time.Time `json:"observed_at,omitzero"`
	ObservationSource string    `json:"observation_source,omitempty"`
	ResetPolicy       string    `json:"reset_policy,omitempty"` // Provider policy when no timestamp is known
	Limit             int       `json:"limit,omitempty"`        // Optional: actual limit number (e.g., 50 requests)
	Used              int       `json:"used,omitempty"`         // Optional: actual usage number
	Currency          string    `json:"currency,omitempty"`     // When set, Used and Limit are minor units (cents) of this ISO currency
}

// ReadingTime uses the row stamp only for windows without their own stamp.
func (w UsageWindow) ReadingTime(fallback time.Time) time.Time {
	if !w.ObservedAt.IsZero() {
		return w.ObservedAt
	}
	return fallback
}

// MarshalJSON stores window length in seconds, not time.Duration nanoseconds.
func (w UsageWindow) MarshalJSON() ([]byte, error) {
	type plain UsageWindow
	return json.Marshal(struct {
		plain
		LengthSeconds float64 `json:"window_length_seconds,omitempty"`
	}{plain(w), w.Length.Seconds()})
}

// UnmarshalJSON also accepts older cached windows without a length.
func (w *UsageWindow) UnmarshalJSON(data []byte) error {
	type plain UsageWindow
	value := struct {
		*plain
		LengthSeconds float64 `json:"window_length_seconds,omitempty"`
	}{plain: (*plain)(w)}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value.LengthSeconds < 0 || value.LengthSeconds >= float64(int64(1<<63-1))/float64(time.Second) {
		return fmt.Errorf("invalid window length")
	}
	w.Length = time.Duration(value.LengthSeconds * float64(time.Second))
	return nil
}

var windowLengthPattern = regexp.MustCompile(`(?:^|[^a-z0-9])([0-9]+)([mhd])(?:$|[^a-z0-9])`)

// WindowLengthFromName returns zero when a window name has no known duration.
func WindowLengthFromName(name string) time.Duration {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if match := windowLengthPattern.FindStringSubmatch(normalized); match != nil {
		n, err := strconv.ParseInt(match[1], 10, 64)
		unit := time.Minute
		switch match[2] {
		case "h":
			unit = time.Hour
		case "d":
			unit = 24 * time.Hour
		}
		if err == nil && n > 0 && n <= int64(1<<63-1)/int64(unit) {
			return time.Duration(n) * unit
		}
		return 0
	}
	for _, pair := range []struct {
		word   string
		length time.Duration
	}{
		{"hourly", time.Hour}, {"daily", 24 * time.Hour}, {"weekly", 7 * 24 * time.Hour},
	} {
		if strings.Contains(normalized, pair.word) {
			return pair.length
		}
	}
	return 0
}

// WindowDuration converts provider duration metadata without overflow.
func WindowDuration(n int64, unit string) time.Duration {
	unit = strings.ToLower(strings.TrimPrefix(strings.ToUpper(unit), "TIME_UNIT_"))
	unit = strings.TrimSuffix(unit, "s")
	lengths := map[string]time.Duration{
		"minute": time.Minute, "hour": time.Hour, "day": 24 * time.Hour,
		"week": 7 * 24 * time.Hour,
	}
	length := lengths[unit]
	if n <= 0 || length <= 0 || n > int64(1<<63-1)/int64(length) {
		return 0
	}
	return time.Duration(n) * length
}

// MoneyDetail renders Used and Limit as money, for example "$16.58 / $20.00".
// It adds ", over cap" when spend exceeds the limit. It returns "" unless the window carries a currency and a positive limit.
func (w UsageWindow) MoneyDetail() string {
	if w.Currency == "" || w.Limit <= 0 {
		return ""
	}
	detail := formatMinorUnits(w.Used, w.Currency) + " / " + formatMinorUnits(w.Limit, w.Currency)
	if w.Used > w.Limit {
		detail += ", over cap"
	}
	return detail
}

func formatMinorUnits(minor int, currency string) string {
	whole, fraction := minor/100, minor%100
	sign := ""
	if minor < 0 {
		sign = "-"
		whole, fraction = -whole, -fraction
	}
	amount := fmt.Sprintf("%s%d.%02d", sign, whole, fraction)
	if strings.EqualFold(currency, "USD") {
		return "$" + amount
	}
	return amount + " " + strings.ToUpper(currency)
}

// UsageBalance represents a non-resetting provider balance.
type UsageBalance struct {
	Name        string  `json:"name"`
	DisplayName string  `json:"display_name,omitempty"`
	Total       float64 `json:"total"`
	Used        float64 `json:"used"`
	Remaining   float64 `json:"remaining"`
}

// UsageResetCredit is read-only metadata about a banked usage-limit reset.
// It is intentionally passive inventory: Clawmeter never redeems resets.
type UsageResetCredit struct {
	Status     string    `json:"status,omitempty"`
	CreatedAt  time.Time `json:"created_at,omitempty"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
	ConsumedAt time.Time `json:"consumed_at,omitempty"`
}

// MarshalJSON omits unknown timestamps instead of serializing Go's zero time.
func (c UsageResetCredit) MarshalJSON() ([]byte, error) {
	type resetCreditJSON struct {
		Status     string     `json:"status,omitempty"`
		CreatedAt  *time.Time `json:"created_at,omitempty"`
		ExpiresAt  *time.Time `json:"expires_at,omitempty"`
		ConsumedAt *time.Time `json:"consumed_at,omitempty"`
	}
	out := resetCreditJSON{Status: c.Status}
	if !c.CreatedAt.IsZero() {
		createdAt := c.CreatedAt
		out.CreatedAt = &createdAt
	}
	if !c.ExpiresAt.IsZero() {
		expiresAt := c.ExpiresAt
		out.ExpiresAt = &expiresAt
	}
	if !c.ConsumedAt.IsZero() {
		consumedAt := c.ConsumedAt
		out.ConsumedAt = &consumedAt
	}
	return json.Marshal(out)
}

// UsageResetCredits summarizes banked usage-limit resets for a provider.
type UsageResetCredits struct {
	AvailableCount    int                `json:"available_count"`
	EarliestExpiresAt time.Time          `json:"earliest_expires_at,omitempty"`
	Credits           []UsageResetCredit `json:"credits,omitempty"`
	FetchedAt         time.Time          `json:"fetched_at,omitempty"`
	Warning           string             `json:"warning,omitempty"`
	Snapshot          bool               `json:"snapshot,omitempty"`
	// FableResets holds one expiry per Claude Fable reset. A Fable reset
	// refills the Fable allowance and gives back what Fable used of the
	// week; it does not reset the week, so it is not in AvailableCount or
	// Credits.
	FableResets []time.Time `json:"fable_resets,omitempty"`
	// KindsUnknown is true when the reading could not tell Fable resets
	// from weekly ones, so the count may include Fable resets.
	KindsUnknown bool `json:"kinds_unknown,omitempty"`
}

// FableAvailable returns the expiries of unexpired Fable resets, soonest first.
func (r *UsageResetCredits) FableAvailable(now time.Time) []time.Time {
	if r == nil {
		return nil
	}
	var out []time.Time
	for _, expiresAt := range r.FableResets {
		if expiresAt.After(now) {
			out = append(out, expiresAt)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

// Shown reports whether there is any reset, weekly or Fable, to show.
func (r *UsageResetCredits) Shown(now time.Time) bool {
	return r.DisplayCount(now) > 0 || len(r.FableAvailable(now)) > 0
}

// DisplayCount returns the best non-sensitive available reset count.
func (r *UsageResetCredits) DisplayCount(now time.Time) int {
	if r == nil {
		return 0
	}
	if r.Snapshot && len(r.Credits) > 0 {
		// A manual snapshot ages: derive the count from per-credit expiry so a
		// stored or cached copy stops counting credits that have since expired.
		return len(r.Available(now))
	}
	count := r.AvailableCount
	if count < 0 {
		count = 0
	}
	if count > 0 || len(r.Credits) == 0 {
		if len(r.Credits) == 0 && !r.EarliestExpiresAt.IsZero() && !r.EarliestExpiresAt.After(now) {
			return 0
		}
		return count
	}
	return len(r.Available(now))
}

// Available returns usable, unconsumed reset credits sorted by expiry.
func (r *UsageResetCredits) Available(now time.Time) []UsageResetCredit {
	if r == nil || len(r.Credits) == 0 {
		return nil
	}
	available := make([]UsageResetCredit, 0, len(r.Credits))
	for _, credit := range r.Credits {
		if strings.ToLower(strings.TrimSpace(credit.Status)) != "available" {
			continue
		}
		if !credit.ConsumedAt.IsZero() {
			continue
		}
		if !credit.ExpiresAt.IsZero() && !credit.ExpiresAt.After(now) {
			continue
		}
		available = append(available, credit)
	}
	sort.SliceStable(available, func(i, j int) bool {
		a, b := available[i], available[j]
		if a.ExpiresAt.IsZero() {
			return false
		}
		if b.ExpiresAt.IsZero() {
			return true
		}
		return a.ExpiresAt.Before(b.ExpiresAt)
	})
	return available
}

// EarliestExpiry returns the earliest known expiry among available reset credits.
func (r *UsageResetCredits) EarliestExpiry(now time.Time) (time.Time, bool) {
	for _, credit := range r.Available(now) {
		if !credit.ExpiresAt.IsZero() {
			return credit.ExpiresAt, true
		}
	}
	if r != nil && !r.EarliestExpiresAt.IsZero() && r.EarliestExpiresAt.After(now) {
		return r.EarliestExpiresAt, true
	}
	return time.Time{}, false
}

// Summary is the compact reset row shared by the CLI and tray, for example
// "Resets: 2 · expire Oct 22, Oct 23". A browser snapshot older than five
// minutes says when it was read and how to refresh it, as API credits do. It
// is empty when no reset is available.
func (r *UsageResetCredits) Summary(now time.Time) string {
	count := r.DisplayCount(now)
	fable := r.FableAvailable(now)
	if count <= 0 && len(fable) == 0 {
		return ""
	}
	var parts []string
	if count > 0 {
		parts = append(parts, fmt.Sprintf("Resets: %d", count), r.ExpirySchedule(now).Summary(now, time.Local))
		if r.KindsUnknown {
			parts = append(parts, "may include Fable resets")
		}
	}
	if len(fable) > 0 {
		// The weekly schedule's wording, applied to the Fable resets alone.
		inventory := &UsageResetCredits{Credits: make([]UsageResetCredit, len(fable))}
		for i, expiresAt := range fable {
			inventory.Credits[i] = UsageResetCredit{Status: "available", ExpiresAt: expiresAt}
		}
		parts = append(parts, fmt.Sprintf("Fable resets: %d", len(fable)), inventory.ExpirySchedule(now).Summary(now, time.Local))
	}
	if r.Snapshot && !r.FetchedAt.IsZero() && now.Sub(r.FetchedAt) > 5*time.Minute {
		parts = append(parts, "not updated since "+shortDate(r.FetchedAt, now), "open claude.ai signed in to this account")
	}
	return strings.Join(parts, " · ")
}

// shortDate shows a time of day for today, otherwise a date.
func shortDate(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	switch {
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format("Jan 2")
	default:
		return t.Format("Jan 2, 2006")
	}
}

// ResetAnnouncementKind labels a third-party announcement. Clawmeter never
// presents one as an official provider fact.
const ResetAnnouncementKind = "third_party_announcement"

// ResetAnnouncementFeed names the third-party feed an announcement came from.
const ResetAnnouncementFeed = "codex-resets.com"

// ResetAnnouncement is an unofficial report that a global Codex usage reset is
// scheduled, shown only while it bears on one Codex account. It never changes
// quota values, projections, reset times, risk, or exit codes.
type ResetAnnouncement struct {
	Kind          string    `json:"kind"`
	Official      bool      `json:"official"`
	Feed          string    `json:"feed"`
	SourceURL     string    `json:"source_url"`
	AnnouncedAt   time.Time `json:"announced_at"`
	ScheduledFor  time.Time `json:"scheduled_for"`
	Approximate   bool      `json:"approximate"`
	Windows       []string  `json:"windows"`
	FeedCheckedAt time.Time `json:"feed_checked_at"`
	ShownUntil    time.Time `json:"shown_until"`
}

// Summary is the one-line fact shared by the CLI and tray, for example
// "Reset announced for ~10:00 · codex-resets.com", with "· unconfirmed"
// before the feed once the time has passed. The date comes first when the
// time is not today. It is empty for a nil announcement.
func (a *ResetAnnouncement) Summary(now time.Time) string {
	if a == nil {
		return ""
	}
	text := "Reset announced for ~" + announcementTime(a.ScheduledFor, now)
	// Once the time has passed, the feed still cannot say the reset arrived.
	if !a.ScheduledFor.After(now) {
		text += " · unconfirmed"
	}
	return text + " · " + a.Feed
}

// AgentField is the --agent form, for example
// "announced_reset=[~2026-10-23T10:00:00-07:00 unofficial source=codex-resets.com windows=7d]".
func (a *ResetAnnouncement) AgentField() string {
	if a == nil {
		return ""
	}
	return "announced_reset=[~" + a.ScheduledFor.Local().Format(time.RFC3339) +
		" unofficial source=" + a.Feed + " windows=" + strings.Join(a.Windows, ",") + "]"
}

// announcementTime shows a time of day for today, otherwise the short date
// and the time of day.
func announcementTime(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return shortDate(t, now) + " " + t.Format("15:04")
}

// UsageData contains usage information for a provider.
type UsageData struct {
	Provider           string                  `json:"provider"` // Provider name
	SourceID           string                  `json:"source_id,omitempty"`
	SourceLabel        string                  `json:"source_label,omitempty"`
	ResetCreditsTarget string                  `json:"reset_credits_target,omitempty"`
	FetchedAt          time.Time               `json:"fetched_at"`                // When this data was fetched
	PolledAt           time.Time               `json:"polled_at,omitzero"`        // Start of the last successful request; status-line merges keep it
	Windows            []UsageWindow           `json:"windows"`                   // Usage windows (providers may have 1 or more)
	Balances           []UsageBalance          `json:"balances,omitempty"`        // Non-resetting balances
	CreditGrants       []UsageCreditGrant      `json:"credit_grants,omitempty"`   // Expiring, non-renewing allowances
	CreditBenefits     []UsageCreditBenefit    `json:"credit_benefits,omitempty"` // Offers to claim; never funded balances.
	LocalModels        []LocalModelUsage       `json:"local_models,omitempty"`    // Local activity, never a measured quota.
	APICreditBalances  []UsageAPICreditBalance `json:"api_credit_balances,omitempty"`
	CreditPools        []UsageCreditPool       `json:"credit_pools,omitempty"`    // Prepaid API credit pools
	ResetCredits       *UsageResetCredits      `json:"reset_credits,omitempty"`   // Optional banked usage-limit reset metadata
	AnnouncedReset     *ResetAnnouncement      `json:"announced_reset,omitempty"` // Unofficial announced reset that bears on this account
	IsExpired          bool                    `json:"is_expired,omitempty"`      // True if credentials are expired
	Error              string                  `json:"error,omitempty"`           // Error message if fetch failed
	Stale              bool                    `json:"stale,omitempty"`           // True if showing last good data after refresh failed
	Warning            string                  `json:"warning,omitempty"`         // Short non-blocking data quality note
	// InvalidatesPriorUsage means the current response disproves the semantic
	// validity of earlier readings, so callers must not use stale fallback.
	InvalidatesPriorUsage bool `json:"-"`
	// AccountKey is the account this reading came from, as the process that
	// fetched it knows. It is not saved or shared.
	AccountKey string `json:"-"`
}

// ClaudeResetSourceName is the provider name of the hidden supplemental source
// that carries browser-observed Claude reset grants. It is never presented as
// its own row.
const ClaudeResetSourceName = "claude_web"

// PresentResetCreditSources returns a shallow-copied result map in which each
// supplemental Claude reset observation is folded under the Claude source it
// is bound to, whatever that source's usage state (missing, errored, stale, or
// rate limited). Supplemental entries are always removed from the result: they
// never appear as a separate row, even when they cannot be attached. If the
// Claude source already reports its own non-empty reset inventory, that
// provider-native inventory wins and the browser snapshot is dropped. The
// backing fetch/cache map is not modified.
//
// API credit pools funded by a Claude plan move the same way: from the Claude
// API row to the Claude source signed in to that plan. The Claude API row
// stays only for pools with no such source.
func PresentResetCreditSources(results map[string]*UsageData) map[string]*UsageData {
	return presentLinkedCreditPools(presentResetCreditSources(results))
}

// ClaudeAPISourceName is the provider name of the Claude API credit pools.
const ClaudeAPISourceName = "claude_api"

// LinkedCreditPoolName labels a pool shown under its Claude source.
const LinkedCreditPoolName = "API credits"

func presentLinkedCreditPools(results map[string]*UsageData) map[string]*UsageData {
	api := results[ClaudeAPISourceName]
	if api == nil || api.Provider != ClaudeAPISourceName {
		return results
	}
	var presented map[string]*UsageData
	remaining := make([]UsageCreditPool, 0, len(api.CreditPools))
	for _, pool := range api.CreditPools {
		target := results[pool.Source]
		if presented != nil {
			target = presented[pool.Source]
		}
		sourceID := "default"
		if id, named := strings.CutPrefix(pool.Source, "claude:"); named {
			sourceID = id
		}
		if pool.Source == "" || target == nil || !UsageDataMatchesSource(target, "claude", sourceID) {
			remaining = append(remaining, pool)
			continue
		}
		if presented == nil {
			presented = make(map[string]*UsageData, len(results))
			for key, data := range results {
				presented[key] = data
			}
		}
		merged := *target
		pool.Name = LinkedCreditPoolName
		merged.CreditPools = append(append([]UsageCreditPool{}, target.CreditPools...), pool)
		presented[pool.Source] = &merged
	}
	if presented == nil {
		return results
	}
	if len(remaining) == 0 {
		delete(presented, ClaudeAPISourceName)
	} else {
		rest := *api
		rest.CreditPools = remaining
		presented[ClaudeAPISourceName] = &rest
	}
	return presented
}

func presentResetCreditSources(results map[string]*UsageData) map[string]*UsageData {
	var presented map[string]*UsageData
	for supplementalKey, supplemental := range results {
		if !isClaudeResetSupplemental(supplementalKey, supplemental) {
			continue
		}
		if presented == nil {
			presented = make(map[string]*UsageData, len(results))
			for key, data := range results {
				presented[key] = data
			}
		}
		delete(presented, supplementalKey)

		targetKey, sourceID, ok := claudeResetTarget(supplementalKey, supplemental)
		if !ok {
			continue
		}
		target := presented[targetKey]
		if target != nil && !UsageDataMatchesSource(target, "claude", sourceID) {
			continue
		}
		// Without a usage reading the row carries only a manual reset
		// observation; keep it an error so health checks don't report success.
		merged := UsageData{Provider: "claude", SourceID: sourceID, SourceLabel: "Default", Error: "usage unavailable"}
		if sourceID != "default" {
			merged.SourceLabel = supplemental.SourceLabel
		}
		if target != nil {
			merged = *target
			if merged.ResetCredits.Shown(time.Now()) {
				continue
			}
		}
		credits := *supplemental.ResetCredits
		merged.ResetCredits = &credits
		presented[targetKey] = &merged
	}
	if presented == nil {
		return results
	}
	return presented
}

func isClaudeResetSupplemental(key string, data *UsageData) bool {
	return (data != nil && data.Provider == ClaudeResetSourceName) ||
		key == ClaudeResetSourceName || strings.HasPrefix(key, ClaudeResetSourceName+":")
}

// claudeResetTarget validates that a supplemental entry is bound to exactly the
// Claude source its own key and source ID name, and returns that source.
func claudeResetTarget(supplementalKey string, supplemental *UsageData) (targetKey, sourceID string, ok bool) {
	if supplemental == nil || supplemental.ResetCredits == nil || supplemental.Provider != ClaudeResetSourceName {
		return "", "", false
	}
	targetKey = supplemental.ResetCreditsTarget
	sourceID = "default"
	expectedSupplementalKey := ClaudeResetSourceName
	if id, named := strings.CutPrefix(targetKey, "claude:"); named {
		sourceID = id
		expectedSupplementalKey += ":" + id
	} else if targetKey != "claude" {
		return "", "", false
	}
	if supplementalKey != expectedSupplementalKey || supplemental.SourceID != sourceID {
		return "", "", false
	}
	return targetKey, sourceID, true
}

// Clone returns a deep-enough copy for UI/cache fallback paths.
func (u *UsageData) Clone() *UsageData {
	if u == nil {
		return nil
	}
	clone := *u
	clone.APICreditBalances = append([]UsageAPICreditBalance(nil), u.APICreditBalances...)
	for i := range clone.APICreditBalances {
		clone.APICreditBalances[i].Grants = append([]APICreditExpiry(nil), u.APICreditBalances[i].Grants...)
	}
	clone.CreditBenefits = make([]UsageCreditBenefit, len(u.CreditBenefits))
	for i, benefit := range u.CreditBenefits {
		clone.CreditBenefits[i] = benefit.Clone()
	}
	clone.LocalModels = append([]LocalModelUsage(nil), u.LocalModels...)
	for i := range clone.LocalModels {
		m := &clone.LocalModels[i]
		for _, p := range []**int64{&m.AssistantMessages, &m.InputTokens, &m.OutputTokens, &m.ReasoningTokens, &m.CacheReadTokens, &m.CacheWriteTokens} {
			if *p != nil {
				n := **p
				*p = &n
			}
		}
	}
	if u.Windows != nil {
		clone.Windows = append([]UsageWindow(nil), u.Windows...)
	}
	if u.Balances != nil {
		clone.Balances = append([]UsageBalance(nil), u.Balances...)
	}
	if u.CreditGrants != nil {
		clone.CreditGrants = append([]UsageCreditGrant(nil), u.CreditGrants...)
		for i := range clone.CreditGrants {
			grant := &clone.CreditGrants[i]
			grant.Used, grant.Limit, grant.Utilization = CreditAmount(grant.Used), CreditAmount(grant.Limit), CreditAmount(grant.Utilization)
		}
	}
	if u.ResetCredits != nil {
		resetCredits := *u.ResetCredits
		resetCredits.FableResets = append([]time.Time(nil), u.ResetCredits.FableResets...)
		if u.ResetCredits.Credits != nil {
			resetCredits.Credits = append([]UsageResetCredit(nil), u.ResetCredits.Credits...)
		}
		clone.ResetCredits = &resetCredits
	}
	return &clone
}

// ResetPassedSinceFetch reports whether any window reset has passed since
// that window was observed. Such a window describes the previous period, so
// the reading must not be reused as current, however young the reading is.
// Each window is judged by its own observation time, because a status-line
// update can refresh one window and leave the others as they were.
//
// A window observed before the last poll started is ignored: that poll did
// not return it, and a merge only kept it from an earlier reading, so polling
// again cannot refresh it. Counting it would make every reader poll again on
// every run. Windows a poll returns are stamped after it started. A reading
// with no poll stamp counts every window.
func (u *UsageData) ResetPassedSinceFetch(now time.Time) bool {
	for _, w := range u.Windows {
		seen := w.ReadingTime(u.FetchedAt)
		if seen.Before(u.PolledAt) {
			continue
		}
		if !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) && seen.Before(w.ResetsAt) {
			return true
		}
	}
	return false
}

// CompareClaudeResetPeriod orders known reset times. Reports rounded to
// seconds and API timestamps with fractions can differ by up to one second
// within the same period. A zero reset cannot establish period ordering.
func CompareClaudeResetPeriod(a, b time.Time) int {
	if a.IsZero() || b.IsZero() {
		return 0
	}
	if delta := a.Sub(b); delta > time.Second {
		return 1
	} else if delta < -time.Second {
		return -1
	}
	return 0
}

// LastPolled is when the provider itself was last asked successfully, as
// opposed to the Claude Code status line, whose updates move FetchedAt but
// refresh only the windows they carry. Legacy API-only readings fall back
// to FetchedAt. A partial passive reading cannot establish a poll time.
func (u *UsageData) LastPolled() time.Time {
	if !u.PolledAt.IsZero() {
		return u.PolledAt
	}
	if u.Provider == "claude" {
		passive := false
		var apiObserved time.Time
		for _, w := range u.Windows {
			if w.ObservationSource == "statusline" {
				passive = true
			} else if w.ObservationSource == "api" && w.ObservedAt.After(apiObserved) {
				apiObserved = w.ObservedAt
			}
		}
		if passive {
			return apiObserved
		}
	}
	return u.FetchedAt
}

// IsHealthy returns true if the usage data was fetched successfully.
func (u *UsageData) IsHealthy() bool {
	return u.Error == "" && !u.IsExpired
}

// HasUsageWindows reports whether the data contains useful quota readings.
func (u *UsageData) HasUsageWindows() bool {
	return u != nil && len(u.UsableWindows()) > 0 && !u.IsExpired
}

// HasPresentableUsage reports whether the provider returned a fact worth
// showing, including windows whose reset is unknown and non-resetting
// balances. It is intentionally broader than HasUsageWindows: forecasts and
// pacing must continue to use only reset-backed windows.
func (u *UsageData) HasPresentableUsage() bool {
	if u == nil || u.IsExpired {
		return false
	}
	for _, benefit := range u.CreditBenefits {
		if benefit.Eligibility == "eligible" || benefit.LinkState == "linked" {
			return true
		}
	}
	if len(u.Windows) > 0 || len(u.Balances) > 0 || len(u.CreditGrants) > 0 || u.hasObservedLocalUse() || len(u.APICreditBalances) > 0 {
		return true
	}
	// API credit pools are browser snapshots too: they keep a failed row
	// visible but must not make the failure look healthy.
	if len(u.CreditPools) > 0 {
		return u.Error == ""
	}
	// A browser reset snapshot is manual inventory, not a usage reading. It
	// stays visible on a failed row but must not make the failure look healthy.
	if u.ResetCredits != nil && u.ResetCredits.Snapshot && u.Error != "" {
		return false
	}
	return u.ResetCredits.Shown(time.Now())
}

// hasObservedLocalUse reports whether any local model has recorded use. A
// catalog candidate that was never used must not make its provider presentable.
func (u *UsageData) hasObservedLocalUse() bool {
	for _, model := range u.LocalModels {
		if model.Observed() {
			return true
		}
	}
	return false
}

// PresentationWindows returns every reported window, including windows with
// an unknown reset time. Callers must not use it for pacing or ranking.
func (u *UsageData) PresentationWindows() []UsageWindow {
	if u == nil {
		return nil
	}
	return append([]UsageWindow(nil), u.Windows...)
}

// UsableWindows returns quota windows that can be compared against a reset.
func (u *UsageData) UsableWindows() []UsageWindow {
	if u == nil || len(u.Windows) == 0 {
		return nil
	}
	windows := make([]UsageWindow, 0, len(u.Windows))
	for _, window := range u.Windows {
		if window.ResetsAt.IsZero() {
			continue
		}
		windows = append(windows, window)
	}
	return windows
}

// MarkStale annotates a cloned last-good reading when the live refresh could
// not produce trustworthy data.
func (u *UsageData) MarkStale(reason string) {
	if u == nil {
		return
	}
	u.Stale = true
	u.Warning = reason
	u.Error = ""
}

// EstablishesPrimaryUIHistory reports whether this data proves the provider
// has produced useful quota data before.
func (u *UsageData) EstablishesPrimaryUIHistory() bool {
	return u.HasPresentableUsage()
}

// ShouldShowInPrimaryUI decides whether a provider belongs in the main tray
// or default status output. Auto-detected providers must prove usefulness
// before they take visual space. A credential rejection is the exception: it
// is actionable evidence that an auto-detected provider needs attention, not
// a transient polling failure to hide.
func ShouldShowInPrimaryUI(data *UsageData, hadPriorUsefulData, explicitlyEnabled bool) bool {
	if explicitlyEnabled {
		return true
	}
	if data == nil {
		return false
	}
	if data.IsExpired {
		return true
	}
	if data.IsHealthy() && data.HasPresentableUsage() {
		return true
	}
	if data.HasPresentableUsage() {
		return true
	}
	// A failed row that carries a browser snapshot (reset grants, API credit
	// pools) stays visible so the observation is not hidden, even though it
	// does not count as usage.
	if data.ResetCredits != nil && data.ResetCredits.Snapshot && data.ResetCredits.Shown(time.Now()) {
		return true
	}
	if len(data.CreditPools) > 0 {
		return true
	}
	return hadPriorUsefulData && (data.IsExpired || data.Error != "")
}

// IsTransientFetchError reports whether an error is likely to be a temporary
// transport/subprocess failure rather than an auth, quota, or setup issue.
func IsTransientFetchError(errMsg string) bool {
	lowered := strings.ToLower(errMsg)
	if lowered == "" {
		return false
	}
	transientNeedles := []string{
		"error sending request for url",
		"no response received",
		"without a response",
		"context deadline exceeded",
		"connection timed out",
		"client.timeout",
		"i/o timeout",
		"connection reset",
		"broken pipe",
		"unexpected eof",
	}
	for _, needle := range transientNeedles {
		if strings.Contains(lowered, needle) {
			return true
		}
	}
	if lowered == "eof" {
		return true
	}
	return false
}

// FilterUsageDataByNames returns a copy of data containing only current names.
func FilterUsageDataByNames(data map[string]*UsageData, names []string) map[string]*UsageData {
	filtered := make(map[string]*UsageData, len(names))
	allowed := make(map[string]struct{}, len(names))
	for _, name := range names {
		allowed[name] = struct{}{}
	}
	for name, usage := range data {
		if _, ok := allowed[name]; ok {
			filtered[name] = usage
		}
	}
	return filtered
}

// SetupState describes whether a provider can be polled or needs setup.
type SetupState string

const (
	SetupReady       SetupState = "ready"
	SetupNeedsAuth   SetupState = "needs_auth"
	SetupUnavailable SetupState = "unavailable"
)

// SetupStatus is a lightweight setup/discovery status for provider listings.
type SetupStatus struct {
	State  SetupState
	Detail string
}

// IsReady reports whether the provider has enough local setup to be polled.
func (s SetupStatus) IsReady() bool {
	return s.State == SetupReady
}

// SetupReporter can be implemented by providers that can distinguish
// installed-but-not-authenticated from fully unavailable.
type SetupReporter interface {
	SetupStatus() SetupStatus
}

// GetSetupStatus returns a provider's setup status.
func GetSetupStatus(p Provider) SetupStatus {
	if reporter, ok := p.(SetupReporter); ok {
		return reporter.SetupStatus()
	}
	if p.IsConfigured() {
		return SetupStatus{State: SetupReady, Detail: "credentials found"}
	}
	return SetupStatus{State: SetupUnavailable, Detail: "no credentials"}
}

// GetWindow retrieves a specific window by name.
func (u *UsageData) GetWindow(name string) (*UsageWindow, bool) {
	for i := range u.Windows {
		if u.Windows[i].Name == name {
			return &u.Windows[i], true
		}
	}
	return nil, false
}

// Registry holds all registered providers.
//
// providers is populated once at startup via Register and read-only afterward;
// filter may change at runtime (e.g. when the tray reloads config) and is
// guarded by filterMu.
type Registry struct {
	providers                  map[string]Provider
	sessionEnvironmentResolver SessionEnvironmentResolver
	filterMu                   sync.RWMutex
	filter                     EnabledFilter
}

// NewRegistry creates a new provider registry.
func NewRegistry() *Registry {
	return &Registry{
		providers: make(map[string]Provider),
	}
}

// SetSessionEnvironmentResolver injects the lazy resolver used by providers that
// declare environment-backed authentication. It does not resolve anything.
func (r *Registry) SetSessionEnvironmentResolver(resolver SessionEnvironmentResolver) {
	r.sessionEnvironmentResolver = resolver
}

// SetEnabledFilter records an optional filter consulted by GetConfigured to
// exclude providers the user has explicitly disabled. Without a filter,
// GetConfigured returns all providers reporting credentials. Calling with
// nil clears any previously-set filter. Safe to call concurrently.
func (r *Registry) SetEnabledFilter(f EnabledFilter) {
	r.filterMu.Lock()
	r.filter = f
	r.filterMu.Unlock()
}

// enabledFilter returns the current filter, taking a read lock.
func (r *Registry) enabledFilter() EnabledFilter {
	r.filterMu.RLock()
	defer r.filterMu.RUnlock()
	return r.filter
}

// IsDisabled reports whether the user explicitly disabled p's family.
func (r *Registry) IsDisabled(p Provider) bool {
	filter := r.enabledFilter()
	return filter != nil && filter.IsProviderDisabled(FamilyName(p))
}

// Register adds a provider to the registry.
func (r *Registry) Register(p Provider) error {
	if r.sessionEnvironmentResolver != nil {
		if consumer, ok := p.(SessionEnvironmentResolverConsumer); ok {
			consumer.SetSessionEnvironmentResolver(r.sessionEnvironmentResolver)
		}
	}
	name := SourceKey(p)
	if name == "" {
		return fmt.Errorf("provider name cannot be empty")
	}
	if _, exists := r.providers[name]; exists {
		return fmt.Errorf("provider %q already registered", name)
	}
	r.providers[name] = p
	return nil
}

// Get retrieves a provider by name.
func (r *Registry) Get(name string) (Provider, bool) {
	p, ok := r.providers[name]
	if !ok {
		for _, candidate := range r.providers {
			if candidate.Name() == name && SourceID(candidate) == "default" {
				return candidate, true
			}
		}
	}
	return p, ok
}

func (r *Registry) GetFamily(family string) []Provider {
	result := make([]Provider, 0)
	for _, p := range r.providers {
		if p.Name() == family {
			result = append(result, p)
		}
	}
	sort.Slice(result, func(i, j int) bool { return SourceKey(result[i]) < SourceKey(result[j]) })
	return result
}

// GetAll returns all registered providers in deterministic order.
func (r *Registry) GetAll() []Provider {
	result := make([]Provider, 0, len(r.providers))
	for _, p := range r.providers {
		result = append(result, p)
	}
	sort.Slice(result, func(i, j int) bool {
		return SourceKey(result[i]) < SourceKey(result[j])
	})
	return result
}

// Has returns true if a provider with the given name is registered.
func (r *Registry) Has(name string) bool {
	if _, ok := r.providers[name]; ok {
		return true
	}
	for _, p := range r.providers {
		if p.Name() == name {
			return true
		}
	}
	return false
}

// ConfiguredNames returns the names of providers GetConfigured would return,
// in the same deterministic order.
func (r *Registry) ConfiguredNames() []string {
	configured := r.GetConfigured()
	names := make([]string, 0, len(configured))
	for _, p := range configured {
		names = append(names, SourceKey(p))
	}
	return names
}

// EnabledFilter decides whether a provider has been explicitly disabled by
// the user. Providers with no config entry are treated as auto-enabled when
// detected, preserving the zero-config UX.
type EnabledFilter interface {
	IsProviderDisabled(name string) bool
}

// ExplicitEnablementFilter is implemented by config filters that can
// distinguish explicit opt-in from zero-config auto-detection.
type ExplicitEnablementFilter interface {
	IsProviderExplicitlyEnabled(name string) bool
}

// UsageLookupCapability describes whether a provider's usage lookup is safe
// to run automatically when credentials are detected.
type UsageLookupCapability interface {
	SafeForAutoPolling() bool
}

// SafeForAutoPolling reports whether credentials alone should opt a provider
// into default polling. Providers without an explicit capability retain the
// historical default of automatic polling.
func SafeForAutoPolling(p Provider) bool {
	if capability, ok := p.(UsageLookupCapability); ok {
		return capability.SafeForAutoPolling()
	}
	return true
}

// GetConfigured returns providers that should be polled: those with
// credentials AND not explicitly disabled by the registry's configured
// EnabledFilter. Order is deterministic.
func (r *Registry) GetConfigured() []Provider {
	filter := r.enabledFilter()
	result := make([]Provider, 0)
	for _, p := range r.providers {
		if !p.IsConfigured() && !IsEnrolledSource(p) {
			continue
		}
		family := FamilyName(p)
		if filter != nil && filter.IsProviderDisabled(family) {
			continue
		}
		explicitlyEnabled := false
		if explicitFilter, ok := filter.(ExplicitEnablementFilter); ok {
			explicitlyEnabled = explicitFilter.IsProviderExplicitlyEnabled(family)
		}
		if !explicitlyEnabled && !SafeForAutoPolling(p) {
			continue
		}
		result = append(result, p)
	}
	sort.Slice(result, func(i, j int) bool {
		return SourceKey(result[i]) < SourceKey(result[j])
	})
	return result
}

// FailureGate tracks consecutive failures per provider, suppresses transient
// errors when prior cached data is available, and backs off polling for
// persistently failing providers. Modeled after CodexBar's ConsecutiveFailureGate.
// It is tray-local and covers every failure; the cross-process HTTP 429
// backoff lives in FetchSource.
type FailureGate struct {
	streaks  map[string]int
	backoffs map[string]time.Duration
	nextPoll map[string]time.Time
}

const (
	// skipAfterFailures is how many consecutive failed polls a provider gets
	// before a backoff starts. A lone failure is retried on the next tick: a
	// backoff that skips the tick after it turns one blip into a poll interval
	// of stale data.
	skipAfterFailures = 3
	baseBackoff       = 5 * time.Minute
	maxBackoff        = 30 * time.Minute
)

// NewFailureGate creates a new failure gate.
func NewFailureGate() *FailureGate {
	return &FailureGate{
		streaks:  make(map[string]int),
		backoffs: make(map[string]time.Duration),
		nextPoll: make(map[string]time.Time),
	}
}

// RecordSuccess resets the failure streak and backoff for a provider. It
// returns how many failed polls the success ended.
func (g *FailureGate) RecordSuccess(name string) int {
	ended := g.streaks[name]
	g.streaks[name] = 0
	delete(g.backoffs, name)
	delete(g.nextPoll, name)
	return ended
}

// ShouldSurfaceError increments the failure streak and returns true if the
// error should be shown to the user. On the first failure with prior data,
// the error is suppressed (returns false) to absorb transient blips. From the
// third consecutive failure it also sets an exponential backoff for the next
// poll; earlier failures leave the next tick alone.
func (g *FailureGate) ShouldSurfaceError(name string, hasPriorData bool) bool {
	g.streaks[name]++

	if g.streaks[name] >= skipAfterFailures {
		// Backoff: 5m, 10m, 20m, 30m (cap)
		b := g.backoffs[name]
		if b == 0 {
			b = baseBackoff
		} else {
			b *= 2
		}
		if b > maxBackoff {
			b = maxBackoff
		}
		g.backoffs[name] = b
		// Wall clock only: the monotonic clock stops during sleep, so the
		// wait would go on after waking.
		g.nextPoll[name] = time.Now().Round(0).Add(b)
	}

	if hasPriorData && g.streaks[name] == 1 {
		return false
	}
	return true
}

// InBackoff returns true if the provider should be skipped this poll cycle.
func (g *FailureGate) InBackoff(name string) bool {
	t, ok := g.nextPoll[name]
	if !ok {
		return false
	}
	// A wait longer than the longest one means the clock was set back.
	left := t.Sub(time.Now())
	return left > 0 && left <= maxBackoff
}

// MultiFetchResult contains results from fetching multiple providers.
type MultiFetchResult struct {
	Results         map[string]*UsageData
	SourceRevisions map[string]string
	Errors          map[string]error
	// NotDue holds the sources that sent no request, because this machine asked
	// about their login a moment ago, and when each may be asked again.
	NotDue    map[string]time.Time
	FetchedAt time.Time
}

// FetchAllParallel fetches usage from all configured providers in parallel.
// Honors any EnabledFilter set on the registry, so explicitly disabled
// providers are skipped.
func FetchAllParallel(ctx context.Context, registry *Registry) *MultiFetchResult {
	return FetchProvidersParallel(ctx, registry.GetConfigured())
}

// FetchProvidersParallel fetches usage from the given providers in parallel.
func FetchProvidersParallel(ctx context.Context, providers []Provider) *MultiFetchResult {
	result := &MultiFetchResult{
		Results:         make(map[string]*UsageData, len(providers)),
		SourceRevisions: make(map[string]string, len(providers)),
		Errors:          make(map[string]error, len(providers)),
		NotDue:          make(map[string]time.Time),
		FetchedAt:       time.Now(),
	}

	if len(providers) == 0 {
		return result
	}

	type fetchResult struct {
		name     string
		data     *UsageData
		revision string
		err      error
		ask      askRecord
	}
	resultCh := make(chan fetchResult, len(providers))

	for _, p := range providers {
		go func(provider Provider) {
			var data *UsageData
			var err error
			var revisionAfter string
			var ask askRecord
			for attempt := 0; attempt < 2; attempt++ {
				firstData, firstErr, firstAsk := data, err, ask
				ask = askRecord{}
				revisionBefore := SourceRevision(provider)
				data, err = FetchSource(withAskRecord(ctx, &ask), provider)
				revisionAfter = SourceRevision(provider)
				if IsNotDue(data) && ask.notDue != "" && ask.notDue == firstAsk.asked {
					// The login the source has now is the one the first attempt
					// asked with: that attempt renewed it, or it was rewritten with
					// the same token. Its answer stands. After a switch to another
					// account the two logins differ.
					data, err, ask = firstData, firstErr, firstAsk
				}
				if revisionBefore == revisionAfter {
					break
				}
				if ctx.Err() != nil {
					err = ctx.Err()
					data, ask = nil, askRecord{}
					break
				}
				if attempt == 1 {
					ask = askRecord{}
					err = fmt.Errorf("credential source changed during refresh")
					data = &UsageData{
						Provider: provider.Name(), SourceID: SourceID(provider), SourceLabel: SourceLabel(provider),
						FetchedAt: time.Now(), Error: "credential source changed during refresh; retry",
						InvalidatesPriorUsage: true,
					}
				}
			}
			if err != nil {
				if data == nil {
					data = &UsageData{
						Provider: provider.Name(), SourceID: SourceID(provider), SourceLabel: SourceLabel(provider),
						FetchedAt: time.Now(),
						Error:     SafeFetchError(err),
					}
				}
			}
			if data != nil {
				data.Provider = provider.Name()
				data.SourceID = SourceID(provider)
				data.SourceLabel = SourceLabel(provider)
			}
			resultCh <- fetchResult{name: SourceKey(provider), data: data, revision: revisionAfter, err: err, ask: ask}
		}(p)
	}

	pending := make(map[string]Provider, len(providers))
	for _, p := range providers {
		pending[SourceKey(p)] = p
	}
	asks := make(map[string]askRecord, len(providers))
	collect := func(res fetchResult) {
		delete(pending, res.name)
		asks[res.name] = res.ask
		result.Results[res.name] = res.data
		if res.err != nil {
			result.Errors[res.name] = res.err
		}
		if res.revision != "" {
			result.SourceRevisions[res.name] = res.revision
		}
	}
	for i := 0; i < len(providers); i++ {
		select {
		case res := <-resultCh:
			collect(res)
		case <-ctx.Done():
			// Keep results already queued when cancellation wins the select.
			for {
				select {
				case res := <-resultCh:
					collect(res)
				default:
					for name, p := range pending {
						result.Errors[name] = ctx.Err()
						result.Results[name] = &UsageData{
							Provider: p.Name(), SourceID: SourceID(p), SourceLabel: SourceLabel(p),
							FetchedAt: time.Now(), Error: "connection timed out",
						}
					}
					retainCancelledSourceRevisions(result, pending)
					shareAnswers(result, providers, asks)
					return result
				}
			}
		}
	}

	shareAnswers(result, providers, asks)
	return result
}

// shareAnswers gives a source that was not due the answer another source in the
// same fetch got with the same login. Two rows can read one login, and only one
// of them is allowed to ask. It then lists the sources still without an answer
// in result.NotDue.
func shareAnswers(result *MultiFetchResult, providers []Provider, asks map[string]askRecord) {
	for _, p := range providers {
		name := SourceKey(p)
		if !IsNotDue(result.Results[name]) {
			continue
		}
		ask, shared := asks[name], false
		for other, o := range asks {
			answer := result.Results[other]
			if ask.notDue == "" || o.asked != ask.notDue || answer == nil {
				continue
			}
			data := answer.Clone()
			data.SourceID, data.SourceLabel = SourceID(p), SourceLabel(p)
			result.Results[name] = data
			if err := result.Errors[other]; err != nil {
				result.Errors[name] = err
			}
			shared = true
			break
		}
		if !shared {
			result.NotDue[name] = ask.next
		}
	}
}

// retainCancelledSourceRevisions rechecks current provenance before permitting
// cached fallback. Reading a revision may itself block on local credential
// discovery, so all checks share a short budget and fail closed if unfinished.
// Only this collector writes result; late revision checks only send to a
// buffered channel, just like late fetch workers.
func retainCancelledSourceRevisions(result *MultiFetchResult, pending map[string]Provider) {
	type revisionResult struct {
		name     string
		revision string
	}
	revisions := make(chan revisionResult, len(pending))
	remaining := 0
	for name, p := range pending {
		if _, ok := p.(SourceRevisionCapability); !ok {
			continue
		}
		result.Results[name].InvalidatesPriorUsage = true
		remaining++
		go func(name string, p Provider) {
			revisions <- revisionResult{name: name, revision: SourceRevision(p)}
		}(name, p)
	}
	if remaining == 0 {
		return
	}
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	for remaining > 0 {
		select {
		case revision := <-revisions:
			if revision.revision != "" {
				result.SourceRevisions[revision.name] = revision.revision
			}
			result.Results[revision.name].InvalidatesPriorUsage = false
			remaining--
		case <-timer.C:
			return
		}
	}
}

// SafeFetchError reduces provider and transport errors to a closed, non-secret
// message before they enter status output or the persistent cache.
func SafeFetchError(err error) string {
	if err == nil {
		return ""
	}
	switch ClassifyError(err) {
	case "rate_limited":
		return "rate limited"
	case "auth":
		return "authentication failed"
	case "network":
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline") || strings.Contains(lower, "context canceled") {
			return "connection timed out"
		}
		return "connection failed"
	case "parse":
		return "provider response unavailable"
	default:
		return "provider request failed"
	}
}
