"""The same journey for every service that Clawmeter can read: seen, down, asked to wait, back.

One table row per service: how a person sets it up, and what the service answers when a
given share is used. The answers have the shape of the real services; the values are invented.
"""
import json
import os
import re
import shutil
import time

from journeys import journey, line, soon, started, TRAY
from outside import iso


def soon_iso(hours=48):
    return iso(time.time() + hours * 3600)


def web(host, path, body):
    """A service with a web address. `body(used)` is its answer when `used` percent are gone."""
    def says(c, used):
        c.outside.extra[host, path] = (200, body(used), {})
        if host == "cloudcode-pa.googleapis.com":
            c.outside.extra[host, "/v1internal:loadCodeAssist"] = (200, {"cloudaicompanionProject": "invented-project"}, {})
    return says


def env(name, service):
    """A key in the environment. Such a service is asked only after its owner switches it on."""
    def set_up(c):
        c.env[name] = "invented-key-for-" + name.lower()
        c.run("providers", "enable", service)
    return set_up


def login(path, content):
    def write(c):
        target = c.home / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(json.dumps(content()))
        target.chmod(0o600)
    return write


def antigravity(c, used):
    """The `agy` program answers `agy usage --json`; the login itself is in the system's keyring."""
    bucket = lambda name, window, gone, hours: {"id": name, "name": "Limit", "window": window,
                                                "remaining_fraction": round(1 - gone / 100, 4), "reset_time": soon_iso(hours)}
    report = {"status": "SUCCESS", "num_turns": 0, "usage": {"input_tokens": 0, "output_tokens": 0, "total_tokens": 0},
              "command": {"name": "usage", "data": {"groups": [
                  {"name": "Gemini Models", "buckets": [bucket("gemini-5h", "5h", used, 3), bucket("gemini-weekly", "weekly", 12, 90)]}]}}}
    c.shim("agy", "#!/bin/sh\n[ \"$1 $3 $4\" = \"--log-file usage --json\" ] || { echo 'unexpected argument' >&2; exit 2; }\n"
                  f"cat <<'END'\n{json.dumps(report)}\nEND\n")


def antigravity_login(c):
    login(".gemini/antigravity-cli/cache/onboarding.json", lambda: {"onboardingComplete": True})(c)


def jetbrains(c, used):
    path = c.home / ".config/JetBrains/IDEA2026.1/options/AIAssistantQuotaManager2.xml"
    path.parent.mkdir(parents=True, exist_ok=True)
    options = {"monthlyCreditsLimit": 200, "monthlyCreditsUsed": used * 2, "refillDate": soon_iso(240)[:10]}
    path.write_text("<application><component name=\"AIAssistantQuotaManager2\">" + "".join(
        f'<option name="{k}" value="{v}"/>' for k, v in options.items()) + "</component></application>")


