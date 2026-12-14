package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/cache"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

func writeTestCredentials(t *testing.T, dir, access, refresh string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"claudeAiOauth": map[string]any{"accessToken": access, "refreshToken": refresh, "expiresAt": 4102444800000}})
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSourceCapabilityListsAndValidatesClaudeKinds(t *testing.T) {
	capability, ok := provider.SourceCapabilityOf(New(config.ProviderConfig{}))
	if !ok {
		t.Fatal("Claude provider did not expose source capability")
	}
	kinds := capability.SourceKinds()
	if len(kinds) != 2 || kinds[0].Kind != "native" || kinds[1].Kind != "config-dir" {
		t.Fatalf("source kinds = %#v", kinds)
	}
	for _, tc := range []struct {
		name   string
		source config.SourceConfig
		valid  bool
	}{
		{"native default", config.SourceConfig{ID: "default", Credential: config.CredentialRef{Kind: "native"}}, true},
		{"native named", config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "native"}}, false},
		{"absolute config dir", config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: "/tmp/claude-work"}}, true},
		{"relative config dir", config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: "relative"}}, false},
		{"unknown kind", config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "env-name", Ref: "CLAUDE_CONFIG_DIR"}}, false},
	} {
		err := capability.ValidateSource(tc.source)
		if (err == nil) != tc.valid {
			t.Errorf("%s: error = %v, valid = %v", tc.name, err, tc.valid)
		}
	}
}

func TestExplicitSourcesReadOnlyTheirProfile(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	writeTestCredentials(t, one, "one", "refresh-one")
	writeTestCredentials(t, two, "two", "refresh-two")
	before1, before2 := credentialBytes(t, one), credentialBytes(t, two)
	cfg := config.ProviderConfig{}
	p1 := NewSource(cfg, config.SourceConfig{ID: "one", Label: "One", Credential: config.CredentialRef{Kind: "config-dir", Ref: one}})
	p2 := NewSource(cfg, config.SourceConfig{ID: "two", Label: "Two", Credential: config.CredentialRef{Kind: "config-dir", Ref: two}})
	c1, err := p1.readCredentials()
	if err != nil || c1.AccessToken() != "one" {
		t.Fatalf("profile one read = %v, %v", c1, err)
	}
	c2, err := p2.readCredentials()
	if err != nil || c2.AccessToken() != "two" {
		t.Fatalf("profile two read = %v, %v", c2, err)
	}
	assertCredentialBytes(t, one, before1)
	assertCredentialBytes(t, two, before2)
}

func TestSymlinkedCredentialsPreserveReadProvenance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation commonly requires Windows developer mode")
	}
	targetDir, linkDir := t.TempDir(), t.TempDir()
	writeTestCredentials(t, targetDir, "before", "refresh")
	target := filepath.Join(targetDir, ".credentials.json")
	link := filepath.Join(linkDir, ".credentials.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	p := NewSource(config.ProviderConfig{}, config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: linkDir}})
	creds, err := p.readCredentials()
	if err != nil {
		t.Fatal(err)
	}
	if creds.readPath != target || creds.readConfigDir != linkDir {
		t.Fatalf("wrong read provenance: %q / %q", creds.readPath, creds.readConfigDir)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("credential symlink changed: info=%v err=%v", info, err)
	}
	if creds.AccessToken() != "before" {
		t.Fatal("credential value changed")
	}
}

func TestLegacyConfigDirIsHonored(t *testing.T) {
	dir := t.TempDir()
	writeTestCredentials(t, dir, "legacy", "")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	p := New(config.ProviderConfig{})
	creds, err := p.readCredentials()
	if err != nil || creds.AccessToken() != "legacy" {
		t.Fatalf("legacy config dir read = %v, %v", creds, err)
	}
}

