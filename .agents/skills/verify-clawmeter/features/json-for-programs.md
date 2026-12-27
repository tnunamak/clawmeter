# JSON for programs

## Sub-features

- Published schema; screen, JSON, and agent usage/forecast agreement.
- Unknown forecast is not numeric zero; synthetic private values are absent.

## How to get to it (user POV)

Run `clawmeter --json` or `clawmeter status --agent`.

## Driving it with the CLI harness

```sh
python3 .agents/skills/verify-clawmeter/scripts/verify.py json-for-programs --evidence-dir artifacts/verify-clawmeter
```

Compare the fixture's 50% and 25% with the terminal, raw usage, canonical view and agent quota lines. Validate the response against docs/schemas/status-v1.schema.json. Inspect the canonical forecast state before treating percent as a number. Check stdout for the synthetic token, mail marker and fresh home path. Cross a reset to check the unknown state.

## Gotchas

The legacy forecast object can represent a stale forecast with a zero placeholder and an explicit stale indicator. Use the canonical view state/pct, not that placeholder. Only the tested provider and fixture fields are covered; not a general privacy audit.