# name for `--provider`: (name on the screen, set up, the service at a given use, what the screen says at 35 percent)
SERVICES = {
    "openrouter": ("OpenRouter", env("OPENROUTER_API_KEY", "openrouter"), web("openrouter.ai", "/api/v1/key", lambda used: {
        "data": {"limit": 100, "limit_remaining": 100 - used, "usage": used, "limit_reset": "monthly"}}), "{}%"),
    "deepseek": ("DeepSeek", env("DEEPSEEK_API_KEY", "deepseek"), web("api.deepseek.com", "/user/balance", lambda used: {
        "is_available": True, "balance_infos": [{"currency": "USD", "total_balance": f"{used}.50", "granted_balance": "0",
                                                 "topped_up_balance": f"{used}.50"}]}), "{}.50"),
    "zai": ("z.ai", env("Z_AI_API_KEY", "zai"), web("api.z.ai", "/api/monitor/usage/quota/limit", lambda used: {
        "code": 200, "msg": "ok", "success": True, "data": {"planName": "Pro", "limits": [
            {"type": "TOKENS_LIMIT", "unit": 3, "number": 5, "usage": 1000, "currentValue": used * 10, "remaining": 1000 - used * 10,
             "percentage": used, "nextResetTime": int((time.time() + 9000) * 1000)}]}}), "{}%"),
    "kimi": ("Kimi", env("KIMI_ACCESS_TOKEN", "kimi"), web("api.kimi.com", "/coding/v1/usages", lambda used: {
        "usage": {"name": "Weekly", "limit": 100, "used": used, "remaining": 100 - used, "resetTime": soon_iso()}, "limits": []}), "{}%"),
    "synthetic": ("Synthetic", env("SYNTHETIC_API_KEY", "synthetic"), web("api.synthetic.new", "/v2/quotas", lambda used: {
        "rollingFiveHourLimit": {"limit": 100, "used": used, "resetAt": soon_iso(3)},
        "weeklyTokenLimit": {"limit": 200, "used": 24, "resetAt": soon_iso(90)}}), "{}%"),
    "copilot": ("Copilot", env("COPILOT_API_TOKEN", "copilot"), web("api.github.com", "/copilot_internal/user", lambda used: {
        "quota_snapshots": {"premium_interactions": {"remaining_percentage": 100 - used}}, "quota_reset_date": soon_iso(300)[:10]}), "{}%"),
    "gemini": ("Gemini", login(".gemini/oauth_creds.json", lambda: {
        "access_token": "invented-gemini", "refresh_token": "invented", "expiry_date": int((time.time() + 30000) * 1000)}),
        web("cloudcode-pa.googleapis.com", "/v1internal:retrieveUserQuota", lambda used: {
            "buckets": [{"modelId": "gemini-pro", "remainingFraction": 1 - used / 100, "resetTime": soon_iso(20)}]}), "{}%"),
    "jetbrains": ("JetBrains", lambda c: None, jetbrains, "{}%"),
    "antigravity": ("Antigravity", antigravity_login, antigravity, "{}%"),
}
WEB = [name for name in SERVICES if name not in ("jetbrains", "antigravity")]


@journey(" ".join(SERVICES) + " all-together")
def every_service(j):
    """Each service alone, then all on one computer."""
    together = j.computer()
    for name, (title, set_up, says, words) in SERVICES.items():
        c = j.computer()
        for one in (c, together):
            set_up(one)
            says(one, 35)
        j.has(name, c.run("--plain").stdout, title, words.format(35))
    text = together.run("--plain").stdout
    j.has("all-together", text, *(title for title, *_ in SERVICES.values()))


@journey(" ".join(f"{n}-{what}" for n in WEB for what in ("down", "waits-as-asked", "back")))
def every_service_in_trouble(j):
    """The service fails, then asks for an hour of quiet, then is well again."""
    for name in WEB:
        title, set_up, says, words = SERVICES[name]
        c = j.computer()
        set_up(c)
        says(c, 35)
        c.run("--plain")
        key, well = next(iter(c.outside.extra.items()))
        c.later(20)
        c.outside.extra[key] = (503, {"error": "unavailable"}, {})
        text = c.run("--plain").stdout
        j.check(f"{name}-down", words.format(35) in text and bool(re.search(r"20m ago|stale", text)),
                "the last numbers with their age", text)
        c.later(30)
        c.outside.extra[key] = (429, {"error": "slow down"}, {"Retry-After": "3600"})
        c.run("--plain")
        asked = c.outside.asked(*key)
        c.outside.extra[key] = well
        for _ in range(2):
            c.later(20)
            text = c.run("--plain").stdout
        j.check(f"{name}-waits-as-asked", c.outside.asked(*key) == asked and words.format(35) in text,
                "the old numbers and no question for an hour", f"{c.outside.asked(*key) - asked} questions; {text}")
        says(c, 47)
        c.later(60)
        j.has(f"{name}-back", c.run("--plain").stdout, words.format(47), lacks=["stale", "ago"])


