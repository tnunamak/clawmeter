# Clawmeter Architecture

This document describes the modular, extensible architecture for supporting multiple AI service providers.

## Overview

The architecture is built around the **Provider** interface and a shared registration table. Providers are added there rather than by modifying each client separately.

```
┌─────────────────────────────────────────────────────────────┐
│                         CLI / Tray                          │
└───────────────────────┬─────────────────────────────────────┘
                        │
┌───────────────────────▼─────────────────────────────────────┐
│                   Provider Registry                         │
│         (discovers and manages all providers)               │
└───────────────────────┬─────────────────────────────────────┘
                        │
        ┌───────────────┼───────────────┐
        │               │               │
┌───────▼──────┐ ┌──────▼──────┐ ┌──────▼──────┐
│   Claude/    │ │   OpenAI    │ │   Gemini    │  ...
│  Anthropic   │ │             │ │             │
└──────────────┘ └─────────────┘ └─────────────┘
```

## Core Components

### 1. Provider Interface (`internal/provider/provider.go`)

All providers implement this interface:

```go
type Provider interface {
    Name() string
    DisplayName() string
    Description() string
    DashboardURL() string
    IsConfigured() bool
    FetchUsage(ctx context.Context) (*UsageData, error)
}
```

### 2. Usage Data (`internal/provider/provider.go`)

Standardized usage information:

```go
type UsageData struct {
    Provider    string        // Provider name
    FetchedAt   time.Time     // When data was fetched
    Windows     []UsageWindow // Usage windows (providers may have 1+)
    IsExpired   bool          // Credentials expired
    Error       string        // Error message if fetch failed
}

type UsageWindow struct {
    Name        string    // e.g., "5h", "daily"
    DisplayName string    // e.g., "5 hours"
    Utilization float64   // 0-100 percentage
    ResetsAt    time.Time // When limit resets
}
```

### 3. Provider Registry (`internal/provider/provider.go`)

The shared provider registry is populated by `internal/provider/all.Register`.
The provider registrations, direct providers and aliases are maintained in
`internal/provider/all/all.go`. The CLI and tray use that shared entry point;
other clients should use the same canonical list rather than keep their own.

### 4. Configuration (`internal/config/config.go`)

YAML-based configuration at `~/.config/clawmeter/config.yaml` on Linux (or under `$XDG_CONFIG_HOME`),
`~/Library/Application Support/clawmeter/config.yaml` on macOS and
`%APPDATA%\clawmeter\config.yaml` on Windows:

```yaml
providers:
  claude:
    enabled: true
  openai:
    enabled: true
    api_key: sk-...
  gemini:
    enabled: false

settings:
  poll_interval: 300
  notification_thresholds:
    warning: 80
    critical: 95
```

### 5. Cache (`internal/cache/cache.go`)

Multi-provider aware caching:

```go
// Cache stores data for all providers
result := &provider.MultiFetchResult{
    Results: map[string]*provider.UsageData{
        "claude": claudeData,
        "openai": openaiData,
    },
}

cache.Write(result)
```

## Adding a New Provider

New providers implement the interface above and are registered centrally.
OpenAI, Gemini and many other providers already have implementations; use an
existing provider as the example to follow.

### 1. Create Provider Implementation

Add a provider implementation in its own package. Supply its canonical name,
display name, description and dashboard URL, and preserve the existing
configuration/source authorization contract. Return truthful usage data or a
typed error; do not invent a usage window or turn a failed fresh read into a
successful zero reading. Test with synthetic responses and an injected
transport; no real account or provider call is required.

### 2. Register the provider

Maintain registration in `internal/provider/all/all.go`:

- Providers supporting enrolled sources belong to the `registrations` table,
  which the shared `Register` function consumes. They must also implement
  `provider.SourceCapability` (in `internal/provider/provider.go`); without it
  a configured source is refused with "does not support enrolled sources".
- Providers without that capability belong to `directProviders` for canonical
  listing and the corresponding construction in `Register`.
- Optional canonical-name aliases belong in `aliases` in the same file.

The CLI resolves names through this list and both the CLI and tray populate
their registry using the shared entry point. Other clients should follow the
same contract. No separate per-provider CLI command lookup or tray
registration list is needed.

## Provider Auto-Discovery

Configured source availability is provider-specific and accounted for by the
shared registry. `IsConfigured()` reports existing usable configuration;
it is not a grant of permission to discover, access or use another source.
Keep explicit source enrollment and access decisions intact, and report
unavailable or indeterminate data as such.

## Parallel Fetching

All configured providers are fetched concurrently:

```go
results := provider.FetchAllParallel(ctx, registry)

for name, data := range results.Results {
    if data.Error != "" {
        log.Printf("%s failed: %s", name, data.Error)
        continue
    }
    displayUsage(data)
}
```

## Display Format

### CLI Color Output

```
Claude    5h ███░░░░░░░░░░░░░░░░░  17%  resets 3h05m  ✓
          7d ████████████░░░░░░░░  60%  resets 1d7h   ✓

OpenAI   rpm ████████████████░░░░  80%  resets 45s    ⚠
         tpm ████████░░░░░░░░░░░░  42%  resets 45s    ✓
```

### Tray

- **Title**: "Clawmeter", with a dot when an update is available; empty on macOS
- **Menu**: Provider sections with window details
- **Tooltip**: Full multi-line breakdown
- **Icon color**: Based on the quota pinned to the icon, otherwise on the most at-risk quota

## Testing a Provider

Test individual providers:

```bash
# Show all providers
clawmeter

# Show specific provider
clawmeter openai
clawmeter openai --json

# List provider status
clawmeter providers

# Enable/disable
clawmeter config enable openai
clawmeter config disable claude
```

In automated tests, use made-up replies and an injected transport, never a real account.

## Error Handling

Each provider's errors are isolated:

- One provider failing does not break the other providers.
- Present the provider's error and distinguish last-known data from a fresh successful read.
- Report HTTP 429 as the existing typed `provider.RateLimitError` (in `internal/provider/ratelimit.go`); the shared fetch policy manages the provider's requested cooldown. Do not retry around the limit or present a cached reading as a successful fresh check.
- Expired or unavailable data and indeterminate status should not be presented as healthy.

## Backward Compatibility

The existing `CLAUDE_CODE_OAUTH_TOKEN` environment variable and credential locations continue to work. The Anthropic provider auto-discovers these.

## Future Enhancements

1. **Plugin system**: Load providers from external `.so` files
2. **Custom providers**: User-defined providers via config
3. **Aggregated limits**: Track combined usage across similar services
4. **Budget tracking**: Track spend across paid providers
5. **Historical data graphing**: Usage readings are already stored locally by `internal/history` (bounded JSONL) and exportable as JSON lines with `clawmeter history --json`; graphing usage over time is still open
