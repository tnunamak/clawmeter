# Clawmeter CLI verification

- [Forecast](forecast.md): assess whether a limit will last.
- [JSON for programs](json-for-programs.md): parse the same readings without exposing fixture credentials.
- [Comes back later](comes-back-later.md): retain and label an old reading after a failed provider request, then recover.

These three run against a real built CLI and a disposable OpenCode HTTP service, not a live service. The two-coding-tool show-the-readings journey is not included: there is no second verified isolated provider path in this harness. Do not claim provider/account parity from this one provider. Tray and interactive GUI are not covered.