@journey("outage-named not-called-a-limit login-named unreadable-answer limit-named no-second-way waits-as-asked back "
         "in-the-tray", needs=TRAY)
def codex_program_says_no(j):
    """Codex's own program passes on what OpenAI answered."""
    def at(problem):
        c = j.computer()
        codex = c.sign_in_codex()
        codex.answer = 503
        c.codex_program_says(codex, problem)
        return c, codex
    first = lambda c: c.run("--provider", "codex").stdout
    c, _ = at("failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 503 Service Unavailable; content-type=application/json; body={}")
    text = first(c)
    j.check("outage-named", bool(re.search(r"(?i)unavailable|outage|server error|503|request failed", text)), "an outage", text)
    j.check("not-called-a-limit", not re.search(r"(?i)rate.?limited|too many", text), "no word of a limit", text)
    c, _ = at("failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 401 Unauthorized; content-type=application/json; body={}")
    j.has("login-named", first(c), "authentication failed")
    c, _ = at("failed to fetch codex rate limits: invalid response")
    text = first(c)
    j.check("unreadable-answer", "Codex" in text and not re.search(r"(?i)rate.?limited|too many", text), "a problem, but no limit", text)
    c, codex = at("failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 429 Too Many Requests; content-type=application/json; body={}")
    text = first(c)
    j.check("limit-named", bool(re.search(r"(?i)rate.?limited|too many|wait|slow", text)), "that OpenAI asks to wait", text)
    j.check("no-second-way", c.outside.asked("chatgpt.com", "/backend-api/wham/usage") == 0, "no question on the other way",
            c.outside.asked("chatgpt.com", "/backend-api/wham/usage"))
    asked = c.codex_asked()
    first(c), first(c)
    j.check("waits-as-asked", c.codex_asked() == asked, "no new question at once", c.codex_asked() - asked)
    c.later(120)
    codex.answer = 200
    c.codex_program_says(codex)
    j.has("back", c.run("--plain").stdout, "5h: 20%")
    d = started(j, c, "20% used")
    codex.answer = 503
    c.codex_program_says(codex, "failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 503 Service Unavailable; content-type=application/json; body={}")
    for _ in range(3):
        soon(lambda: "Refresh Now" in d.words())
        d.click("Refresh Now")
        time.sleep(0.3)
    d.keep("tray-codex-outage.txt")
    j.check("in-the-tray", "20% used" in d.words() and not re.search(r"(?i)rate.?limited", d.words()),
            "the last numbers and no word of a limit", d.words())


@journey("a-late-number-lowers-nothing a-newer-number-counts its-age-is-true a-real-reading-may-lower new-period-starts-low")
def two_sources_one_number(j):
    """Claude Code's status line and Clawmeter's own question tell about the same limit."""
    c = j.computer()
    claude = c.sign_in_claude(session=55, week=30)
    c.run("--plain")
    c.run("setup", "--claude-statusline")

    def claude_code(session, reset=0.0):
        limits = {"five_hour": {"used_percentage": session, "resets_at": int(claude.session_reset + reset)},
                  "seven_day": {"used_percentage": 30, "resets_at": int(claude.week_reset + reset)}}
        c.run("statusline", stdin=json.dumps({"rate_limits": limits}))
    shown = lambda: line(c.run("--plain").stdout, "Claude")
    claude_code(40)
    j.has("a-late-number-lowers-nothing", shown(), "5h: 55%")
    claude_code(61, reset=1)
    j.has("a-newer-number-counts", shown(), "5h: 61%")
    c.later(10)
    claude.answer = 503
    claude_code(40)
    j.has("its-age-is-true", shown(), "5h: 61%", "5h 10m ago")
    c.later(20)
    claude.answer, claude.session = 200, 50
    j.has("a-real-reading-may-lower", shown(), "5h: 50%")
    claude.session_reset += 18000
    claude_code(3)
    c.later(20)
    claude.session = 3
    j.has("new-period-starts-low", shown(), "5h: 3%")


