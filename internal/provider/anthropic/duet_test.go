package anthropic

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/claudeweb"
	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
)

func TestOAuthUsageDuetBonusBecomesAReading(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CACHE_HOME", "LOCALAPPDATA", "XDG_STATE_HOME"} {
		t.Setenv(key, root)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	dir := t.TempDir()
	writeRenewalLogin(t, dir, "live-access", "synthetic-refresh", time.Now().Add(time.Hour))
	if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"oauthAccount":{"organizationUuid":"org-1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	bonus := map[string]any{"limit_dollars": 500, "remaining_dollars": 400, "state": "available", "locked_reason": nil,
		"resets_at": now.Add(24 * time.Hour).UTC().Format(time.RFC3339), "ends_at": now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339),
		"listed_only": true, "started": false}
	body := ""
	oldTransport, oldEndpoint := http.DefaultTransport, usageEndpoint
	usageEndpoint = "https://usage.invalid/test"
	http.DefaultTransport = renewalTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport, usageEndpoint = oldTransport, oldEndpoint })
	p := NewSource(config.ProviderConfig{}, config.SourceConfig{ID: "work", Label: "Work", Credential: config.CredentialRef{Kind: "config-dir", Ref: dir}})
	key := provider.SourceKey(p)
	fetch := func(sundial any) *provider.UsageData {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"five_hour": map[string]any{"utilization": 12, "resets_at": now.Add(time.Hour).UTC().Format(time.RFC3339)}, "maple_sundial": sundial})
		body = string(data)
		usage, err := p.FetchUsage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return usage
	}

	if usage := fetch(nil); usage.Warning != "" || claudeweb.DuetBonusFor(key, "org-1", time.Now()).Known {
		t.Fatalf("a null bonus made a reading or a warning: %+v", usage)
	}
	if usage := fetch(bonus); usage.Warning != "" {
		t.Fatalf("warning = %q", usage.Warning)
	}
	got := claudeweb.DuetBonusFor(key, "org-1", time.Now())
	if !got.DispatchAllowed || got.Balance == nil || *got.Balance != 400 {
		t.Fatalf("OAuth Duet bonus = %+v", got)
	}
	if usage := fetch(map[string]any{"remaining": "lots"}); !strings.Contains(usage.Warning, "Duet bonus") {
		t.Fatalf("an unreadable bonus gave no warning: %q", usage.Warning)
	}
	if !claudeweb.DuetBonusFor(key, "org-1", time.Now()).DispatchAllowed {
		t.Fatal("an unreadable OAuth bonus revoked the reading")
	}

	// A profile that switches organization during the request saves nothing
	// for either organization.
	switched := false
	http.DefaultTransport = renewalTransport(func(r *http.Request) (*http.Response, error) {
		if !switched {
			switched = true
			if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"oauthAccount":{"organizationUuid":"org-2"}}`), 0o600); err != nil {
				t.Error(err)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	fetch(bonus)
	if got := claudeweb.DuetBonusFor(key, "org-2", time.Now()); got.Known {
		t.Fatalf("a reading taken for org-1 was filed under org-2: %+v", got)
	}
}