func TestNativeDefaultSourcePreservesLegacyCredentialResolution(t *testing.T) {
	dir := t.TempDir()
	writeTestCredentials(t, dir, "native-default", "")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	p := NewNativeSource(config.ProviderConfig{}, config.SourceConfig{ID: "default", Label: "Default"})
	creds, err := p.readCredentials()
	if err != nil || creds.AccessToken() != "native-default" {
		t.Fatalf("native default read = %v, %v", creds, err)
	}
	if p.SourceID() != "default" || p.SourceLabel() != "Default" || p.SourceRevision() != "" {
		t.Fatalf("native default identity = %q/%q revision=%q", p.SourceID(), p.SourceLabel(), p.SourceRevision())
	}
}

func TestSourceRevisionIsStableSecretFreeAndChangesWithFile(t *testing.T) {
	dir := t.TempDir()
	writeTestCredentials(t, dir, "one", "refresh")
	p := NewSource(config.ProviderConfig{}, config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: dir}})
	first := p.SourceRevision()
	if first == "" || strings.Contains(first, dir) {
		t.Fatalf("revision = %q, want opaque non-path value", first)
	}
	data := []byte(`{"claudeAiOauth":{"accessToken":"two","refreshToken":"refresh","expiresAt":4102444800000}}`)
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	second := p.SourceRevision()
	if second == first {
		t.Fatal("credential file change did not change source revision")
	}
	if err := os.Remove(filepath.Join(dir, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	missing := p.SourceRevision()
	if missing == "" || missing == second || strings.Contains(missing, dir) {
		t.Fatalf("missing-file revision = %q, want distinct opaque provenance", missing)
	}
}

// Claude Code rewrites its credentials file whenever it renews an MCP
// server's token. The Claude login is unchanged, so the last good reading
// must still belong to it: a rate-limited poll right after the rewrite then
// shows that reading instead of the error.
func TestSourceRevisionIgnoresMCPTokenRewrites(t *testing.T) {
	dir := t.TempDir()
	p := NewSource(config.ProviderConfig{}, config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: dir}})
	write := func(mcpToken, claudeToken string) {
		t.Helper()
		data := []byte(`{"mcpOAuth":{"linear":{"accessToken":"` + mcpToken + `","expiresAt":1}},"claudeAiOauth":{"accessToken":"` + claudeToken + `","refreshToken":"r","expiresAt":4102444800000}}`)
		if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("mcp-one", "claude-one")
	first := p.SourceRevision()
	write("mcp-two-and-longer", "claude-one")
	if after := p.SourceRevision(); after != first {
		t.Fatal("an MCP token renewal changed the Claude login's revision")
	}
	write("mcp-two-and-longer", "claude-two")
	if after := p.SourceRevision(); after == first || strings.Contains(after, "claude-two") {
		t.Fatalf("a renewed Claude login kept its revision or leaked it: %q", after)
	}
}

// The revision follows the login Clawmeter decodes and sends, not the
// file's bytes: a rewrite that only reorders the login's fields keeps it,
// and a file naming the login twice is fingerprinted by the one decoded.
func TestSourceRevisionFollowsTheDecodedLogin(t *testing.T) {
	dir := t.TempDir()
	p := NewSource(config.ProviderConfig{}, config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: dir}})
	write := func(body string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p.SourceRevision()
	}
	first := write(`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r","expiresAt":1}}`)
	if write(`{"claudeAiOauth":{"expiresAt":1, "refreshToken":"r", "accessToken":"a"}}`) != first {
		t.Fatal("reordering the login's fields changed the revision")
	}
	// Go merges repeated members, so the decoded token is "b" here.
	merged := write(`{"claudeAiOauth":{"accessToken":"b"},"claudeAiOauth":{"refreshToken":"r","expiresAt":1}}`)
	if merged == first {
		t.Fatal("a file whose decoded token changed kept the revision")
	}
	if write(`{"claudeAiOauth":{"accessToken":"b","refreshToken":"r","expiresAt":1}}`) != merged {
		t.Fatal("the same decoded login got two revisions")
	}
}