@journey("credit-of-the-plan other-organization-apart for-programs old-balance-stays waits-as-asked back in-the-tray "
         "no-organization", needs=TRAY)
def openai_api_money(j):
    """The API credit that comes with a ChatGPT plan, read with the login of Codex."""
    c = j.computer()
    codex = c.sign_in_codex()
    codex.api_organizations = {"org-invented-1": ("Garden", True), "org-invented-2": ("Harbour", False)}
    paid = lambda text: line(text, "OpenAI API")
    text = c.run("--plain").stdout
    j.has("credit-of-the-plan", paid(text), "Garden", "linked", "$200.00/month")
    j.check("other-organization-apart", "Harbour" not in paid(text).split("$200.00/month")[0], "no credit named for Harbour", text)
    told = c.run("--json").stdout
    j.check("for-programs", json.loads(told) and "Garden" in told and "org-invented" not in told, "the name, never the identifier", told[:600])
    questions = lambda: sum("product-account-links" in path for *_, path in c.outside.requests)
    codex.money_answer = (429, {"Retry-After": "3600"})
    c.later(20)
    j.has("old-balance-stays", paid(c.run("--plain").stdout), "Garden", "$200.00/month", "20m ago")
    asked = questions()
    codex.money_answer = (200, {})
    for _ in range(2):
        c.later(20)
        c.run("--plain")
    j.check("waits-as-asked", questions() == asked, "no question for an hour", questions() - asked)
    c.later(60)
    j.has("back", paid(c.run("--plain").stdout), "Garden", "$200.00/month", lacks=["stale", "ago"])
    d = started(j, c, "Garden")
    j.has("in-the-tray", d.words(), "Garden", "$200.00", lacks=["org-invented", "Organization"])
    c = j.computer()
    c.sign_in_codex()
    j.check("no-organization", "OpenAI API" not in c.run("--plain").stdout, "no line about an API without an organization", "a line")


@journey("asks-first one-click balance-shown balance-in-the-tray balance-with-its-credit other-organization expiry-shown "
         "waits-as-asked balance-kept-while-waiting balance-through-the-wait old-balance-has-a-time read-again-by-reopening", needs=(*TRAY, "chromium"))
