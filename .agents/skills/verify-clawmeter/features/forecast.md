# Forecast

## Sub-features

- Average pace from elapsed time; runs out versus lasts.
- Already out; elapsed reset means the projection is unknown.

## How to get to it (user POV)

Run `clawmeter status --plain` and inspect the forecast beside each window.

## Driving it with the CLI harness

```sh
python3 .agents/skills/verify-clawmeter/scripts/verify.py forecast --evidence-dir artifacts/verify-clawmeter
```

The fixture supplies 50% of a five-hour window with three hours left and 25% of a seven-day window with four days left. Use the fixture reset times and reported observation time, not the product's projection, to calculate the expected percentages. A separate fresh fixture reaches 100%, then passes its reset while the cached reading remains. The terminal should say out now before expiry, forecast pending afterward, and the canonical JSON should not supply a numeric projection afterward.

## Gotchas

This exercises aged-out window validity by crossing the reset, not the separate long-duration cache age threshold or future live quotas.
