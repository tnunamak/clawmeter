# Machine interface

Clawmeter's supported automation boundary is its executable JSON interface. The Go
packages remain internal so provider implementation details can change without becoming
an SDK compatibility burden.

## Status

```bash
clawmeter --json
```

The response follows [`status-v1.schema.json`](schemas/status-v1.schema.json). This is
the interface for quota-aware tools such as agent orchestrators and status-line helpers.
Provider failures are represented inside the affected provider's `usage` object; a
successful process exit does not imply that every provider refreshed successfully.
With no active providers, the v1 envelope contains `providers: {}` and
`error: "no active providers"`; the process still exits successfully and writes
nothing to stderr. `status --agent` is plain text, not JSON; with no active quotas
it says `Quota: no active quota data`.
Status JSON is local automation data, not a redacted issue-report artifact; use the
diagnostic command below when sharing troubleshooting output.

Source enrollment changes apply after restarting a running tray.

The top-level `view` object names every source in display order, and its
`accounts` keys are source keys. A single source with no reading yet has a
provider object that carries only `maturity`, a `view` whose reading state is
`unavailable` with reason `no reading yet` and, for a Claude source, `duet_bonus`, so `view.accounts` never names a source that `providers` omits.
Its `usage` is absent, which means no reading, not zero use. `view.worst` names the
most at-risk window. Urgency is that one fact; `accounts` and each account's
`windows` stay in display order.

When a family has more than one enrolled source, its provider object keeps the legacy
family key and adds a `sources` array. Each array item has a `source` object
with the configured `id` and optional `label`, plus that source's `usage`, `forecast`,
`status`, `view` and `duet_bonus` where they exist. The array is sorted by source
ID and is never aggregated; `view.accounts` retains display order. A single source keeps the existing shape. Source IDs and
labels are user-chosen display metadata and are emitted deliberately. Clawmeter rejects
common path, email, known key-prefix, and long high-entropy forms, but users must not put
secrets or account identifiers in them. Credential references and discovered paths,
tokens, emails, and account identifiers are not emitted. Raw fetch errors are reduced to
a closed, non-secret message before entering status output or the cache; provider-authored
status messages may still be present.

Consumers should:

- require a supported top-level `schema_version`;
- treat missing providers, provider errors, and stale readings as distinct from zero use;
- ignore unknown fields;
- use `usage.windows[].name` as the key into `forecast.windows`, when that entry
  exists. A window with no known reset has no entry, and if no window has one,
  `forecast` is absent. Read `projected_pct` only when `indicator` is a
  percentage; `stale` and `unknown` indicators carry a numeric zero placeholder
  for compatibility, not a forecast;
- impose their own timeout when invoking Clawmeter.

A fresh usage reading can still have an unknown forecast. In particular, a
monthly quota with an unknown start can omit `usage.stale` and report legacy
`indicator="unknown"`. An absent `usage.stale` means false; use the source's
evaluated `view.reading.state` as the freshness field. One window can be stale
despite its account's fresh reading (too old, dated in the future, or missing
its observation time). That window carries its own `reading` with state `stale`,
a reason and its `observed_at` if known; `--agent` gives it `status=stale` and
`data=stale`. A stale account's windows inherit that stale reading state.
`--agent` lists under `unavailable=[...]` accounts with failed or expired readings
and no retained quota windows, explicitly enabled sources with no reading
(`state=unavailable`, `reason="no reading yet"`), and successful readings that
reported no usage data (`state=fresh`, `reason="no usage reported"`). An account
with retained quota windows appears in `quotas=[...]` with its reading state
instead. A reading that reported no usage is not a failed read or zero quota
usage. A stale empty reading is listed as `state=stale`
with its stale reason. JSON `view.reading` carries the same state and reason,
including `login expired` if the expired reading had no error text.
Accounts with balances, credits or local usage keep their own summaries;
prepaid balances are under `balances=[...]`, except those of accounts whose
reading failed or expired. A stale reading can carry a known forecast for up to
one hour after its observation time. That estimate uses the earlier reading, so
check the state before acting on it. Consumers must not treat
`projected_pct=0` as a prediction of zero use. Prefer the matching window in
that source's evaluated `view`: require `forecast.state="known"` and a present
`forecast.pct` for a pace projection; otherwise map the projection to null.
When present, the additive `estimate` object gives a display-only number such
as `{ "pct": 3, "basis": "used_pct" }` when no pace projection exists. Consumers must not
promote that estimate to a pace projection. `--agent` reports it as
`estimate=3%` with `forecast_basis=used_pct`. Legacy-only consumers must
validate the percentage indicator before reading `projected_pct`, rejecting
`unknown` and `stale`. No legacy field is renamed or removed.