func writeTestProfile(t *testing.T, path, org string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"oauthAccount": map[string]any{"organizationUuid": org, "emailAddress": "user@example.com"}})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeOrganizationUUIDReadsEachProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	native := New(config.ProviderConfig{})
	if got := native.ClaudeOrganizationUUID(); got != "" {
		t.Fatalf("no profile: org = %q, want empty", got)
	}
	writeTestProfile(t, filepath.Join(home, ".claude", ".claude.json"), "org-fallback")
	if got := native.ClaudeOrganizationUUID(); got != "org-fallback" {
		t.Fatalf("fallback profile: org = %q", got)
	}
	writeTestProfile(t, filepath.Join(home, ".claude.json"), "org-home")
	if got := native.ClaudeOrganizationUUID(); got != "org-home" {
		t.Fatalf("home profile: org = %q, want ~/.claude.json first", got)
	}
	dir := t.TempDir()
	writeTestProfile(t, filepath.Join(dir, ".claude.json"), "org-work")
	work := NewSource(config.ProviderConfig{}, config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: dir}})
	if got := work.ClaudeOrganizationUUID(); got != "org-work" {
		t.Fatalf("config-dir profile: org = %q", got)
	}
}

func TestUsageResponseDoesNotTurnMissingUtilizationIntoZero(t *testing.T) {
	var response usageResponse
	if err := json.Unmarshal([]byte(`{"five_hour":{"resets_at":"2026-08-01T00:00:00Z"}}`), &response); err != nil {
		t.Fatal(err)
	}
	data := &provider.UsageData{Provider: "claude"}
	addUsageWindows(data, response)
	if len(data.Windows) != 0 {
		t.Fatalf("windows = %#v, want missing utilization omitted", data.Windows)
	}
}

func TestUsageResponsePreservesExplicitZero(t *testing.T) {
	var response usageResponse
	if err := json.Unmarshal([]byte(`{"five_hour":{"utilization":0,"resets_at":"2026-08-01T00:00:00Z"}}`), &response); err != nil {
		t.Fatal(err)
	}
	data := &provider.UsageData{Provider: "claude"}
	addUsageWindows(data, response)
	if len(data.Windows) != 1 || data.Windows[0].Utilization != 0 {
		t.Fatalf("windows = %#v, want explicit zero usage", data.Windows)
	}
}

func TestExtraUsageRequiresExplicitUtilizationOrAmounts(t *testing.T) {
	var response usageResponse
	if err := json.Unmarshal([]byte(`{"extra_usage":{"is_enabled":true,"monthly_limit":100}}`), &response); err != nil {
		t.Fatal(err)
	}
	if _, ok := response.ExtraUsage.utilization(); ok {
		t.Fatal("missing used amount was converted into zero utilization")
	}
	if err := json.Unmarshal([]byte(`{"extra_usage":{"is_enabled":true,"monthly_limit":100,"used_credits":0}}`), &response); err != nil {
		t.Fatal(err)
	}
	if utilization, ok := response.ExtraUsage.utilization(); !ok || utilization != 0 {
		t.Fatalf("explicit zero utilization = %v, %t; want 0, true", utilization, ok)
	}
}

func TestAddUsageWindowsSkipsWindowsWithoutResetTime(t *testing.T) {
	data := &provider.UsageData{Provider: "claude"}
	reset := time.Date(2026, 5, 28, 21, 40, 0, 0, time.UTC)

	addUsageWindows(data, usageResponse{
		FiveHour:       &usageWindow{Utilization: float64Ptr(12), ResetsAt: reset},
		SevenDaySonnet: &usageWindow{Utilization: float64Ptr(0)},
	})

	if len(data.Windows) != 1 {
		t.Fatalf("len(data.Windows) = %d, want 1", len(data.Windows))
	}
	if got := data.Windows[0].Name; got != "5h" {
		t.Fatalf("window name = %q, want 5h", got)
	}
	if data.Windows[0].ResetsAt.IsZero() {
		t.Fatal("5h reset time should be preserved")
	}
}

