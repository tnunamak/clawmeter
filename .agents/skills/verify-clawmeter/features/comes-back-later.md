# Comes back later

## Sub-features

- Single-provider refresh: a temporary failure retains the observed number and age.
- A later successful refresh replaces it with a fresh number.

## How to get to it (user POV)

Run `clawmeter status --provider opencode --plain` when the provider stops answering, then repeat when it is restored.

## Driving it with the CLI harness

```sh
python3 .agents/skills/verify-clawmeter/scripts/verify.py comes-back-later --evidence-dir artifacts/verify-clawmeter
```

The real CLI receives 100%, then the local stand-in responds 503 past reset. Compare the stale output and retained timestamp to its original reading. Restore 35%; verify the fixture received another request and the new reading is fresh.

## Gotchas

The aggregate command may reuse its existing poll cache; use the explicit single-provider path. The short test shows “just now” with the stale timestamp, not an hours-old age. It does not qualify actual provider outage/backoff.
