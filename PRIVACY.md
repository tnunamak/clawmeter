# Privacy Policy

Clawmeter is a local quota/status tool for AI coding services. It does not include analytics, advertising, crash reporting, telemetry, a Clawmeter account, or a Clawmeter-operated backend.

## Credentials

Clawmeter reuses credentials that the provider's own tools already store locally, or API keys that you explicitly configure. It does not ask for provider passwords.

| Provider | Credential source | Notes |
| --- | --- | --- |
| Claude | Claude Code's native credential source, plus any config directories you explicitly enroll | May refresh OAuth access. File-backed profiles write only the exact credential file they were read from; environment and macOS Keychain credentials are never written by Clawmeter. |
| Codex/OpenAI | Codex CLI and `auth.json` in the native or explicitly enrolled Codex home | Clawmeter prefers the local Codex app-server and may read the selected `auth.json` for read-only usage/reset-credit fallbacks. It never writes Codex credentials. |
| Antigravity | `~/.gemini/antigravity-cli/antigravity-oauth-token` | When the access token expires, Clawmeter reads the refresh token, discovers the OAuth client from the installed `agy` binary, and requests a new access token from Google. The refreshed access token stays in memory; Clawmeter does not rewrite the login file. A new Clawmeter process may refresh again after the usage cache expires. |
| Gemini | `~/.gemini/oauth_creds.json` and Gemini settings | May refresh an access token for API requests. |
| GitHub Copilot | Clawmeter config, `COPILOT_API_TOKEN`, the `hosts.json` that GitHub Copilot's editor plugins keep (for example `~/.config/github-copilot/hosts.json`), or sources you enroll | Read only; sent to GitHub's API. |
| Kimi | Kimi config, `KIMI_ACCESS_TOKEN`, or `KIMI_K2_API_KEY` | OAuth mode may refresh access tokens in memory only; Clawmeter does not rewrite Kimi's credential file. |
| OpenRouter | `OPENROUTER_API_KEY` or config | API-key based. |
| DeepSeek | `DEEPSEEK_API_KEY` or config | API-key based, read-only. Clawmeter calls only DeepSeek's documented `GET /user/balance` endpoint and reads the returned account balance; it never spends, tops up, or rotates the key. |
| Alibaba | Model Studio console sessions, `ALIBABA_CODING_PLAN_API_KEY`, `BAILIAN_CODING_PLAN_API_KEY`, or explicitly enrolled sources | Coding Plan and Personal Token Plan stay separate. Generic DashScope keys are not sent to Coding Plan quota endpoints. |
| Grok/xAI | `auth.json` from `grok login` (in `~/.grok`, `GROK_HOME` or an enrolled directory), or `XAI_MANAGEMENT_API_KEY` or config, with optional `XAI_TEAM_ID` | Read only. |
| JetBrains AI | The IDE's `AIAssistantQuotaManager2.xml` | Read from disk; no network request. |
| OpenCode | The local OpenCode service's `service.json`, or `OPENCODE_API_KEY` | The service password is sent only to a service on this computer; the API key only to `opencode.ai`. |
| OpenCode Free | OpenCode's local database and model list | No credential and no network request. From assistant records it selects only model IDs, times, token counts and errors. |
| Synthetic | `SYNTHETIC_API_KEY` or config | API-key based. |
| z.ai | `Z_AI_API_KEY` or config | API-key based. `Z_AI_QUOTA_URL`, `Z_AI_API_HOST` and `Z_AI_REGION` choose where the key is sent. |
| Claude API and OpenAI API credits | No credential of their own | Readings from the browser extension. OpenAI API also uses the ChatGPT login in Codex, as described under Network Requests. |

