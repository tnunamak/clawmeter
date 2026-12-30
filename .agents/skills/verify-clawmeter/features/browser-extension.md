# Browser extension

Journeys: `browser-extension`, `free-resets`, `openai-billing-page`, and a part of `after-an-update`.

`clawmeter setup --browser-extension` puts the extension on the disk, Chromium loads it, and the popup opens as a page. The stand-in plays claude.ai, the Claude Console and platform.openai.com. The extension sends readings to the running tray, and the command line shows them.

- **The extension sleeps.** A browser stops its worker after half a minute, so most clicks have to wake it. `openai-billing-page` stops it before the click.
- **The app must run** when a page is read. Without the tray the popup says so.
- **Account numbers in the popup** name each Claude account whose numbers are missing or old. While the tray answers, the popup never says it could not check them.
- **An answer that cannot be read** is named by its field, never by its value, in the popup and in `claude-api-unread.json`. An organization that never bought credits is no error, and takes a balance read before out of use; used-up credits are a balance of 0.
- **After an update** the browser runs the older extension until its next check, at most a minute. Then the extension loads the new files itself, once for each version. If that did not help, the popup says so and offers **Reload it**.
- `later()` does not move the browser's clock, only what Clawmeter stored.
