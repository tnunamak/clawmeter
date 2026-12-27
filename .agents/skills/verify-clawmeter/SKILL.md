---
name: verify-clawmeter
description: Prove Clawmeter in the built program, through the command line, the tray menu and the browser extension, against stand-ins for every service. Use before you hand over a change that a user of Clawmeter can see, or to check the whole product before a release.
---

## Launch

From the repository root on Linux, with the Go version in go.mod, make and `uv`:

```sh
make build-tray
uv run --no-project --with jsonschema --with jeepney --with websockets python3 .agents/skills/verify-clawmeter/scripts/verify.py all --evidence-dir artifacts/verify-clawmeter
```

`all` takes about a minute. A run prints one line for every claim: PASS, FAIL or BLOCKED, and exits 0 only if all passed. In place of `all`, name one or more journeys from [the feature map](features/README.md).

**Build again after every change.** The journeys test the file `./clawmeter`, which also contains the extension. The run is BLOCKED if a source file is newer than it.

## How a journey works

Each journey has its own closed space (`bwrap`): a new home folder, no network, and no host session bus. Tray journeys start their own private session bus when they need one. Nothing is installed on your computer, and no real login, tray, browser profile or running Clawmeter is touched. The space sees the rest of the computer read-only, without your home folder; it can write only to the evidence folder. One step happens outside it: `after-an-update` builds the older version with your `go`, which may fetch modules. Inside:

- `outside.py` answers for the services with recorded shapes and invented values. The program reaches it through an HTTPS proxy setting and a throwaway certificate, so the program is the unchanged build. A request to an unknown host is refused and fails the claim `asks-no-one-else`. The claim sees requests that go through the proxy setting and don't call themselves Chrome; any other finds no network.
- `computer.py` is the person's computer: `run()` types a command, `sign_in_codex()` and the like put invented logins in place, `later(minutes)` moves all stored times back, so that nobody waits.
- `desktop.py` is a panel: it reads the tray icon, its menu and the notices over D-Bus, and clicks entries by their words.
- `browser.py` starts Chromium without a window, with the extension that `clawmeter setup --browser-extension` installed.

The claims compare with the invented values, never with another output of the same program alone.

## If something is BLOCKED

The line names what is missing. `bwrap`, `git`, `go`, `dbus-daemon`, `tmux` and Chromium are needed; without the last two only their journeys are blocked. `after-an-update` builds the older version it updates from and needs that tag (`git fetch --tags`). Do not install packages without a yes from the computer's owner, and never use a live account in place of a stand-in.

## Evidence

Each journey writes a new folder under the evidence folder: `journey.txt` with the claims, each command with its output and exit code, the requests to the services, what the tray printed. The three `opencode-` journeys also keep their own `journey.txt` with the child exit code, output, errors and completed claim report, and one file per command. Name the commit and `./clawmeter version` in your report. Report BLOCKED as blocked, and name what the map lists as not covered if your change touches it.

## When you change a journey

Change its claims, the map and the product in one pull request. Then break the product once at that place, build, and see the claim fail. Extend a journey by the next thing a person would do there; do not add a check for one known fault.