func TestAddUsageWindowsIncludesNormalizedScopedModelLimits(t *testing.T) {
	data := &provider.UsageData{Provider: "claude"}
	reset := time.Date(2026, 7, 1, 21, 40, 0, 0, time.UTC)

	addUsageWindows(data, usageResponse{
		Limits: []usageLimit{
			{
				Kind:     "weekly_scoped",
				Percent:  float64Ptr(42),
				ResetsAt: reset,
				Scope: &usageLimitScope{
					Model: &usageLimitModelScope{DisplayName: "Fable 5.1"},
				},
			},
		},
	})

	if len(data.Windows) != 1 {
		t.Fatalf("len(data.Windows) = %d, want 1", len(data.Windows))
	}
	got := data.Windows[0]
	if got.Name != "7d Fable 5.1" || got.DisplayName != "7 days (Fable 5.1)" {
		t.Fatalf("window = %q/%q, want 7d Fable 5.1/7 days (Fable 5.1)", got.Name, got.DisplayName)
	}
	if got.Utilization != 42 || !got.ResetsAt.Equal(reset) {
		t.Fatalf("window usage/reset = %.0f/%s, want 42/%s", got.Utilization, got.ResetsAt, reset)
	}
}

func TestAddUsageWindowsDeduplicatesLegacyAndNormalizedLimits(t *testing.T) {
	data := &provider.UsageData{Provider: "claude"}
	reset := time.Date(2026, 7, 1, 21, 40, 0, 0, time.UTC)

	addUsageWindows(data, usageResponse{
		FiveHour: &usageWindow{Utilization: float64Ptr(12), ResetsAt: reset},
		SevenDay: &usageWindow{Utilization: float64Ptr(34), ResetsAt: reset.Add(24 * time.Hour)},
		Limits: []usageLimit{
			{Kind: "session", Percent: float64Ptr(56), ResetsAt: reset},
			{Kind: "weekly_all", Percent: float64Ptr(78), ResetsAt: reset.Add(24 * time.Hour)},
		},
	})

	if len(data.Windows) != 2 {
		t.Fatalf("len(data.Windows) = %d, want legacy windows only", len(data.Windows))
	}
	if data.Windows[0].Name != "5h" || data.Windows[0].Utilization != 12 {
		t.Fatalf("first window = %+v, want legacy 5h", data.Windows[0])
	}
	if data.Windows[1].Name != "7d All" || data.Windows[1].Utilization != 34 {
		t.Fatalf("second window = %+v, want legacy 7d All", data.Windows[1])
	}
}

func TestUsageUnavailableWhenMainWindowsAreZeroAndModelResetMissing(t *testing.T) {
	reset := time.Date(2026, 5, 28, 21, 40, 0, 0, time.UTC)

	resp := usageResponse{
		FiveHour:       &usageWindow{Utilization: float64Ptr(0), ResetsAt: reset},
		SevenDay:       &usageWindow{Utilization: float64Ptr(0), ResetsAt: reset.Add(7 * time.Hour)},
		SevenDaySonnet: &usageWindow{Utilization: float64Ptr(0)},
	}

	if !resp.usageUnavailable() {
		t.Fatal("usageUnavailable() = false, want true")
	}
}

func TestUsageUnavailableAllowsRealZeroWhenModelWindowsAreAbsent(t *testing.T) {
	reset := time.Date(2026, 5, 28, 21, 40, 0, 0, time.UTC)

	resp := usageResponse{
		FiveHour: &usageWindow{Utilization: float64Ptr(0), ResetsAt: reset},
		SevenDay: &usageWindow{Utilization: float64Ptr(0), ResetsAt: reset.Add(7 * time.Hour)},
	}

	if resp.usageUnavailable() {
		t.Fatal("usageUnavailable() = true, want false")
	}
}

func float64Ptr(value float64) *float64 { return &value }

