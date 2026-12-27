package anthropic

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/tnunamak/clawmeter/internal/provider"
)

// StatuslineDirectory is the configured directory of this route. Installing
// a hook does not read a credential file or invoke any prior command.
func (p *Provider) StatuslineDirectory() string {
	if p.explicitSource {
		return provider.CanonicalPath(p.configDir)
	}
	dir := homeCredentialsDir()
	if !filepath.IsAbs(dir) {
		return ""
	}
	return provider.CanonicalPath(dir)
}

// ReadsWithSavedToken reports whether this is the default login and Clawmeter
// reads it with a token from its own settings. StatuslineSource then ignores it.
func (p *Provider) ReadsWithSavedToken() bool {
	return !p.explicitSource && p.cfg.OAuthToken != ""
}

// StatuslineSource binds stdin to the one configured route whose directory
// the Claude Code process uses. Ambient credentials are not directory
// identities, and an unrecognized directory is never treated as Default.
func StatuslineSource(registry *provider.Registry) *Provider {
	for _, env := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL"} {
		if _, present := os.LookupEnv(env); present {
			return nil
		}
	}
	dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if dir == "" {
		dir = homeCredentialsDir()
	}
	if !filepath.IsAbs(dir) {
		return nil
	}
	dir = provider.CanonicalPath(dir)
	var match *Provider
	for _, source := range registry.GetFamily("claude") {
		p, ok := source.(*Provider)
		if !ok || registry.IsDisabled(source) || p.StatuslineDirectory() != dir {
			continue
		}
		if !p.explicitSource && p.usesTokenOverride() {
			continue
		}
		if match != nil {
			return nil
		}
		match = p
	}
	return match
}
