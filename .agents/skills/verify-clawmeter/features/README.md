# What a user of Clawmeter can do, and which journey shows it

Every way in, tested or not. Details: [command line](command-line.md), [tray](tray.md), [browser extension](browser-extension.md), [services](services.md).

| Way in | Journey |
|---|---|
| `clawmeter`, `status`, `clawmeter <tool>`, `--plain`, `--provider`, `--source`, `--all` | `readings`, `forecast`, `opencode-forecast`, `second-account`, `every-service` |
| `--json`, `--agent` | `programs-read-it`, `opencode-json-for-programs` |
| `--check` | `exit-code-for-monitoring` |
| `history`, `--no-history` | `history` |
| `statusline`, `setup --claude-statusline`, `--tmux`, `--dry-run` | `statusline-in-claude-code`, `statusline-in-tmux` |
| `config show`, `set`, `enable`, `disable`; `providers`, `providers enable` and `disable` | `settings`, `look-around` |
| `providers source add`, `list` and `remove` | `second-account` |
| `doctor`, `providers diagnose`, `version`, help | `look-around` |
| `update` | `update`: finds, refuses and explains. A finished update is not covered. |
| The first start after an update | `after-an-update` |
| `hub` | `hub-for-t3-code`, over plain HTTP on this computer |
| `tray`: icon, tooltip, rows, refresh, dashboard, report, quit | `tray-menu` |
| Notices | `tray-notices` |
| `tray --install`, `--uninstall`, "Launch at login" | `launch-at-login` |
| Hidden tools, trouble, an update, a second account in the tray | `tray-when-things-change`, `tray-after-an-outage` |
| `setup --browser-extension`, popup, Claude credits and resets | `browser-extension`, `free-resets` |
| "Connect OpenAI billing" | `openai-billing-page` |
| OpenAI API credits of a ChatGPT plan | `openai-api-money` |
| A service is down, asks to wait, or has an incident | `comes-back-later`, `opencode-comes-back-later`, `every-service-in-trouble`, `codex-program-says-no`, `service-trouble` |
| Two sources for one number, an announced reset | `two-sources-one-number`, `announced-reset` |

## Not covered

| What | Why |
|---|---|
| macOS and Windows: menu, notices, installers, launch at login, keychain | Need such a computer. `scripts/windows-vm-smoke.sh` covers a part of Windows. |
| A finished `clawmeter update`, `install.sh`, `install.ps1`, packages | The program trusts only releases signed with the project's key. `test_install.sh` covers a part. |
| `hub` with TLS or on another address | No second computer in the closed space. |
| `setup --all` | The help says it does the same as `--claude-statusline`; not run on its own. |
| `providers connect`, a renewed Claude login through the browser | A real account's sign-in page. |
| The browser's question "Allow platform.openai.com?" | It has no window here. The journey enters the yes in the installed manifest. |
| A popup answer that arrives after the popup asked again | Needs a slowed extension worker; `extension/popup.test.js` has it. |
| Grok, Alibaba, Kimi K2 | No recorded answer to build a stand-in from. |
| Real accounts and the services' present answers | The stand-ins show recorded shapes. A service that changes its answer is not noticed here. |