// Regression: with several Claude sources configured, the native Default
// source must not follow an ambient CLAUDE_CONFIG_DIR / CLAUDE_CODE_OAUTH_TOKEN.
// Running the CLI from a shell set up for another account (e.g. `claude-odl`)
// otherwise made Default show that account's quota under the Default label.
func TestNativeSourceIgnoresAmbientEnvWhenMultipleSourcesConfigured(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestCredentials(t, filepath.Join(home, ".claude"), "default-account", "")
	odl := t.TempDir()
	writeTestCredentials(t, odl, "odl-account", "")

	t.Setenv("CLAUDE_CONFIG_DIR", odl)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "odl-env-token")

	sources := []config.SourceConfig{
		{ID: "default", Label: "Default", Credential: config.CredentialRef{Kind: "native"}},
		{ID: "odl", Label: "ODL", Credential: config.CredentialRef{Kind: "config-dir", Ref: odl}},
	}
	cfg := config.ProviderConfig{Sources: sources}
	def, err := (sourceCapability{}).NewSource(cfg, sources[0])
	if err != nil {
		t.Fatal(err)
	}
	other, err := (sourceCapability{}).NewSource(cfg, sources[1])
	if err != nil {
		t.Fatal(err)
	}
	dc, err := def.(*Provider).readCredentials()
	if err != nil || dc.AccessToken() != "default-account" {
		t.Fatalf("default source read the wrong account: token=%q err=%v", tokenOf(dc), err)
	}
	oc, err := other.(*Provider).readCredentials()
	if err != nil || oc.AccessToken() != "odl-account" {
		t.Fatalf("odl source read the wrong account: token=%q err=%v", tokenOf(oc), err)
	}
}

// A lone native source keeps the legacy ambient resolution chain.
func TestNativeSourceAloneStillHonorsAmbientEnv(t *testing.T) {
	dir := t.TempDir()
	writeTestCredentials(t, dir, "ambient", "")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	src := config.SourceConfig{ID: "default", Credential: config.CredentialRef{Kind: "native"}}
	p, err := (sourceCapability{}).NewSource(config.ProviderConfig{Sources: []config.SourceConfig{src}}, src)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := p.(*Provider).readCredentials()
	if err != nil || creds.AccessToken() != "ambient" {
		t.Fatalf("lone native source = %q, %v", tokenOf(creds), err)
	}
}

func TestNativeSourceIgnoresAmbientConfigDirAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestCredentials(t, filepath.Join(home, ".claude"), "default-account", "")
	odl := t.TempDir()
	writeTestCredentials(t, odl, "odl-account", "")
	t.Setenv("CLAUDE_CONFIG_DIR", odl)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	sources := []config.SourceConfig{
		{ID: "default", Credential: config.CredentialRef{Kind: "native"}},
		{ID: "odl", Credential: config.CredentialRef{Kind: "config-dir", Ref: odl}},
	}
	p, _ := (sourceCapability{}).NewSource(config.ProviderConfig{Sources: sources}, sources[0])
	creds, err := p.(*Provider).readCredentials()
	if err != nil || creds.AccessToken() != "default-account" {
		t.Fatalf("default source followed CLAUDE_CONFIG_DIR: %q, %v", tokenOf(creds), err)
	}
}

func tokenOf(c *Credentials) string {
	if c == nil {
		return ""
	}
	return c.AccessToken()
}

// TestMain keeps every test off the developer's real macOS Keychain.
func TestMain(m *testing.M) {
	keychainRead = func() ([]byte, error) { return nil, errors.New("keychain disabled in tests") }
	doctorRunner = func(context.Context, string, []string) error { return errors.New("doctor disabled in tests") }
	os.Exit(m.Run())
}

const documentedExtraUsage = `{"extra_usage":{"is_enabled":true,"monthly_limit":50000,"used_credits":27140,"utilization":54,"currency":"USD"}}`

func extraWindowFor(t *testing.T, payload string) provider.UsageWindow {
	t.Helper()
	p := newTestProvider(t, payload, http.StatusOK, "")
	data, err := p.FetchUsage(context.Background())
	if err != nil || data.Error != "" {
		t.Fatalf("FetchUsage: %v / %q", err, data.Error)
	}
	for _, w := range data.Windows {
		if w.Name == "extra" {
			return w
		}
	}
	t.Fatalf("no extra window in %#v", data.Windows)
	return provider.UsageWindow{}
}

