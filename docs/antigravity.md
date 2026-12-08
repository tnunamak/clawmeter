# Antigravity quotas

The native source runs `agy --log-file <private temp file> usage --json`. This
is the CLI's built-in quota command (agy 1.5.22 and later), not a model prompt.
CLIs that reject the `usage` subcommand get one retry with the older
`agy --print /usage --output-format json` form. Clawmeter requires a successful
`usage` report with explicit zero model turns and token counters. The CLI owns
its existing login and may perform its normal authentication refresh. Clawmeter
does not change saved settings or select a reasoning model. The private log
file keeps polling from adding a log per refresh to
`~/.gemini/antigravity-cli/log`.

Current `agy` builds keep the login in the operating-system keyring, not in a
file. Setup therefore treats the CLI as signed in when its onboarding cache
(`~/.gemini/antigravity-cli/cache/onboarding.json`) records completed
onboarding, or when the older `antigravity-oauth-token` file exists. Clawmeter
reads neither the keyring nor the token for this check. A signed-out CLI
(`Please sign in`, or `authentication required` from print mode) is reported as
"sign-in needed" and clears the prior reading. A location refusal and a Gemini
API-key session get their own messages; other failures stay generic.

Groups, model membership descriptions, bucket IDs, reset times, and durations
come from the report. There is no supported-model allowlist. New groups and
bucket IDs are retained. Unknown durations and absent reset times do not acquire
a guessed weekly forecast. The two original weekly bucket IDs keep their old
internal window names so existing pins and caches continue to match, and the
matching five-hour buckets are named `5h Gemini` and `5h Claude + GPT`. These
aliases do not determine labels, model membership, or supported buckets.

AI Pro and Ultra plans report a rolling five-hour bucket (`gemini-5h`,
`3p-5h`) beside each weekly bucket; Gemini 4 Neon is listed in the Gemini
group's model description on those plans. Clawmeter shows each bucket as its
own window, labelled from the reported window, for example `5 hours (Gemini)`
and `7 days (Gemini)`. An unused bucket can report a reset time of the Unix
epoch; that reset is treated as unknown rather than as a 1970 date.

Models inside one reported group share that group's limits. A balance for one
group says nothing about a missing group or about whether a model request will
succeed. `agy models` is a model catalog, not a quota report. Use `clawmeter
antigravity --json` for reported pool scope and measurements.

An unused window without enough elapsed time shows `est. 0% (from used so far)`.
Its evaluated JSON forecast retains `state: warming` and adds
`reason: no_usage`; the sibling `estimate` object carries `pct: 0` and
`basis: used_pct`. This is a display estimate, not a pace projection. A zero
reading with a mature, known window can still project zero under the existing
formula.

The command has a 25-second outer timeout, a 20-second CLI timeout, and a 1 MiB
output limit. It runs in a private temporary directory. Automatic CLI updating
is disabled for this command. Private PATH launchers reject ordinary `open` and
`xdg-open` sign-in requests; this is not an operating-system browser sandbox.
Errors do not expose raw CLI stderr. Owned process groups are stopped on Unix;
Windows uses a kill-on-close job and tree cancellation. These paths have not
been validated against a live Windows or macOS login.

An explicit `token-file` source never invokes the ambient CLI login. It uses
the selected token's remote quota summary. That endpoint can report fewer pools
than the CLI; missing pools are unknown, not unused. A failing native CLI query
does not silently fall back to that incomplete summary.

Structured response changes can still require an adapter update. Missing or
malformed utilization and unrecognized command reports fail rather than
becoming zero usage. New model names alone do not require a code change.