Known forecasts use the average utilization rate from the start of the quota
window to the reading's observation time. They do not measure recent demand or
predict workload changes. Each account's `view.windows[].forecast.basis` is
`average_since_reset`, and `--agent` emits `forecast_basis=average_since_reset`.
The `on_track`, `tight`, `at_risk`, `lasts`, and `runs_out` values are conditional
on that average pace continuing. An observed `out` is a separate fact in JSON; in `--agent`, it appears as
`status=at_risk` with `runs_out=now`.
Plain output, menu rows, statusline and summary text label that basis; the
compact table uses a shared forecast legend. Precise agent percentages use
`<90%`, `>90%`, `<100%` or `>100%` when rounding would hide the threshold side.
JSON percentages retain two-decimal rounding, so consumers must read explicit
forecast and exhaustion states rather than derive states from rounded numbers.

Re-rendering a cached reading preserves its rate and projected percentage;
the exhaustion estimate counts down from its observation time. Once that
estimate passes, exhaustion is `unknown` until another reading establishes it.
Reset-announcement eligibility uses the same evaluated window and the configured
reading age, not the one-hour retained horizon above. Feed expiry and announcement timing still use the render clock.
Usage readings with missing or future observation timestamps cannot establish a
forecast or exhaustion. A future-dated reading with quota windows or
without any usage is stale; its reason is `observation time in future`, or
`cache expired` when it was read back from the cache.
A window whose reset has passed has `forecast.state="stale"` in the v1 JSON,
even when the account reading is fresh. Its legacy indicator is `stale` and
its exhaustion state is `unknown`; the closed v1 enum has no `pending` value.
A reading older than the reading age (`config.ReadingMaxAge`:
two configured poll intervals plus one minute) is stale: it keeps a forecast only as
the one-hour retained forecast above, and it never reports a window out now.
Copilot's UTC calendar quotas use the actual month length. Other monthly quotas
without an established start withhold forecasts; the word `monthly` does not
establish a 30-day interval.

### Claude Duet weekly bonus

Each Claude source in `clawmeter status --json` and `clawmeter claude --json`
carries `duet_bonus` (schema `$defs/duet_bonus`). A tool that runs Claude Duet
work must start it only while `duet_dispatch_allowed` is `true`, and must run at
most one Duet job at a time per account. While that work
runs, the tool must read the flag at least once a minute and stop the work
within a minute of the flag turning `false`. Clawmeter can't stop running work;
its margin holds only under this contract.

The browser extension reads the bonus from claude.ai's usage response once a
minute, with the browser's claude.ai sign-in and no HTTP cache. It reads from
inside an open claude.ai tab; without one it tries a direct request, which
claude.ai usually refuses. Each reading is dated from before its
request, so a slow request never makes it look newer. The extension runs on
this computer, so a reading dated after it arrives is refused. Clawmeter keeps
no other copy and judges the saved reading's age each time it prints. For a
tracked organization, a usage read that has no bonus, a bonus Clawmeter can't
read, or a reading with a time it can't accept replaces the saved reading at
once with one that has no balance, even if it arrives late. Only a reading
strictly later than that can bring a balance back. A post that names no
organization, or that Clawmeter can't parse at all, changes nothing; the last
reading then stops counting when it is 3 minutes old.

Claude Code's own usage response (`/api/oauth/usage`, read with the Claude
Code login) has a `maple_sundial` field for the same bonus. As of 2026-12-07 it
is null for every account, so the bonus needs the browser. Clawmeter checks
that field on every Claude poll. When the field is not null, readable or not,
Clawmeter records the time as `oauth_reported_at`, and the Duet line says when
Claude Code last sent it.
That report never sets `duet_dispatch_allowed`: it waits until the real data
has been seen and checked.

The flag is `false`, and `balance`, `weekly_credit` and `week_resets_at` are
left out, when the reading is missing, 3 minutes old or older
(`max_age_seconds`), from before a weekly reset or the promotion's end, or
followed by a claude.ai sign-out. It is also `false` on a live reading when the
weekly reset time is unknown, within 5 minutes of the promotion's end, when
claude.ai marks the bonus unavailable, or when the spendable balance (the weekly
remainder, or the daily remainder if smaller) is $15 (`margin_usd`) or less.
`reason` names the cause.

The $15 margin covers one Duet job over the longest time Duet can run on one
reading: 3 minutes of reading age, plus 1 minute to recheck, plus 1 minute to
stop. At the highest spend seen so far, about $2.30 a minute, one job spends
about $12 in those 5 minutes. Two jobs at that rate spend about $23, which can
pass $0 and use plan limits, so the margin does not cover a second job at the
same time. The amount is interim while spend per job is measured.

When the browser closes, claude.ai stops answering, or the Clawmeter app
stops, no new reading arrives. Within 3 minutes the flag turns `false` and
stays `false` until claude.ai answers again.

The flag says only that the bonus has room. It does not say that a given piece
of work is paid by the bonus. Claude's terms leave some modes out of the bonus,
such as Cowork, Claude Code launched from Duet, fast mode, Fable and long
context. Work in those modes spends plan limits whatever the flag says, so a
Duet runner must not use them. Clawmeter can't see which mode work runs in.