// newTestProvider serves body from a local server and isolates backoff state.
func newTestProvider(t *testing.T, body string, status int, retryAfter string) *Provider {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	requests.Store(0)
	oldEndpoint := usageEndpoint
	usageEndpoint = srv.URL
	t.Cleanup(func() { usageEndpoint = oldEndpoint })
	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("LOCALAPPDATA", cacheRoot)
	t.Setenv("HOME", cacheRoot)
	dir := t.TempDir()
	writeTestCredentials(t, dir, "test-token", "")
	src := config.SourceConfig{ID: "work", Credential: config.CredentialRef{Kind: "config-dir", Ref: dir}}
	p, err := (sourceCapability{}).NewSource(config.ProviderConfig{}, src)
	if err != nil {
		t.Fatal(err)
	}
	return p.(*Provider)
}

var requests atomic.Int32

func TestExtraUsageDocumentedExampleIsCents(t *testing.T) {
	w := extraWindowFor(t, documentedExtraUsage)
	if w.Used != 27140 || w.Limit != 50000 || w.Currency != "USD" {
		t.Fatalf("window = %#v, want used 27140 limit 50000 USD (cents, unscaled)", w)
	}
	if w.Utilization != 54 {
		t.Fatalf("utilization = %v, want 54", w.Utilization)
	}
	if got := w.MoneyDetail(); got != "$271.40 / $500.00" {
		t.Fatalf("MoneyDetail = %q", got)
	}
}

func TestExtraUsageOverCapIsReportedTruthfully(t *testing.T) {
	w := extraWindowFor(t, `{"extra_usage":{"is_enabled":true,"monthly_limit":20000,"used_credits":20040,"utilization":100,"currency":"USD"}}`)
	if w.Utilization < 100.19 || w.Utilization > 100.21 {
		t.Fatalf("utilization = %v, want ~100.2 (not clamped)", w.Utilization)
	}
	if got := w.MoneyDetail(); got != "$200.40 / $200.00, over cap" {
		t.Fatalf("MoneyDetail = %q", got)
	}
}

func TestExtraUsageNonUSDCurrency(t *testing.T) {
	w := extraWindowFor(t, `{"extra_usage":{"is_enabled":true,"monthly_limit":2000,"used_credits":1658,"utilization":83,"currency":"eur"}}`)
	if got := w.MoneyDetail(); got != "16.58 EUR / 20.00 EUR" {
		t.Fatalf("MoneyDetail = %q", got)
	}
}

