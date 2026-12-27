---
name: verify-clawmeter
description: Build Clawmeter and prove CLI readings, quota forecasts, program output and recovery through isolated provider fixtures. Use when a change affects these user journeys.
---

## Launch

From the repository root on Linux or macOS, with the Go version in go.mod, make and Python 3 with the jsonschema package (without it: write `uv run --with jsonschema python3` in place of `python3`; uv downloads the package and keeps it in its own cache):

```sh
make build
./clawmeter --version
python3 .agents/skills/verify-clawmeter/scripts/verify.py all --evidence-dir artifacts/verify-clawmeter
```

The build uses the checkout, not an installed binary. The harness uses its absolute path, creates its own fresh HOME/XDG and coding-tool config directories, and binds a new loopback port per case. It disables the other providers at this version, turns off updates/history, and supplies only disposable OpenCode service metadata. No sign-in, live account, existing daemon or tray is used. Add each new provider to `DISABLED` in the script; until then the run fails, because it accepts no provider but the fixture.

## Doctor

`./clawmeter --version` must show the checkout build. If the run reports BLOCKED for the fixture, check that binding an ephemeral loopback TCP port is allowed. If jsonschema is unavailable, provide it in the verification environment (not as a Clawmeter dependency). Never substitute a live provider.

## Drive

See [the feature map](features/README.md). Each journey is independently runnable:

```sh
python3 .agents/skills/verify-clawmeter/scripts/verify.py forecast --evidence-dir artifacts/verify-clawmeter
python3 .agents/skills/verify-clawmeter/scripts/verify.py json-for-programs --evidence-dir artifacts/verify-clawmeter
python3 .agents/skills/verify-clawmeter/scripts/verify.py comes-back-later --evidence-dir artifacts/verify-clawmeter
```

After building, all three take about 45 seconds, because each waits once for a limit to reset. On a computer too slow for that wait the run says BLOCKED; run it again. Every CLI invocation has a 30-second bound. PASS lines are assertions about the result, not just status codes. A failed assertion or blocked prerequisite returns nonzero.

## Evidence & cleanup

Every invocation writes numbered command/exit/stdout/stderr transcripts into a fresh subdirectory of the evidence directory; retain these alongside the PASS/FAIL console output. The harness closes only its own HTTP server and deletes only its disposable HOME. Evidence survives. To test a changed product, rebuild it before running the relevant journey. Record the exact commit and build version with the evidence.

When a user journey changes, change its feature file and its claims in the same commit, and break the journey once to see the claim fail.