## Provider diagnostics

```bash
clawmeter providers diagnose codex --json --pretty
clawmeter providers diagnose all --json
```

The response follows [`diagnose-v1.schema.json`](schemas/diagnose-v1.schema.json).
Diagnosing one provider without `--raw` looks at its default source only, not the other
sources you added. It performs a live probe through Clawmeter's normal quota-fetch path
when its setup is ready, even if normal polling is disabled. Diagnosing `all` probes only
providers Clawmeter would normally poll and reports setup state for the others.
Claude is asked at most once per login every 4 minutes on one machine. A probe within that
time sends nothing and reports `attempted: false` with outcome `skipped`. A good reading
from a probe is saved, so `clawmeter status` and the tray show it.

Diagnostic output is designed for local troubleshooting and issue reports. It includes
quota percentages, reset times, balance remaining values, and reset-credit counts that
Clawmeter already displays. It never includes auth tokens, cookies, emails, account or
organization IDs, raw provider responses, raw request bodies, or raw error text. Errors
are reduced to a closed category and safe message.

Provider identity is the canonical provider key, without account- or source-derived
display metadata. Quota windows and balances are numbered. A window name is included
only when it belongs to Clawmeter's safe vocabulary. Fixed names are allowlisted;
Anthropic's model-scoped weekly names are included only when they match the
bounded Claude family/version shape such as `7d Fable 5.1` or `7d Claude 4
Sonnet`. Other provider-supplied labels are omitted because they could contain
account-specific text.

The diagnostic never invokes quota-reset redemption or other quota-consuming actions.
Providers that normally refresh expired local OAuth credentials may do so during a live
probe, just as they do during an ordinary Clawmeter refresh.

## Usage history

```bash
clawmeter history --json [--since 168h] [--provider claude]
```

The command prints one JSON object per line in reading-time order and reads only
local files. A successful empty result is empty stdout and exit 0. Invalid
arguments or unreadable history return a nonzero exit and an error on stderr.
Each line
follows [`history-v1.schema.json`](schemas/history-v1.schema.json). `reading_time` is
when that quota window was read; `recorded_at` is when Clawmeter wrote it;
`age_seconds` records the reading's age at write time. `account` is the source label
shown by Clawmeter, falling back to its source ID. `source` is that source ID. The
history does not contain credentials, account IDs, or email addresses. The
optional `observation_source` names how the reading was observed (for example,
`statusline`); it is absent when no observation method was reported. A zero
`window_minutes` means Clawmeter has no duration for that quota window.

Clawmeter records successful readings by default in monthly JSONL files beside
`usage.json`, with mode `0600`, a 50 MB total cap, and hourly heartbeats for unchanged
windows. Turn recording off with `clawmeter config set usage_history false`; use
`--no-history` on a status refresh to suppress recording for that invocation.
Re-enable it with `clawmeter config set usage_history true`.

A malformed final record without a newline is treated as an interrupted write:
reads skip it, and the next append truncates only those final bytes under the
history lock. Complete records without a final newline are preserved and given a
newline before appending. Malformed newline-terminated records, interior corruption,
and unsupported schema versions return an error without changing history files.

After a clock rollback, future `recorded_at` values remain in the history but do
not control deduplication. The latest record at or before the current time is the
heartbeat anchor; if none exists, the next successful observation starts one.
Retention removes non-current month files in filename order, including future
months, before trimming the current month to the total byte cap.

## Compatibility policy

All three interfaces use an integer major `schema_version`:

- adding optional fields does not change the version;
- removing fields, changing their meaning or type, changing required structure, or adding
  values to a closed enum bumps the version;
- consumers must ignore unknown fields and reject unsupported schema versions;
- Clawmeter keeps committed success and partial-failure fixtures for each current schema.

Schema files describe the stable interoperability contract, not every incidental field
that a provider may add to its internal response.

### OpenAI API credit grants

A grant in `api_credit_balances[].grants` and a group in its
`expiry_schedule` carry `subscription_benefit: true` when Clawmeter infers it
is the credit a linked ChatGPT subscription paid into that organization.
OpenAI lists no grant source, so this is an inference, not a verified source.
It needs the same organization's active linked benefit terms (not an unclaimed
offer) and exactly one grant that expires at the benefit period's end, was
granted within that period, and is no larger than the period credit (the first
period after a link is prorated, so a smaller grant still qualifies). If any
of that is missing, the field is left out.

When a linked benefit has active renewal terms and its reading is as fresh as
its organization's balance (both current, or both stale and read in the same
minute), the balance's `text` also names the next period's credit, and that
benefit's `text` is empty. The benefit's other fields, including `state`, are
unchanged. A folded stale benefit keeps its `action_url` in JSON.