// A direct endpoint call records the 429 for all readers, including FetchSource.
func TestRateLimitIsReportedWithRetryAfterAndThenBackedOff(t *testing.T) {
	p := newTestProvider(t, `{"type":"error","error":{"type":"rate_limit_error"}}`, http.StatusTooManyRequests, "1800")
	_, err := p.FetchUsage(context.Background())
	var limited *provider.RateLimitError
	if !errors.As(err, &limited) || limited.RetryAfter != 30*time.Minute {
		t.Fatalf("err = %#v, want RateLimitError with 30m retry-after", err)
	}
	if raw := p.LastRawResponse(); raw == nil || raw.Status != http.StatusTooManyRequests || raw.RetryAfter != "1800" {
		t.Fatalf("raw = %#v", raw)
	}
	for i := 0; i < 2; i++ {
		data, err := provider.FetchSource(context.Background(), p)
		if err != nil || !strings.Contains(data.Error, "rate limited (429), next try ") {
			t.Fatalf("fetch %d: data=%#v err=%v", i, data, err)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("requests=%d, want the initially observed 429 to suppress both retries", requests.Load())
	}
}

func TestRawResponseIsRecordedVerbatim(t *testing.T) {
	p := newTestProvider(t, documentedExtraUsage, http.StatusOK, "")
	if _, err := p.FetchUsage(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw := p.LastRawResponse()
	if raw == nil || raw.Status != 200 || raw.Body != documentedExtraUsage || raw.FetchedAt.IsZero() {
		t.Fatalf("raw = %#v", raw)
	}
}

// Regression: the pinned native Default source must not share cache
// provenance with the legacy ambient route, or a failed fetch could serve the
// ambient account's cached quota under the Default label.
func TestPinnedNativeSourceHasDistinctRevision(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	native := config.SourceConfig{ID: "default", Credential: config.CredentialRef{Kind: "native"}}
	other := config.SourceConfig{ID: "odl", Credential: config.CredentialRef{Kind: "config-dir", Ref: t.TempDir()}}
	alone, _ := (sourceCapability{}).NewSource(config.ProviderConfig{Sources: []config.SourceConfig{native}}, native)
	pinned, _ := (sourceCapability{}).NewSource(config.ProviderConfig{Sources: []config.SourceConfig{native, other}}, native)
	if rev := alone.(*Provider).SourceRevision(); rev != "" {
		t.Fatalf("lone native revision = %q, want legacy empty", rev)
	}
	rev := pinned.(*Provider).SourceRevision()
	if rev == "" {
		t.Fatal("pinned native revision is empty; legacy cache entries would match")
	}
	if cache.SourceRevisionMatches(map[string]string{"claude": ""}, "claude", rev) {
		t.Fatal("legacy unrevisioned cache entry matches pinned source")
	}
	if rev != pinned.(*Provider).SourceRevision() {
		t.Fatal("pinned revision is not stable")
	}
}

// The T3 hub serves only sources whose revision identifies their login.
func TestAccountBoundOnlyWhenTheRevisionIdentifiesTheLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	saved := keychainFirst
	keychainFirst = false
	t.Cleanup(func() { keychainFirst = saved })
	native := config.SourceConfig{ID: "default", Credential: config.CredentialRef{Kind: "native"}}
	explicit := config.SourceConfig{ID: "odl", Credential: config.CredentialRef{Kind: "config-dir", Ref: t.TempDir()}}
	both := []config.SourceConfig{native, explicit}
	newSource := func(cfg config.ProviderConfig, source config.SourceConfig) *Provider {
		t.Helper()
		p, err := (sourceCapability{}).NewSource(cfg, source)
		if err != nil {
			t.Fatal(err)
		}
		return p.(*Provider)
	}
	if !newSource(config.ProviderConfig{Sources: both}, explicit).AccountBound() {
		t.Error("a config-dir source is not account bound")
	}
	pinned := newSource(config.ProviderConfig{Sources: both}, native)
	if !pinned.AccountBound() {
		t.Error("pinned Default without a configured token is not account bound")
	}
	if newSource(config.ProviderConfig{Sources: []config.SourceConfig{native}}, native).AccountBound() {
		t.Error("a lone ambient Default is account bound")
	}
	// A configured token is read before ~/.claude; its hash is the revision.
	tokened := newSource(config.ProviderConfig{OAuthToken: "configured-b", Sources: both}, native)
	if !tokened.AccountBound() {
		t.Error("pinned Default with a configured token is not account bound")
	}
	keychainFirst = true
	if pinned.AccountBound() {
		t.Error("pinned Default is account bound where the Keychain is read first")
	}
	keychainFirst = false

	// Another login written to ~/.claude changes the pinned revision.
	dir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestCredentials(t, dir, "first-token", "")
	before := pinned.SourceRevision()
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"a-different-and-longer-login"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if after := pinned.SourceRevision(); after == before || strings.Contains(after, "first") || strings.Contains(after, "longer") {
		t.Fatalf("pinned revision did not follow the login file: %q, %q", before, after)
	}
}

// Two processes sharing a cache but reading Default through different routes
// must never accept each other's readings: a writer with a configured token
// and a reader using ~/.claude, or one reading the Keychain.
func TestPinnedRoutesNeverShareARevision(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestCredentials(t, filepath.Join(home, ".claude"), "file-account", "")
	saved := keychainFirst
	t.Cleanup(func() { keychainFirst = saved })
	native := config.SourceConfig{ID: "default", Credential: config.CredentialRef{Kind: "native"}}
	other := config.SourceConfig{ID: "odl", Credential: config.CredentialRef{Kind: "config-dir", Ref: t.TempDir()}}
	both := []config.SourceConfig{native, other}
	revision := func(cfg config.ProviderConfig) string {
		t.Helper()
		p, err := (sourceCapability{}).NewSource(cfg, native)
		if err != nil {
			t.Fatal(err)
		}
		return p.(*Provider).SourceRevision()
	}
	keychainFirst = false
	file := revision(config.ProviderConfig{Sources: both})
	tokenB := revision(config.ProviderConfig{OAuthToken: "secret-bravo", Sources: both})
	tokenC := revision(config.ProviderConfig{OAuthToken: "secret-charlie", Sources: both})
	keychainFirst = true
	keychain := revision(config.ProviderConfig{Sources: both})
	seen := map[string]string{}
	for name, rev := range map[string]string{"file": file, "token B": tokenB, "token C": tokenC, "keychain": keychain} {
		if rev == "" || strings.Contains(rev, "bravo") || strings.Contains(rev, "charlie") {
			t.Fatalf("%s revision = %q", name, rev)
		}
		if previous, ok := seen[rev]; ok {
			t.Fatalf("%s and %s share revision %q", name, previous, rev)
		}
		seen[rev] = name
	}
	// A reading the token-B writer cached is not accepted by the file reader.
	if cache.SourceRevisionMatches(map[string]string{"claude": tokenB}, "claude", file) {
		t.Fatal("a file-route reader accepts a token-route reading")
	}
}

// Regression: a source ID repointed at another config dir is another account
// and must not inherit the previous account's 429 backoff.
func TestRepointedSourceDoesNotInheritBackoff(t *testing.T) {
	first := newTestProvider(t, `{}`, http.StatusTooManyRequests, "0")
	if data, _ := provider.FetchSource(context.Background(), first); !strings.Contains(data.Error, "rate limited") {
		t.Fatalf("first account was not rate limited: %#v", data)
	}
	dir := t.TempDir()
	writeTestCredentials(t, dir, "other-token", "")
	src := config.SourceConfig{ID: first.SourceID(), Credential: config.CredentialRef{Kind: "config-dir", Ref: dir}}
	repointed, err := (sourceCapability{}).NewSource(config.ProviderConfig{}, src)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = provider.FetchSource(context.Background(), repointed)
	if requests.Load() != 2 {
		t.Fatalf("requests = %d; repointed source inherited the old account's backoff", requests.Load())
	}
}

// The unpinned native Default follows CLAUDE_CONFIG_DIR, so two processes with
// different config dirs are two accounts and keep separate backoffs.
func TestNativeDefaultBackoffFollowsClaudeConfigDir(t *testing.T) {
	newTestProvider(t, `{}`, http.StatusTooManyRequests, "0")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	native := config.SourceConfig{ID: "default", Credential: config.CredentialRef{Kind: "native"}}
	fetchWithConfigDir := func() {
		dir := t.TempDir()
		// A separate account has a different credential, not just a different path.
		writeTestCredentials(t, dir, "fixture-token-"+filepath.Base(dir), "")
		t.Setenv("CLAUDE_CONFIG_DIR", dir)
		p, err := (sourceCapability{}).NewSource(config.ProviderConfig{Sources: []config.SourceConfig{native}}, native)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = provider.FetchSource(context.Background(), p)
	}
	fetchWithConfigDir()
	fetchWithConfigDir()
	if requests.Load() != 2 {
		t.Fatalf("requests = %d; a 429 under one CLAUDE_CONFIG_DIR backed off another", requests.Load())
	}
}

func TestTokenOverrideHasNoOrganization(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	writeTestProfile(t, filepath.Join(home, ".claude.json"), "org-home")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "other-account-token")
	if got := New(config.ProviderConfig{}).ClaudeOrganizationUUID(); got != "" {
		t.Fatalf("env token override: org = %q, want empty", got)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	if got := New(config.ProviderConfig{OAuthToken: "configured-token"}).ClaudeOrganizationUUID(); got != "" {
		t.Fatalf("config token override: org = %q, want empty", got)
	}
}

func TestExplicitDefaultDirectoryReadsHomeProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	writeTestProfile(t, filepath.Join(home, ".claude.json"), "org-home")
	src := NewSource(config.ProviderConfig{}, config.SourceConfig{ID: "main", Credential: config.CredentialRef{Kind: "config-dir", Ref: filepath.Join(home, ".claude")}})
	if got := src.ClaudeOrganizationUUID(); got != "org-home" {
		t.Fatalf("explicit ~/.claude: org = %q, want the ~/.claude.json record", got)
	}
}
