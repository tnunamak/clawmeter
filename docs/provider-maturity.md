# Provider maturity

Clawmeter uses a binary provider maturity model. An integration is either
**experimental** or it is not. Experimental means the live-user confidence is
below 90%, the producer
  contract is undocumented or unstable, or known semantic defects remain.

Current classifications are explicit metadata, not an inference from whether
an audit covered a provider:

| Providers | Maturity |
|---|---|
| Claude, Codex (`openai`), Gemini | not experimental |
| Alibaba Coding Plan, Alibaba Token Plan, Antigravity, DeepSeek, OpenCode, OpenCode Free, Grok (`xai`), Kimi, Kimi K2, Copilot, OpenRouter, JetBrains, Synthetic, z.ai | experimental |

A provider with no row here, such as Claude API and OpenAI API, is reported as
experimental.

The experimental group reflects the current provider audit's documented
contract or semantic risks. Alibaba Token Plan and Alibaba Coding Plan use a
console session created through Alibaba's official CLI, launched directly by
`clawmeter providers connect token-plan` for Token Plan, and a narrowly
allowlisted read-only quota operation; Alibaba has not
documented that operation contract as a public API, and no entitled Coding Plan
account has yet provided live quota-field validation. Antigravity has been validated against one live
consumer account. Its native source reads the structured, zero-turn `agy usage`
report because the remote quota summary has omitted an exhausted Gemini pool. Login
detection follows the keyring-era CLI (onboarding cache or legacy token file).
The five-hour pools reported on AI Pro and Ultra plans, where Gemini 4 Neon is
available, are covered by fixtures from the documented command shape but not
yet by a live paid-plan account.
Explicit token-file sources retain their account-scoped remote path; omitted
pools remain unknown. Native CLI execution and credential storage still need
live validation on macOS and Windows. Grok is experimental because
its live endpoint has omitted the usage percentage even while the account was
exhausted. DeepSeek is experimental because, although its `GET
/user/balance` contract is officially documented, no live entitled DeepSeek
account has yet validated the integration end to end; the provider also
exposes balance only — no utilization, spend, quota totals, or credential
expiry signal — so those fields are intentionally left unset rather than
inferred. The other group retains this project's existing live-validation
evidence. Maturity describes confidence in the integration, not whether
credentials were found or whether polling is enabled. The `providers`
inventory remains the place to see setup and polling state; quota rows and the
tray intentionally do not carry maturity labels.

Removing the experimental flag requires a deliberate metadata change backed by
focused tests and current evidence. CodexBar is useful executable prior art,
not provider authority. No live entitled-account validation was available for
the current experimental classifications.
