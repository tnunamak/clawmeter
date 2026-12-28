package all

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tnunamak/clawmeter/internal/config"
	"github.com/tnunamak/clawmeter/internal/provider"
	"github.com/tnunamak/clawmeter/internal/provider/anthropic"
	"github.com/tnunamak/clawmeter/internal/provider/copilot"
	"github.com/tnunamak/clawmeter/internal/provider/kimik2"
	"github.com/tnunamak/clawmeter/internal/provider/openai"
	"github.com/tnunamak/clawmeter/internal/provider/openrouter"
	"github.com/tnunamak/clawmeter/internal/provider/synthetic"
	"github.com/tnunamak/clawmeter/internal/provider/zai"
)

// Usage warnings start over for another account, so these sources must say
// which one they read: the same answer for the same login, another for another,
// and nothing that could be used to sign in.
func TestSourcesNameTheirAccount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, name := range []string{
		"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CODEX_HOME", "COPILOT_API_TOKEN",
		"Z_AI_API_KEY", "SYNTHETIC_API_KEY", "KIMI_K2_API_KEY", "KIMI_API_KEY", "KIMI_KEY",
		"OPENROUTER_API_KEY", "OPENROUTER_MANAGEMENT_KEY",
	} {
		t.Setenv(name, "")
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := func(name string) func(string) {
		return func(account string) { t.Setenv(name, "secret-"+account) }
	}
	cfg := config.ProviderConfig{}

	for _, tc := range []struct {
		source provider.Provider
		signIn func(account string)
	}{
		{anthropic.New(cfg), func(account string) {
			write(filepath.Join(home, ".claude.json"), `{"oauthAccount":{"organizationUuid":"org-`+account+`"}}`)
		}},
		{openai.New(cfg), func(account string) {
			claims := `{"email":"` + account + `@example.test","https://api.openai.com/auth":{"chatgpt_account_id":"ws"}}`
			token := "x." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".x"
			write(filepath.Join(home, ".codex", "auth.json"), `{"tokens":{"id_token":"`+token+`"}}`)
		}},
		{copilot.New(cfg), func(account string) {
			write(filepath.Join(home, ".config", "github-copilot", "hosts.json"),
				`{"github.com":{"oauth_token":"secret-`+account+`"}}`)
		}},
		{zai.New(cfg), env("Z_AI_API_KEY")},
		{synthetic.New(cfg), env("SYNTHETIC_API_KEY")},
		{kimik2.New(cfg), env("KIMI_K2_API_KEY")},
		{openrouter.New(cfg), env("OPENROUTER_API_KEY")},
	} {
		t.Run(tc.source.Name(), func(t *testing.T) {
			if tc.source.Name() == "copilot" && os.PathSeparator != '/' {
				t.Skip("the Copilot file is elsewhere on this system")
			}
			if key := provider.AccountKey(tc.source); key != "" {
				t.Fatalf("signed out: account = %q", key)
			}
			tc.signIn("one")
			first := provider.AccountKey(tc.source)
			if first == "" || provider.AccountKey(tc.source) != first {
				t.Fatalf("account = %q, then %q", first, provider.AccountKey(tc.source))
			}
			if strings.Contains(first, "secret") || strings.Contains(first, "@") {
				t.Fatalf("account key holds a credential or address: %q", first)
			}
			tc.signIn("two")
			if second := provider.AccountKey(tc.source); second == "" || second == first {
				t.Fatalf("another account = %q, the first = %q", second, first)
			}
		})
	}
}
