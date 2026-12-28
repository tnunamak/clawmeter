# Command line

Journeys: `readings`, `forecast`, `programs-read-it`, `exit-code-for-monitoring`, `comes-back-later`, `second-account`, `history`, `settings`, `look-around`, `statusline-in-claude-code`, `statusline-in-tmux`, `hub-for-t3-code`, `update`, `after-an-update`, and the older `opencode-forecast`, `opencode-json-for-programs`, `opencode-comes-back-later`.

A person types a command and reads numbers, a forecast and an age. A program reads `--json`, `--agent` or the exit code. All must tell the same story, so a change to one output needs all of them. When a tool cannot report a reading, the agent line names it alongside any available quota, and names every missing tool if none have a quota.

- **Forecast:** the invented account has used a known share after a known part of its window. The expected percentage is worked out from those two, not from the program.
- **Age:** a reading that is no longer new must say so. `later()` moves the stored times; the command is then typed again as a person would. A reading dated in the future must also be marked stale in the JSON usage and view.
- **Same reading for all:** commands and the tray share one stored reading. Several journeys count the requests that reached the stand-in: a second command must not ask again.
- **Files of others:** `setup` changes the settings of Claude Code and tmux. The journeys start with a person's own lines in them and look for these lines afterwards, also after a second run and with a damaged file.
- **After an update:** the older program runs first, with settings, a second account, a hidden tool, a reading and the installed extension. Then the present program takes over the same home folder.

The three `opencode-` journeys wait once for a limit to reset in real time and use a plain local HTTP service. The forecast field of the older JSON shape holds a zero with a "stale" mark when the forecast is unknown; the claims read the canonical view.