Each provider credential goes only to that provider (the GitHub Copilot token goes to GitHub's API). Clawmeter does not send provider credentials to Tim Nunamaker, SignPath, or any Clawmeter service.

## Network Requests

Clawmeter contacts provider-owned APIs to fetch quota, usage, account, or rate-limit status for enabled providers. These requests go to the provider you configured. For Antigravity, Clawmeter may refresh an expired access token through `oauth2.googleapis.com`, then calls Google's read-only `loadCodeAssist` and `retrieveUserQuotaSummary` methods. It does not submit prompts or consume model quota.

If Codex is signed in with ChatGPT, Clawmeter also asks `chatgpt.com`, with that login, which API organizations the account can link, what API credit ChatGPT Pro or Business offers it, and whether each organization is linked. These are read requests; Clawmeter never links an organization or claims credit. Turn them off with `clawmeter config disable openai_api`.

The tray, and `clawmeter status` when it fetches fresh readings, read the public status pages of the configured providers that have one: `status.anthropic.com`, `status.openai.com`, `www.githubstatus.com` (Copilot) and `status.openrouter.ai`. The tray does this at start, every 15 minutes and when you choose Refresh Now. These requests carry no credentials.

If GitHub's command-line tool `gh` is installed, the tray uses it to decide whether to offer **Star clawmeter on GitHub**: it runs `gh auth status` and, if you are signed in, asks GitHub whether you have already starred `tnunamak/clawmeter`. This happens at tray start, and again when the tray is opened or refreshes and the last check is more than 10 minutes old. `gh` makes the requests with its own login; Clawmeter never reads that token. It stars the repository only when you click the item.

Only if you turn on announced Codex resets (`clawmeter config set codex_reset_announcements true`, off by default), Clawmeter reads a third-party feed of posts about Codex usage resets at `https://codex-resets.com/api/v1/status`. It makes this request only when a Codex source is configured, at most about every 15 minutes, with a plain GET that carries no credentials and no account identifiers. The feed's host can see your IP address, as with any web request. Turn it off with `clawmeter config set codex_reset_announcements false`.

Clawmeter also checks GitHub Releases for application updates. The tray performs periodic update checks, and users can trigger update checks manually from the app. These requests go to GitHub's public API for `tnunamak/clawmeter` release metadata and do not include provider credentials.

The Windows installer exposes an automatic update-check option. Automatic update checks can also be disabled later in local config:

```bash
clawmeter config set check_for_updates false
```

Release downloads, checksums, and installer verification are served by GitHub Releases.

## Local Files

Clawmeter stores its own configuration and cache locally:

- Config: OS user config directory, for example `~/.config/clawmeter/config.yaml` on Linux.
- Cache: OS user cache directory, for example `~/.cache/clawmeter/usage.json` on Linux.
- Usage history: monthly JSONL files under the cache directory's `history/` folder.

The usage cache stores derived quota/status data, recent provider errors, and opaque source-revision fingerprints so the tray and CLI avoid excessive polling and never reuse one account's data for another. For environment-backed sources, that fingerprint is a one-way SHA-256 hash of the selected route and high-entropy API credential. Raw credentials, environment-variable names, credential paths, account IDs, and email addresses are not stored in the cache. The cache file is private to the OS user (`0600` on Unix), and ordinary reads reuse fresh cache entries for one configured poll interval (300 seconds by default).

By default, successful quota refreshes are also appended to `history/usage-YYYY-MM.jsonl`. These local records contain the displayed provider source label/ID, window, used percentage, reset time, reading time, and age. They do not contain credentials, email addresses, account IDs, or source-revision fingerprints. Files are private to the OS user (`0600`), rotate monthly, and share a 50 MB total size cap. Unchanged readings get at most one heartbeat per hour. Disable recording with `clawmeter config set usage_history false`, or skip it for one status refresh with `--no-history`. Read records with `clawmeter history --json`; reading history does not make network requests.

API credit pool snapshots are also stored in the user cache directory as `claude-api-credits-<first 16 hex characters of the pool hash>.json`. They include organization name, currency, balance, credit grants and expiry, month and daily spend, observation time, plan name, and monthly credit. The pool identity is an unsalted SHA-256 hash of `clawmeter-api-pool` plus the organization ID; a plan link uses a salted hash. Neither stores the raw organization ID or browser cookies. When an organization answers that it has no credits, its file holds only the pool hash and the observation time.

The optional extension unread-status file `claude-api-unread.json` keeps up to 20 hashed pool IDs, fixed parser field/problem words and observation times, not answer values, account names or credentials; a later good reading, or an answer that the organization has no credits, clears its entry.

The announced-reset feed reading is stored as `codex-reset-feed.json` in the cache directory. It holds the feed's ETag, when the feed was last read, and the scheduled reset it listed. It holds no account data and no raw response.

Claude reset grant snapshots are stored the same way as `claude-web-resets*.json`. They hold reset expiry times, the next monthly API credit date when there is one, the observation time, the Claude source they belong to, and a salted hash of the organization ID.

Claude Duet bonus readings are stored as `claude-duet*.json`: the weekly credit and what is left, its reset and end times, its state, the observation time, the Claude source and a salted hash of the organization ID; also when Claude Code's own usage read last reported a Duet bonus, and when the browser was last signed out of claude.ai.

OpenAI billing readings from the extension are stored in `openai-api-credits/`: the organization's name, balance, credit grants and expiry, offer and subscription terms, link state, observation times, and hashes of the organization and ChatGPT account IDs.

So that a restart does not repeat a usage warning, the tray keeps `thresholds.json`: for each quota window, the source's name in Clawmeter, the window, the percentage last used to decide a warning, its reset time, and the reset time first seen for the period (`held_until`). After a sharp fall it also keeps that low percentage and when it was read, and where the source can tell which account it reads, a digest made from that account's identifier, or from the key or token used to read it (`account_digest`), so that another account gets its own warnings. For Codex, the digest is derived from the saved login's workspace identifier (when available) and email address, or the email address alone if no workspace identifier is available, not the token. Renewing that login's token keeps the same digest; a different account replaces it when its reading is recorded. Neither raw identifier is saved there. The record survives a tray restart; on the next write, samples whose reset time was more than 24 hours ago are omitted. `tray.lock` is an empty file that stops a second tray from starting.

The extension folder Clawmeter installs holds `pairing.json`, a random token readable only by you. The extension sends it with each reading, and Clawmeter refuses readings that carry any other token, so another OS user's browser on the same computer cannot post into your Clawmeter. A browser still running a copy of the extension from before pairing sends no token, so Clawmeter accepts tokenless readings until the first reading with your token arrives; `claude-extension-paired.json` in the cache directory records that moment, and from then on a token is required. Clearing the cache reopens that window until the next reading with your token, about a minute later.

## Browser Extension

The optional Clawmeter browser extension reads Claude data that your signed-in browser can already see and sends it only to Clawmeter on the same computer. It can also read OpenAI API billing, but only after you turn that on.

- **What it reads.** Once a minute, it reads your organizations, their reset grants and their weekly Claude Duet bonus from claude.ai, and your organizations, prepaid credit balance, credit grants, and usage costs from the Claude Console (platform.claude.com). For an organization whose usage answer has a reset-grant section, it also reads, about once an hour (sooner after a failed try), whether the plan is linked to a Console organization and when its next monthly API credit arrives. It reads claude.ai from inside each open claude.ai tab, because claude.ai refuses the extension's own requests. It reads the Console from inside each open Console tab and with the browser's main session. Tabs in different containers, where the browser has them, can be signed in to different accounts; ordinary tabs share one account.
- **OpenAI billing (off until you turn it on).** **Connect OpenAI billing…** in the popup asks your permission for platform.openai.com and opens its billing overview. On pages there, the extension wraps the page's `fetch` and `XMLHttpRequest` so that it can copy the answers to requests the page itself makes for credit grants (`api.openai.com`) and for subscription offers and linked organizations (`chatgpt.com`). From a request it reads only the address, the method and the `OpenAI-Organization` header; it reads no cookies or login token and sends OpenAI no requests of its own. It sends Clawmeter the organization's name, balances, grants, offer terms and link state, with organization and account IDs only as hashes. To stop it, withdraw the platform.openai.com permission in the browser's extension settings.
- **Where it sends it.** Only to `http://127.0.0.1:17344`, the Clawmeter app on your computer. The extension makes no other network requests. Nothing goes to Tim Nunamaker or any other party; Anthropic receives only the read requests above.
- **What it never touches.** It does not read or store cookies, passwords, chat content, prompts, or browsing history, and it does not change claude.ai or the Claude Console. It opens a tab only when you click **Open a pinned tab**, **Connect OpenAI billing…** or a link in its popup. Your browser attaches its own Claude session to the requests, as it does when you open those pages yourself.
- **What it keeps.** The extension stores only the latest daily Console cost totals for each organization, keyed by a hash of the organization ID, in the browser's extension storage. It refreshes them every 30 minutes rather than every minute. They stay until the organization disappears from the Console, you sign out of the Console, or you remove the extension. Beside them it keeps when each organization was last listed and, during an update, which version it reloaded for. For its toolbar popup it also keeps the result of the latest check (organization names, balances, reset counts and errors) in session storage, which is in memory only and is cleared when the browser closes. Clawmeter stores the derived snapshots described under Local Files.
- **Permissions.** `alarms` runs the once-a-minute check. `storage` holds the cost cache and the popup's latest check. `scripting` runs the reads inside open claude.ai and Console tabs, and the OpenAI billing reader if you turn it on. Host access to claude.ai and platform.claude.com is for the reads above, and to `127.0.0.1` for sending to Clawmeter. Access to platform.openai.com is optional and asked for only by **Connect OpenAI billing…**.

Remove the extension from the browser's Extensions page to stop all of this. Clawmeter keeps showing the last saved readings, marked with their age.

Uninstalling Clawmeter removes installed binaries and shortcuts according to the installer. Local config and cache files may remain unless you delete them manually.

## T3 Code Hub

`clawmeter hub` runs only when you start it. It needs a management key that you choose, and it serves plain HTTP only on a loopback address. It answers T3 Code with the Claude and Codex readings in the usage cache. With each account, it gives the account's email so that T3 can match the account with its own login. For Codex, it also gives the ChatGPT workspace ID and plan, read from the ID token that Codex saved in `auth.json`. For Claude, it asks Anthropic's `GET /api/oauth/profile` endpoint with that account's token, and keeps the email only in memory until the login changes. It never returns tokens, never forwards T3's requests, and never writes these values to disk.

## How To Disable Providers

Disable a provider:

```bash
clawmeter config disable openai
clawmeter config disable claude
```

Inspect provider setup:

```bash
clawmeter providers
clawmeter doctor
```

## Third Parties

Clawmeter uses open-source dependencies listed in [Third-party components](docs/third-party-components.md).

Windows release signing is planned through SignPath Foundation if Clawmeter is accepted. Signing does not give SignPath access to user credentials or runtime quota data; SignPath receives release artifacts submitted by the GitHub Actions release workflow.
