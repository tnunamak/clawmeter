# Tray

Journeys: `tray-menu`, `tray-notices`, `launch-at-login`, `tray-when-things-change`, `tray-after-an-outage`.

The program runs as `clawmeter tray` against a small panel in Python that speaks the same D-Bus protocol as a Linux desktop. `d.words()` gives the visible menu, `d.click("Refresh")` chooses an entry, `d.tooltip()` and `d.picture()` read the icon, and notices arrive in a list.

- The menu must show the same numbers as the command line.
- Notices are counted: one per limit and period, none below the person's own limit.
- After an outage the person clicks more than once. The old numbers must keep their true age at every click.

This proves the content and the clicks. It does not show how a desktop draws the menu, and nothing of macOS or Windows.