def openai_billing_page(j):
    """The funded OpenAI balance. OpenAI shows it only to a browser, so the extension listens on its billing page."""
    from browser import Browser, chromium
    c = j.computer()
    codex = c.sign_in_codex()
    codex.api_organizations = {"org-invented-1": ("Garden", True), "org-invented-2": ("Harbour", False)}
    codex.api_balance = {"org-invented-1": (120, 20), "org-invented-2": (7, 0)}
    d = started(j, c, "Codex")
    c.run("setup", "--browser-extension")
    # The browser's own question "Allow platform.openai.com?" has no window here; this file edit is the person's yes.
    manifest = c.home / ".local/share/clawmeter/extension/manifest.json"
    told = json.loads(manifest.read_text())
    j.check("asks-first", "https://platform.openai.com/*" in told["optional_host_permissions"]
            and not any("openai" in place for place in told["host_permissions"]), "OpenAI's page only after a yes", told["host_permissions"])
    told["host_permissions"] += told.pop("optional_host_permissions")
    manifest.write_text(json.dumps(told))
    c.outside.openai_login = codex
    browser = Browser(c, chromium())
    j.closers.append(browser.close)
    popup = browser.popup()
    # The browser puts an extension to sleep after 30 quiet seconds, so a click usually has to wake it.
    popup.call("ServiceWorker.enable")
    popup.call("ServiceWorker.stopAllWorkers")
    popup.click("Connect OpenAI billing")
    j.check("one-click", soon(lambda: "Billing reading saved" in popup.words(), 8), "Billing reading saved", popup.words()[-260:])
    if "Billing reading saved" not in popup.words():
        popup.click("Connect OpenAI billing")
        soon(lambda: "Billing reading saved" in popup.words(), 8)
    paid = lambda text: text.partition("OpenAI API")[2]
    j.check("balance-in-the-tray", soon(lambda: "$100.00" in d.words(), 15), "$100.00", d.words())
    soon(lambda: "Harbour" in c.run("--plain").stdout, 6)
    text = paid(c.run("--plain").stdout)
    j.has("balance-shown", text, "Garden", "$100.00")
    j.check("balance-with-its-credit", "$200.00" in text.split("Harbour")[0] and "$200.00" not in text.partition("Harbour")[2].split("Expiry")[0],
            "the plan's credit beside Garden's balance only", text)
    j.has("other-organization", text, "Harbour", "$7.00")
    j.has("expiry-shown", text, time.strftime("%b %-d", time.gmtime(int(time.time()) // 86400 * 86400 + 30 * 86400)))
    # OpenAI asks to wait. The saved balance must not make the program ask again.
    questions = lambda: sum("product-account-links" in path for *_, path in c.outside.requests)
    d.click("Quit")
    soon(lambda: d.tray.poll() is not None)
    codex.money_answer = (429, {"Retry-After": "3600"})
    c.later(20)
    text = paid(c.run("--plain").stdout)
    j.has("balance-kept-while-waiting", text, "Garden", "$100.00")
    j.check("old-balance-has-a-time", "stale" in text or "ago" in text or "not updated since" in text, "when it was read", text)
    asked = questions()
    codex.money_answer = (200, {})
    for _ in range(2):
        c.later(15)
        text = paid(c.run("--plain").stdout)
    j.check("waits-as-asked", questions() == asked, "no question for an hour", questions() - asked)
    j.has("balance-through-the-wait", text, "Garden", "$100.00", "not updated since")
    codex.api_balance["org-invented-1"] = (120, 45)
    d.start_tray()
    # The app takes readings a moment after its icon shows. A person who came too early opens the page once more.
    for _ in range(4):
        browser.open("https://platform.openai.com/settings/organization/billing/overview")
        if soon(lambda: "$75.00" in paid(c.run("--plain").stdout), 6):
            break
    text = c.run("--plain")
    j.check("read-again-by-reopening", "$75.00" in paid(text.stdout), "$75.00", f"{text.stdout} {text.stderr} {popup.words()[-200:]}")


@journey("codex-count codex-dates codex-for-agents claude-both-kinds-apart claude-for-programs claude-in-the-tray claude-popup "
         "one-used", needs=(*TRAY, "chromium"))
def free_resets(j):
    """Banked resets: Codex tells them itself, Claude's come from the open claude.ai tab."""
    from browser import Browser, chromium
    c = j.computer()
    codex = c.sign_in_codex()
    codex.reset_credits = 3
    text = line(c.run("--plain").stdout, "Codex")
    j.has("codex-count", text, "Resets: 3")
    days = [time.strftime("%b %-d", time.gmtime(int(time.time() // 86400 + 20 + n) * 86400)) for n in range(3)]
    j.has("codex-dates", text, *days)
    j.has("codex-for-agents", c.run("--agent").stdout, "Codex available=3")
    c = j.computer()
    ada = c.sign_in_claude()
    ada.resets_left, ada.fable_resets_left = 2, 3
    d = started(j, c)
    c.run("setup", "--browser-extension")
    browser = Browser(c, chromium())
    j.closers.append(browser.close)
    popup = browser.popup()
    soon(lambda: "Open a pinned tab" in popup.words(), 15)
    c.outside.browser_login = [ada]
    popup.click("Open a pinned tab")
    both = lambda text: "Resets: 2" in text and "Fable resets: 3" in text
    j.check("claude-in-the-tray", soon(lambda: both(d.words()), 25), "Resets: 2 and Fable resets: 3", d.words())
    text = c.run("--plain").stdout
    j.check("claude-both-kinds-apart", both(text) and "may include" not in text, "Resets: 2 and Fable resets: 3", text)
    told = json.loads(c.run("--json").stdout)
    kept = [part for part in parts(told) if "fable_resets" in part]
    j.check("claude-for-programs", bool(kept) and all(2 in part.values() and 3 not in part.values() for part in kept),
            "2 resets, with the 3 Fable resets in their own field", kept)
    j.check("claude-popup", soon(lambda: "2 resets" in popup.words() and "3" in popup.words()), "both kinds", popup.words())
    c.keep("popup-resets.txt", popup.words())
    ada.resets_left = 1
    j.check("one-used", soon(lambda: "Resets: 1" in d.words(), 8) or refreshed(popup, lambda: "Resets: 1" in d.words()), "one reset left", d.words())


@journey("settings-kept accounts-kept hidden-stays-hidden old-reading-not-new older-extension-says-so "
         "new-extension-tells-apart", needs=(*TRAY, "chromium", "older"))
def after_an_update(j):
    """A person used an older version for a while, updates the program, and later the browser extension."""
    from browser import Browser, chromium
    older = os.environ["VERIFY_OLDER"]
    c = j.computer()
    ada, codex = c.sign_in_claude(), c.sign_in_codex()
    bea = c.sign_in_claude("bea", folder=c.home / "work", session=70, week=50)
    ada.resets_left, ada.fable_resets_left = 2, 3
    old = lambda *args: c.run(*args, program=older)
    old("config", "set", "warning_threshold", "61")
    old("providers", "source", "add", "claude", "work", "config-dir", str(c.home / "work"), "--label", "Work")
    old("providers", "disable", "codex")
    old("--plain")
    old("setup", "--browser-extension")
    browser = Browser(c, chromium())
    j.closers.append(browser.close)
    d = started(j, c, program=older)
    popup = browser.popup()
    soon(lambda: "tab" in popup.words(), 15)
    c.outside.browser_login = [ada]
    browser.open("https://claude.ai/settings/usage")
    popup.click("Refresh")
    soon(lambda: "Resets: 5" in d.words(), 25)
    d.keep("tray-older.txt")
    d.click("Quit")
    soon(lambda: d.tray.poll() is not None)
    # Now the new program, on what the older one left.
    j.has("settings-kept", c.run("config", "show").stdout, "61")
    c.later(20)
    ada.answer = bea.answer = 503
    text = c.run("--plain").stdout
    # A newer version may not trust what an older one saved. It must not pass it off as new.
    j.check("old-reading-not-new", "just now" not in text and "Work" in text, "no reading from just now", text)
    ada.answer = bea.answer = 200
    c.later(20)
    text = c.run("--plain").stdout
    j.has("accounts-kept", text, "Work", "5h: 70%", "5h: 40%")
    j.check("hidden-stays-hidden", "Codex" not in text, "no Codex", text)
    d.start_tray()
    soon(lambda: "Resets:" in d.words(), 15)
    popup.click("Refresh")
    j.check("older-extension-says-so", soon(lambda: "may include Fable resets" in d.words(), 15), "may include Fable resets", d.words())
    # What a person does next: install the extension again, then press Reload on the browser's extensions page.
    c.run("setup", "--browser-extension")
    browser.close()
    shutil.rmtree(browser.folder / "Default/Service Worker")  # Reload drops the browser's copy of the older worker
    browser = Browser(c, chromium())
    j.closers.append(browser.close)
    browser.open("https://claude.ai/settings/usage")
    popup = browser.popup()
    j.check("new-extension-tells-apart", refreshed(popup, lambda: "Resets: 2" in d.words() and "Fable resets: 3" in d.words()),
            "2, and 3 for Fable", d.words())


def parts(value):
    """Every object inside a JSON answer."""
    if isinstance(value, dict):
        yield value
    for inner in value.values() if isinstance(value, dict) else value if isinstance(value, list) else ():
        yield from parts(inner)


def refreshed(popup, ready):
    """The extension reads each minute; its button reads at once."""
    popup.click("Refresh")
    return soon(ready, 15)
