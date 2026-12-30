"""What a person does with Clawmeter, and what must be true afterwards.

Expected values come from the invented accounts and from the README, never from the
program's own output. A journey first does the thing, then looks at the result.
"""
import base64
import datetime
import json
import pathlib
import re
import shutil
import subprocess
import time
import urllib.error
import urllib.request

from computer import PROGRAM, ROOT

JOURNEYS = {}


def journey(claims, needs=()):
    def register(run):
        name = run.__name__.replace("_", "-")
        JOURNEYS[name] = (run, [*claims.split(), "asks-no-one-else", "prints-no-login"], needs)
        return run
    return register


def line(text, start):
    """The part of the plain output that belongs to one account."""
    return next((l for l in text.splitlines() if l.startswith(start + ":")), "")


def windows(status, provider):
    return {w["name"]: w for w in status["providers"][provider]["view"]["windows"]}


# ---- on the command line

@journey("both-tools session-and-week reset-times time-of-reading one-tool codex-without-its-program "
         "model-week extra-usage nothing-signed-in")
def readings(j):
    c = j.computer()
    claude, _ = c.sign_in_claude(), c.sign_in_codex()
    claude.model_week, claude.extra = 70, {"is_enabled": True, "monthly_limit": 5000, "used_credits": 1234, "utilization": 24.68}
    clock = datetime.datetime.now(datetime.timezone.utc)
    text = c.run("--plain").stdout
    a, b = line(text, "Claude"), line(text, "Codex")
    j.check("both-tools", bool(a and b), "one line for Claude and one for Codex", text)
    j.has("session-and-week", a + b, "5h: 40%", "7d All: 30%", "5h: 20%", "7d: 60%")
    j.check("reset-times", all(re.search(r"5h: \d+% \(resets 2h(30|29)m", l) and "(resets 3d1" in l for l in (a, b)),
            "resets in 2h30m and 3d12h", text)
    j.check("time-of-reading", any((clock + datetime.timedelta(minutes=m)).strftime("updated %H:%M, just now") in a for m in (0, 1)),
            "the present time and 'just now'", a)
    j.has("model-week", a, "7d Sonnet: 70%")
    j.has("extra-usage", a, "$12.34 / $50.00")
    only = c.run("codex", "--plain").stdout + c.run("status", "--provider", "codex", "--plain").stdout
    j.check("one-tool", only.count("Codex:") == 2 and "Claude" not in only, "only Codex, twice", only)
    c = j.computer()
    c.sign_in_codex(program=False)
    j.has("codex-without-its-program", c.run("--plain").stdout, "Codex:", "5h: 20%", "7d: 60%")
    empty = j.computer().run()
    j.has("nothing-signed-in", empty.stdout, "No service is active yet", lacks=["%"])


@journey("average-pace runs-out-when lasts already-out just-started")
def forecast(j):
    c = j.computer()
    # Half of each window is over, so the pace doubles the use by the reset.
    c.sign_in_claude(session=85, week=30)
    c.sign_in_codex(session=100, week=60)
    text = c.run("--plain").stdout
    status = json.loads(c.run("--json").stdout)
    a, b = windows(status, "claude"), windows(status, "openai")
    saw = {n: w["forecast"].get("pct") for n, w in (("a5", a["5h"]), ("a7", a["7d All"]), ("b7", b["7d"]))}
    j.check("average-pace", all(abs(saw[n] - e) < 1 for n, e in (("a5", 170), ("a7", 60), ("b7", 120))),
            "170, 60 and 120 percent", saw)
    # 60 % in 84 hours: the other 40 % lasts 56 hours, 28 hours too short.
    j.has("runs-out-when", line(text, "Codex"), "runs out in 2d8h", "1d4h before reset")
    j.check("lasts", a["7d All"]["exhaustion"]["state"] == "lasts" and "7d All: 30%" in text
            and "runs out" not in text.split("7d All")[1].splitlines()[0], "no run-out for 7d All", a["7d All"]["exhaustion"])
    j.has("already-out", line(text, "Codex").split("7d:")[0], "5h: 100%", "out now")
    c = j.computer()
    c.sign_in_claude(session=1, session_left=17990)
    early = windows(json.loads(c.run("--json").stdout), "claude")["5h"]
    j.check("just-started", early["forecast"]["state"] != "known" or early["forecast"]["pct"] < 1000,
            "no wild forecast ten seconds into a window", early["forecast"])


@journey("schema same-numbers agent-summary agent-names-the-worst future-reading-marked agent-one-missing agent-both-missing tool-with-a-problem")
def programs_read_it(j):
    import jsonschema
    validator = jsonschema.Draft202012Validator(json.loads((ROOT / "docs/schemas/status-v1.schema.json").read_text()))
    c = j.computer()
    c.sign_in_claude()
    codex = c.sign_in_codex(program=False)
    status = json.loads(c.run("--json").stdout)
    agent = c.run("status", "--agent").stdout
    j.check("same-numbers", {n: w["used"] for n, w in windows(status, "claude").items()} == {"5h": 40, "7d All": 30}
            and {n: w["used"] for n, w in windows(status, "openai").items()} == {"5h": 20, "7d": 60}, "40, 30, 20, 60", status["providers"].keys())
    j.has("agent-summary", agent, "Claude 5h(current=40%,projected_at_reset=80%", "Claude 7d All(current=30%",
          "Codex 5h(current=20%", "Codex 7d(current=60%,projected_at_reset=120%")
    j.has("agent-names-the-worst", agent, "worst=Codex 7d;", "status=at_risk", "runs_out_early_by=1d4h")
    # Another reading has refreshed the cache, but this reading's clock is ahead.
    path = c.home / ".cache/clawmeter/usage.json"
    saved = path.read_text()
    entry = json.loads(saved)
    now = datetime.datetime.now(datetime.timezone.utc)
    entry["fetched_at"] = now.isoformat()
    entry["provider_data"]["openai"]["fetched_at"] = (now + datetime.timedelta(hours=1)).isoformat()
    try:
        path.write_text(json.dumps(entry))
        future = json.loads(c.run("--json").stdout)["providers"]["openai"]
    finally:
        path.write_text(saved)
    j.check("future-reading-marked", future["usage"].get("stale") is True
            and future["view"]["reading"]["state"] == "stale"
            and {w["name"]: w["used"] for w in future["view"]["windows"]} == {"5h": 20, "7d": 60},
            "the invented 20% and 60% readings marked stale, not fresh", future["view"]["reading"])
    # Two more computers: the person switched the tools on, and one service, or both, cannot be read.
    one, both = j.computer(), j.computer()
    for computer in (one, both):
        computer.run("providers", "enable", "claude")
        computer.run("providers", "enable", "openai")
    one.sign_in_claude()
    one.sign_in_codex(program=False).answer = 503
    both.sign_in_claude().answer = 503
    both.sign_in_codex(program=False).answer = 503
    j.has("agent-one-missing", one.run("--agent").stdout, "Claude 5h(current=40%", "unavailable=[Codex(state=error")
    j.has("agent-both-missing", both.run("--agent").stdout, "Quota: no active quota data", "unavailable=[", "Claude(state=error", "Codex(state=error")
    c.later(15)
    codex.answer = 503
    broken = c.run("--json").stdout
    problems = [e.message for text in (json.dumps(status), broken) for e in validator.iter_errors(json.loads(text))]
    j.check("schema", not problems, "output that follows docs/schemas/status-v1.schema.json", problems[:3])
    old = json.loads(broken)["providers"]["openai"]
    j.check("tool-with-a-problem", old["usage"].get("stale") is True and old["view"]["reading"]["state"] == "stale",
            "the old Codex reading, marked stale", old["view"].get("reading"))


@journey("kept-for-a-while asked-again-later old-reading-marked healthy-again "
         "login-ended login-renewed told-to-wait")
def comes_back_later(j):
    c = j.computer()
    claude, codex = c.sign_in_claude(), c.sign_in_codex(program=False)
    c.run("--plain")
    asked = c.outside.asked("api.anthropic.com", "/api/oauth/usage")
    claude.session = 44
    j.check("kept-for-a-while", "5h: 40%" in c.run("--plain").stdout
            and c.outside.asked("api.anthropic.com", "/api/oauth/usage") == asked, "the kept 40%, without a new question", asked)
    c.later(20)
    j.has("asked-again-later", line(c.run("--plain").stdout, "Claude"), "5h: 44%", "just now")
    c.later(20)
    claude.answer = codex.answer = 503
    text = c.run("--plain").stdout
    j.check("old-reading-marked", all("20m ago" in l or "stale" in l for l in (line(text, "Claude"), line(text, "Codex")))
            and "5h: 44%" in text and "just now" not in text, "the old numbers with their age", text)
    c.later(60)
    claude.answer = codex.answer = 200
    claude.session, codex.session = 51, 25
    text = c.run("--plain").stdout
    j.has("healthy-again", text, "5h: 51%", "5h: 25%", lacks=["stale", "ago"])
    c = j.computer()
    claude = c.sign_in_claude()
    claude.answer = 401
    j.has("login-ended", c.run().stdout, "Claude: login expired", "run `claude`")
    c.later(20)
    claude.answer = 200
    claude.token += "-renewed"
    c.write_login(c.home / ".claude", claude)
    j.has("login-renewed", c.run("--plain").stdout, "5h: 40%")
    c = j.computer()
    claude = c.sign_in_claude()
    claude.answer, claude.retry_after = 429, 600
    c.run()
    asked = c.outside.asked("api.anthropic.com", "/api/oauth/usage")
    c.later(5)
    claude.answer = 200
    c.run()
    j.check("told-to-wait", c.outside.asked("api.anthropic.com", "/api/oauth/usage") == asked,
            "no new question five minutes after 'wait ten minutes'", asked)


@journey("explains-the-kinds added both-shown one-of-them unknown-one listed removed")
def second_account(j):
    c = j.computer()
    c.sign_in_claude()
    c.sign_in_claude("bea", folder=c.home / "work", session=97, week=50)
    j.has("explains-the-kinds", c.run("providers", "source", "help", "claude").stdout, "config-dir")
    done = c.run("providers", "source", "add", "claude", "work", "config-dir", str(c.home / "work"), "--label", "Work")
    j.check("added", done.returncode == 0 and "Added claude source work" in done.stdout, "exit 0 and a confirmation", done.stdout + done.stderr)
    text = c.run("--plain").stdout
    j.check("both-shown", "5h: 40%" in line(text, "Claude · Default") and "5h: 97%" in line(text, "Claude · Work"),
            "40% for Default and 97% for Work", text)
    text = c.run("claude", "--source", "work", "--plain").stdout
    j.has("one-of-them", text, "5h: 97%", lacks=["5h: 40%"])
    j.check("unknown-one", c.run("claude", "--source", "nope", "--plain").returncode != 0, "a failure", "exit 0")
    j.has("listed", c.run("providers", "source", "list", "claude").stdout, "work", "Work")
    done = c.run("providers", "source", "remove", "claude", "work")
    c.later(20)
    j.check("removed", done.returncode == 0 and "Work" not in c.run("--plain", "--provider", "claude").stdout, "no Work account", done.stdout + done.stderr)


@journey("degraded partial major maintenance only-its-own-tool over")
def service_trouble(j):
    for claim, state, words in (("degraded", "degraded_performance", "Partial outage"), ("partial", "partial_outage", "Partial outage"),
                                ("major", "major_outage", "Major outage"), ("maintenance", "under_maintenance", "Maintenance")):
        c = j.computer()
        c.sign_in_claude(), c.sign_in_codex()
        c.outside.trouble = {"Claude Code": state}
        text = c.run("--plain").stdout
        j.check(claim, f"[{words}]" in line(text, "Claude") and "5h: 40%" in text, f"[{words}] behind Claude", text)
    j.has("only-its-own-tool", line(text, "Codex"), "5h: 20%", lacks=["[", "aintenance"])
    c.later(30)
    c.outside.trouble = {}
    j.has("over", c.run("--plain").stdout, "5h: 40%", lacks=["Maintenance"])


@journey("healthy close critical used-up one-tool one-tool-for-agents one-tool-asks-no-more nothing-to-check")
def exit_code_for_monitoring(j):
    # Half of the window is over, so the forecast is twice the use.
    for claim, session, want in (("healthy", 10, 0), ("close", 48, 1), ("critical", 85, 2), ("used-up", 100, 2)):
        c = j.computer()
        c.sign_in_claude(session=session, week=10)
        code = c.run("--check").returncode
        j.check(claim, code == want, f"exit {want} at {session}%", code)
    c = j.computer()
    c.sign_in_claude(session=97), c.sign_in_codex(session=10, week=10, program=False)
    all_, one = c.run("--check").returncode, c.run("--provider", "codex", "--check").returncode
    j.check("one-tool", (all_, one) == (2, 0), "2 for everything, 0 for Codex alone", (all_, one))
    j.has("one-tool-for-agents", c.run("--provider", "codex", "--agent").stdout, "Codex", lacks=["Claude"])
    before = c.outside.asked("chatgpt.com")
    codes = [c.run("--provider", "codex", "--check").returncode for _ in range(3)]
    j.check("one-tool-asks-no-more", codes == [0, 0, 0] and c.outside.asked("chatgpt.com") == before,
            "the shared reading, no new request", (codes, c.outside.asked("chatgpt.com") - before))
    j.check("nothing-to-check", j.computer().run("--check").returncode == 2, "exit 2", "another code")


@journey("saved survives refuses-nonsense unknown-setting tool-off tool-on unknown-tool other-lines-kept")
def settings(j):
    c = j.computer()
    c.sign_in_claude(), c.sign_in_codex()
    for key, value in (("poll_interval", "600"), ("warning_threshold", "70"), ("critical_threshold", "90"),
                       ("notify_quota_available", "true"), ("check_for_updates", "false"), ("codex_reset_announcements", "true")):
        done = c.run("config", "set", key, value)
        if done.returncode:
            break
    shown = c.run("config", "show").stdout
    j.check("saved", done.returncode == 0, "exit 0 for every documented setting", f"{key}: {done.stderr}")
    j.has("survives", shown, "Poll interval: 600", "Check for updates: false", "Codex reset announcements: true",
          "available again: true", "Warning threshold: 70%", "Critical threshold: 90%")
    before = c.config.read_text()
    bad = [c.run("config", "set", *a).returncode for a in (("warning_threshold", "200"), ("poll_interval", "abc"), ("usage_history", "maybe"))]
    j.check("refuses-nonsense", 0 not in bad and c.config.read_text() == before, "three refusals and an unchanged file", bad)
    j.check("unknown-setting", c.run("config", "set", "nonsense", "1").returncode != 0, "a refusal", "exit 0")
    c.run("config", "disable", "codex")
    text = c.run("--plain").stdout
    j.has("tool-off", text, "Claude:", lacks=["Codex"])
    c.run("providers", "enable", "codex")
    j.has("tool-on", c.run("--plain").stdout, "Claude:", "Codex:", "5h: 20%")
    j.check("unknown-tool", c.run("config", "enable", "nosuch").returncode != 0, "a refusal", "exit 0")
    j.has("other-lines-kept", c.run("config", "show").stdout, "Poll interval: 600", "Warning threshold: 70%")


def linked_settings_kept(path, target, relative, original):
    """The person's same link still points to their settings, now with our hook."""
    expected = json.loads(json.dumps(original))
    expected["statusLine"]["command"] = "clawmeter statusline --chain=" + base64.urlsafe_b64encode(
        original["statusLine"]["command"].encode()).decode().rstrip("=")
    try:
        return (path.is_symlink() and path.readlink() == relative
                and json.loads(target.read_text()) == expected)
    except (OSError, ValueError):
        return False


@journey("dry-run-changes-nothing installed own-settings-kept linked-settings-kept twice own-line-still-shown shows-the-worst asks-nothing "
         "claude-code-feeds-it damaged-settings-left-alone no-numbers-yet")
def statusline_in_claude_code(j):
    c = j.computer()
    c.sign_in_claude("bea", folder=c.home / "work", session=97, week=50)
    c.run("providers", "source", "add", "claude", "work", "config-dir", str(c.home / "work"), "--label", "Work")
    j.has("no-numbers-yet", c.run("statusline").stdout, "no quota data", lacks=["%"])
    c.run("--plain")
    path = c.home / "work/settings.json"
    relative = pathlib.Path("../shared-settings.json")
    target = path.parent / relative
    original = {"model": "opus", "statusLine": {"type": "command", "command": "echo my own line"}}
    target.write_text(json.dumps(original))
    path.symlink_to(relative)
    before = path.read_text()
    c.run("setup", "--claude-statusline", "--dry-run")
    j.check("dry-run-changes-nothing", path.read_text() == before, before, path.read_text())
    done = c.run("setup", "--claude-statusline")
    settings = json.loads(path.read_text())
    command = settings.get("statusLine", {}).get("command", "")
    j.check("installed", done.returncode == 0 and "statusline" in command and "installed" in done.stdout, "clawmeter in statusLine", done.stdout + command)
    j.check("own-settings-kept", settings.get("model") == "opus", "the other settings as before", settings)
    j.check("linked-settings-kept", linked_settings_kept(path, target, relative, original),
            "the same link and the real settings updated", f"link kept: {path.is_symlink()}; real settings: {target.read_text()}")
    again = c.run("setup", "--claude-statusline")
    j.check("twice", json.loads(path.read_text()) == settings and "ok" in again.stdout, "no second change", again.stdout)

    def claude_code(session):
        """Claude Code runs the command from its settings and gives it the session's limits."""
        limits = {"five_hour": {"used_percentage": session, "resets_at": int(time.time() + 9000)}}
        shutil.copy(PROGRAM, c.bin / "clawmeter")
        return subprocess.run(["sh", "-c", command], env={**c.env, "CLAUDE_CONFIG_DIR": str(c.home / "work")},
                              input=json.dumps({"rate_limits": limits}), capture_output=True, text=True, timeout=20).stdout
    asked = len(c.outside.requests)
    shown = claude_code(98)
    c.keep("claude-code-statusline.txt", shown)
    j.has("own-line-still-shown", shown, "my own line")
    j.has("shows-the-worst", shown, "Claude 5h", "%", "reset")
    j.check("asks-nothing", len(c.outside.requests) == asked, "no request from a status line", c.outside.requests[asked:])
    j.has("claude-code-feeds-it", c.run("--plain").stdout, "5h: 98%")
    path.write_text("{ this is not JSON")
    c.run("setup", "--claude-statusline")
    j.check("damaged-settings-left-alone", path.read_text() == "{ this is not JSON", "the file as it was", path.read_text())


@journey("outside-tmux in-front-of-the-own-line twice shows-numbers", needs=("tmux",))
def statusline_in_tmux(j):
    c = j.computer()
    c.sign_in_claude(session=97)
    c.run("--plain")
    j.has("outside-tmux", c.run("setup", "--tmux").stdout, "not running inside tmux")
    c.env["TMUX_TMPDIR"] = str(c.home / "tmp")

    def tmux(*words):
        return subprocess.run(["tmux", "-L", "verify", *words], env=c.env, capture_output=True, text=True, timeout=10).stdout.strip()
    tmux("-f", "/dev/null", "new-session", "-d", "-s", "own", "sleep 60")
    j.closers.append(lambda: tmux("kill-session", "-t", "own"))
    tmux("set", "-g", "status-right", "my own line")
    c.env["TMUX"] = tmux("display-message", "-p", "#{socket_path},#{pid},0")
    c.run("setup", "--tmux")
    right = tmux("show-options", "-gv", "status-right")
    j.has("in-front-of-the-own-line", right, "clawmeter statusline", "my own line")
    c.run("setup", "--tmux")
    j.check("twice", tmux("show-options", "-gv", "status-right") == right, right, tmux("show-options", "-gv", "status-right"))
    j.has("shows-numbers", c.run("statusline").stdout, "5h", "%")


@journey("every-window right-values since one-tool off not-recorded says-how junk-refused")
def history(j):
    c = j.computer()
    claude, _ = c.sign_in_claude(), c.sign_in_codex()
    c.run("--plain")
    rows = lambda *more: [json.loads(l) for l in c.run("history", "--json", *more).stdout.splitlines()]
    first = rows()
    key = lambda r: (r["provider"], r["window"])
    j.check("every-window", {key(r) for r in first} == {("claude", "5h"), ("claude", "7d All"), ("openai", "5h"), ("openai", "7d")},
            "two windows of each tool", [key(r) for r in first])
    j.check("right-values", {key(r): r["used_percent"] for r in first}.get(("claude", "5h")) == 40, 40, first[:1])
    c.later(120)
    claude.session = 47
    c.run("--plain")
    used = [r["used_percent"] for r in rows("--provider", "claude") if r["window"] == "5h"]
    recent = [r["used_percent"] for r in rows("--provider", "claude", "--since", "1h") if r["window"] == "5h"]
    j.check("since", used == [40, 47] and recent == [47], "both readings, then only the last hour's", (used, recent))
    j.check("one-tool", {r["provider"] for r in rows("--provider", "claude")} == {"claude"}, "claude only", "others")
    c.later(20)
    count = len(rows())
    c.run("--plain", "--no-history")
    j.check("not-recorded", len(rows()) == count, count, len(rows()))
    c.run("config", "set", "usage_history", "false")
    c.later(20)
    c.run("--plain")
    j.check("off", len(rows()) == count, count, len(rows()))
    j.has("says-how", c.run("history").stderr, "clawmeter history --json")
    j.check("junk-refused", c.run("history", "--json", "--since", "junk").returncode != 0, "a refusal", "exit 0")


@journey("needs-a-key only-with-the-key accounts numbers asks-nothing")
def hub_for_t3_code(j):
    c = j.computer()
    c.sign_in_codex(program=False)
    # The README: a Claude account qualifies when it was added with its folder.
    c.sign_in_claude(folder=c.home / "work")
    c.run("providers", "source", "add", "claude", "work", "config-dir", str(c.home / "work"), "--label", "Work")
    c.run("--plain")
    j.has("needs-a-key", c.run("hub").stderr, "CLAWMETER_HUB_KEY")
    key = "invented-hub-key-" + "k" * 24
    asked = len(c.outside.requests)
    hub = subprocess.Popen([str(PROGRAM), "hub"], env={**c.env, "CLAWMETER_HUB_KEY": key}, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    j.closers.append(lambda: (hub.terminate(), hub.wait()))
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def ask(path, body=None, key=key):
        request = urllib.request.Request("http://127.0.0.1:8318/v0/management" + path, data=body and json.dumps(body).encode(),
                                         headers={"Authorization": "Bearer " + key, "Content-Type": "application/json"})
        for _ in range(60):
            try:
                with opener.open(request, timeout=5) as answer:
                    return answer.status, json.load(answer)
            except urllib.error.HTTPError as error:
                return error.code, {}
            except OSError:
                time.sleep(0.05)
        return 0, {}
    status, answer = ask("/auth-files")
    files = {f["provider"]: f for f in answer.get("files", []) if f["id"] != "claude:default"}
    asked = len(c.outside.requests)  # listing may ask Claude once for the account's address
    j.check("accounts", status == 200 and "codex" in files and "claude" in files, "a Claude and a Codex account", answer)
    j.check("only-with-the-key", ask("/auth-files", key="x" * 40)[0] == 401, 401, "another answer")
    numbers = {}
    for name, url in (("claude", "https://api.anthropic.com/api/oauth/usage"), ("codex", "https://chatgpt.com/backend-api/wham/usage")):
        _, reply = ask("/api-call", {"auth_index": files.get(name, {}).get("auth_index"), "method": "GET", "url": url,
                                     "header": {"Authorization": "Bearer $TOKEN$"}})
        numbers[name] = json.loads(reply.get("body") or "{}")
    j.check("numbers", (numbers["claude"].get("five_hour") or {}).get("utilization") == 40
            and numbers["codex"].get("rate_limit", {}).get("primary_window", {}).get("used_percent") == 20, "40 and 20 percent", numbers)
    j.check("asks-nothing", len(c.outside.requests) == asked, "answers from the kept reading", c.outside.requests[asked:])


@journey("says-newest unsigned-refused wrong-signature-refused old-program-kept older-ignored service-down")
def update(j):
    c = j.computer()
    own = c.bin / "clawmeter"
    shutil.copy(PROGRAM, own)
    tried = c.run("update", program=own)
    j.check("service-down", tried.returncode != 0 and own.read_bytes() == PROGRAM.read_bytes(), "a failure, nothing changed", tried.stdout)
    fake = b"#!/bin/sh\necho not clawmeter\n"
    sums = f"{'0' * 64}  clawmeter-linux-amd64\n{'0' * 64}  clawmeter-linux-arm64\n".encode()
    files = {"clawmeter-linux-amd64": fake, "clawmeter-linux-arm64": fake, "SHA256SUMS.txt": sums}
    c.outside.release = {"tag": "v99.0.0", "files": files}
    tried = c.run("update", program=own)
    j.has("says-newest", tried.stdout, "v99.0.0")
    j.check("unsigned-refused", tried.returncode != 0 and "unsigned updates are refused" in tried.stderr, "a refusal", tried.stderr)
    files["SHA256SUMS.txt.minisig"] = (b"untrusted comment: invented\nRWQ" + b"A" * 97 + b"\ntrusted comment: invented\n" + b"A" * 86 + b"==\n")
    tried = c.run("update", program=own)
    j.check("wrong-signature-refused", tried.returncode != 0, "a refusal", tried.stdout)
    j.check("old-program-kept", own.read_bytes() == PROGRAM.read_bytes(), "the program as it was", "another file")
    c.outside.release["tag"] = "v0.1.0"
    tried = c.run("update", program=own)
    j.check("older-ignored", tried.returncode == 0 and "up to date" in tried.stdout and own.read_bytes() == PROGRAM.read_bytes(), "no step back", tried.stdout)


@journey("version help-of-every-command help-changes-nothing unknown-word finds-the-tools unavailable-with-reason "
         "doctor diagnose diagnose-raw-hides-the-login")
def look_around(j):
    c = j.computer()
    c.sign_in_claude(), c.sign_in_codex()
    j.check("version", bool(re.fullmatch(r"clawmeter v?\d+\.\d+\.\d+\S*", c.run("version").stdout.strip())) and
            c.run("--version").stdout == c.run("version").stdout, "clawmeter and a version number, the same both ways", c.run("version").stdout)
    files = lambda: {str(p) for p in c.home.rglob("*") if p.is_file()}
    before, asked, mute = files(), len(c.outside.requests), []
    for word in ("status", "statusline", "providers", "setup", "doctor", "tray", "hub", "history", "config"):
        done = c.run(word, "--help")
        if done.returncode or not re.search(r"usage", done.stdout + done.stderr, re.I):
            mute.append(word)
    whole = c.run("--help").stdout
    j.check("help-of-every-command", not mute and all(w in whole for w in ("status", "tray", "setup", "history", "--check", "--agent")),
            "a text for each", mute)
    new = {f for f in files() - before if "clawmeter" in f and not f.endswith(".lock")}
    j.check("help-changes-nothing", not new and len(c.outside.requests) == asked, "no file and no request", (new, c.outside.requests[asked:]))
    done = c.run("nosuchcommand")
    j.check("unknown-word", done.returncode != 0 and "nosuchcommand" in done.stdout + done.stderr, "a failure that names it", done.stderr)
    text = c.run("providers").stdout
    entry = lambda name, text: next((l for l in text.splitlines() if re.search(rf"[●✓○✗\-*] *{name} ", l)), "")
    j.check("finds-the-tools", bool(entry("Claude", text)) and "no credentials" not in entry("Claude", text) + entry("Codex", text)
            and "no credentials" in entry("Cursor|Kimi", text) + entry("Kimi", text) + entry("Copilot", text) + entry("Antigravity", text),
            "Claude and Codex ready, others without credentials", text)
    j.has("unavailable-with-reason", c.run("--plain", "--all").stdout, "Claude:", "Codex:", "OpenRouter")
    j.has("doctor", c.run("doctor").stdout, "Claude", "Codex", "Browser extension", "tmux")
    text = c.run("providers", "diagnose", "codex", "--pretty").stdout
    try:
        parsed = json.loads(text)
    except ValueError:
        parsed = None
    j.check("diagnose", bool(parsed) and "60" in text and "example.invalid" not in text, "numbers without the address", text)
    c.later(20)
    raw = c.run("providers", "diagnose", "claude", "--raw").stdout
    j.has("diagnose-raw-hides-the-login", raw, "five_hour", "40", lacks=["invented-claude-token", "example.invalid"])


@journey("off-by-default shown-with-its-source changes-no-number not-when-it-does-not-matter")
def announced_reset(j):
    c = j.computer()
    codex = c.sign_in_codex()     # 60% of the week after half of it: runs out before its reset
    c.outside.announced = time.time() + 20 * 3600
    before = c.run("--plain").stdout
    j.check("off-by-default", "announced" not in before and not c.outside.asked("codex-resets.com"), "no line and no request", before)
    c.run("config", "set", "codex_reset_announcements", "true")
    c.later(20)
    text = c.run("--plain").stdout
    j.has("shown-with-its-source", text, "Reset announced for ~", "codex-resets.com")
    j.has("changes-no-number", text, "5h: 20%", "7d: 60%")
    c.later(20)
    codex.week = 10
    c.codex_program_says(codex)
    j.has("not-when-it-does-not-matter", c.run("--plain").stdout, "7d: 10%", lacks=["announced"])


# ---- in the panel

TRAY = ("dbus-daemon",)


def started(j, c, sign="40%", program=None):
    from desktop import wait_for
    d = j.desktop(c)
    d.start_tray(program)
    wait_for(lambda: sign in d.words(), 15, f"the menu does not show {sign!r}")
    return d


def soon(ready, seconds=8):
    from desktop import wait_for
    try:
        return bool(wait_for(ready, seconds, "no"))
    except RuntimeError:
        return False


@journey("icon tooltip-names-the-worst rows same-as-command-line refresh-asks-again picture-changes "
         "keeps-one-row lets-it-go opens-the-dashboard version problem-report quit", needs=TRAY)
def tray_menu(j):
    c = j.computer()
    c.sign_in_claude()
    codex = c.sign_in_codex()
    d = started(j, c)
    j.check("icon", len(set(d.picture()[2])) > 4, "a drawn icon", d.picture()[:2])
    d.keep_picture("icon-1.png")
    d.keep("tray-1.txt")
    j.has("tooltip-names-the-worst", d.tooltip(), "Codex", "7-Day", "60%", "2d8h")
    rows = d.words()
    j.check("rows", all(re.search(p, rows) for p in (r"5h .*40% used .*80% at reset", r"7d .*30% used", r"5h .*20% used",
                                                     r"7d .*60% used .*120% at reset.*runs out in 2d 8h")), "four rows with use and forecast", rows)
    text = c.run("--plain").stdout
    j.check("same-as-command-line", all(f": {n}%" in text for n in (40, 30, 20, 60)), "the same four numbers", text)
    before = d.picture()
    codex.week = 91
    c.codex_program_says(codex)
    d.click("Refresh Now")
    j.check("refresh-asks-again", soon(lambda: "91% used" in d.words()), "91% used after the click", d.words())
    j.check("picture-changes", soon(lambda: d.picture() != before), "another icon at 91 than at 60 percent", "the same icon")
    d.keep_picture("icon-2.png")
    d.click("5h ")
    j.check("keeps-one-row", soon(lambda: "Claude" in d.tooltip() and "5-Hour" in d.tooltip()), "Claude 5-Hour in the tooltip", d.tooltip())
    d.click("5h ")
    j.check("lets-it-go", soon(lambda: "Codex" in d.tooltip()), "Codex again", d.tooltip())
    d.click("Claude")
    j.check("opens-the-dashboard", soon(lambda: any("claude.ai" in u for u in c.opened)), "a claude.ai page", c.opened)
    shown = c.run("version").stdout.split()[-1]
    j.has("version", d.words(), f"Clawmeter {shown}")
    d.click("Report a problem")
    j.check("problem-report", soon(lambda: any("github.com/tnunamak/clawmeter" in u for u in c.opened)), "the project's issue page", c.opened)
    d.click("Quit")
    j.check("quit", soon(lambda: d.tray.poll() == 0), "the program ends with 0", d.tray.poll())


@journey("quiet-below warns-at-own-limit once critical-at-own-limit available-again", needs=TRAY)
def tray_notices(j):
    c = j.computer()
    codex = c.sign_in_codex(session=20, week=30)
    for key, value in (("warning_threshold", "50"), ("critical_threshold", "70"), ("notify_quota_available", "true")):
        c.run("config", "set", key, value)
    d = started(j, c, "20% used")

    def use(session, week=30):
        codex.session, codex.week = session, week
        c.codex_program_says(codex)
        d.click("Refresh Now")
        soon(lambda: f"{session}% used" in d.words() and "Refreshing" not in d.words())
        time.sleep(0.5)
        return [n["title"] for n in d.notices]
    j.check("quiet-below", use(45) == [], "no notice at 45%", d.notices)
    j.check("warns-at-own-limit", use(55) == ["Codex usage warning"] and "55%" in d.notices[0]["text"], "one warning at 55%", d.notices)
    j.check("once", use(56) == ["Codex usage warning"], "no second warning", d.notices)
    j.check("critical-at-own-limit", use(75) == ["Codex usage warning", "Codex usage critical"], "a critical notice at 75%", d.notices)
    use(100)
    told = len(d.notices)
    use(3)
    j.check("available-again", any("available again" in n["title"] for n in d.notices[told:]), "Codex quota available again", d.notices[told:])
    d.keep("tray-notices.txt")


@journey("off-at-first on works-at-login off-again by-command", needs=TRAY)
def launch_at_login(j):
    c = j.computer()
    c.sign_in_claude()
    entry = c.home / ".config/autostart/clawmeter.desktop"

    def at_login():
        """The command that a desktop runs at login for this entry, or nothing (freedesktop's rules)."""
        lines = dict(l.split("=", 1) for l in entry.read_text().splitlines() if "=" in l) if entry.exists() else {}
        if lines.get("Hidden") == "true" or lines.get("X-GNOME-Autostart-enabled") == "false":
            return ""
        return lines.get("Exec", "")
    d = started(j, c)
    ticked = lambda: d.find("Launch at login")[2].get("toggle-state") == 1
    j.check("off-at-first", not at_login() and not ticked(), "no entry and no tick", at_login())
    d.click("Launch at login")
    j.check("on", soon(lambda: ticked() and at_login()), "a tick and an entry", at_login())
    d.stop_tray()
    command = at_login().replace('"', "")
    if command:
        d.item = None
        d.tray = subprocess.Popen(command.split(), env=c.env, cwd=c.home, stdout=d.log, stderr=d.log)
    j.check("works-at-login", bool(command) and soon(lambda: "40%" in d.words()), "the entry's command shows the tray", command)
    if command:
        d.click("Launch at login")
        j.check("off-again", soon(lambda: not at_login() and not ticked()), "no entry and no tick", at_login())
    c.run("tray", "--install")
    on = at_login()
    c.run("tray", "--uninstall")
    j.check("by-command", bool(on) and not at_login(), "on, then off", (on, at_login()))


@journey("problem-shown hidden stays-hidden brought-back trouble-shown update-offered nothing-signed-in second-account", needs=TRAY)
def tray_when_things_change(j):
    c = j.computer()
    claude = c.sign_in_claude()
    c.sign_in_codex()
    claude.answer = 401
    c.outside.trouble = {"CLI": "major_outage"}
    c.outside.release = {"tag": "v99.0.0", "files": {}}
    d = started(j, c, "20% used")
    j.check("problem-shown", soon(lambda: "expired" in d.words()), "the ended Claude login", d.words())
    j.check("trouble-shown", soon(lambda: "ajor outage" in d.words()), "Codex's outage", d.words())
    j.check("update-offered", soon(lambda: "v99.0.0" in d.words()), "the new version in the menu", d.words())
    d.keep("tray-problems.txt")
    d.click("Hide Claude")
    top = lambda: [i[1] for i in d.menu()]
    j.check("hidden", soon(lambda: not any(w.startswith("Claude") for w in top())), "no Claude in the menu", d.words())
    c.later(20)
    j.has("stays-hidden", c.run("--plain").stdout, "Codex:", lacks=["Claude"])
    claude.answer = 200
    d.click("Claude")   # under Settings > Show hidden providers
    j.check("brought-back", soon(lambda: "40% used" in d.words(), 12), "Claude's numbers again", d.words())
    c = j.computer()
    d = j.desktop(c)
    d.start_tray()
    time.sleep(1.5)
    j.check("nothing-signed-in", "% used" not in d.words() and "Quit" in d.words(), "a menu without numbers", d.words())
    c = j.computer()
    c.sign_in_claude()
    c.sign_in_claude("bea", folder=c.home / "work", session=97, week=50)
    c.run("providers", "source", "add", "claude", "work", "config-dir", str(c.home / "work"), "--label", "Work")
    d = started(j, c, "97% used")
    j.has("second-account", d.words(), "Work", "40% used", "97% used")


@journey("old-numbers-stay says-how-old unknown-reading-time back-at-one-click", needs=TRAY)
def tray_after_an_outage(j):
    """A tool cannot be read for a while; the person keeps clicking, and it comes back."""
    c = j.computer()
    codex = c.sign_in_codex()
    d = started(j, c, "20% used")
    codex.answer = 503
    (c.bin / "codex-state.json").rename(c.bin / "away.json")
    asked = lambda: sum("wham/usage" in p for _, _, _, p in c.outside.requests)
    for _ in range(4):
        before = asked()
        d.click("Refresh Now")
        soon(lambda: asked() > before and "Refreshing" not in d.words())
    words = d.words()
    d.keep("tray-outage.txt")
    j.has("old-numbers-stay", words, "20% used", "60% used")
    j.check("says-how-old", len(re.findall(r"\(as of \d\d:\d\d\)", words)) == 2, "both rows with the time of their reading", words)
    # Reopen the tray during the same outage, with a retained reading whose
    # timestamp was never recorded. Only the private synthetic usage cache
    # changes; its numbers and the rest of its record remain as before.
    d.click("Quit")
    if not soon(lambda: d.tray.poll() == 0, 20):
        raise RuntimeError("the tray did not quit")
    cache = c.home / ".cache/clawmeter/usage.json"
    kept = json.loads(cache.read_text())
    zero = "0001-01-01T00:00:00Z"
    kept["fetched_at"] = zero
    for reading in kept["provider_data"].values():
        reading["fetched_at"] = reading["polled_at"] = zero
        reading["stale"] = True
        for window in reading.get("windows") or []:
            window["observed_at"] = zero
    cache.write_text(json.dumps(kept))
    d.start_tray()
    soon(lambda: "Usage reading is old (time unknown)" in d.words(), 15)
    words = d.words()
    j.has("unknown-reading-time", words, "20% used", "60% used", "Usage reading is old (time unknown)", lacks=["Usage last read"])
    (c.bin / "away.json").unlink()
    codex.answer, codex.session = 200, 47
    c.codex_program_says(codex)
    d.click("Refresh Now")
    j.check("back-at-one-click", soon(lambda: "47% used" in d.words()), "47% used after one click", d.words())


@journey("installed waits-for-login resets-in-popup credit-in-popup account-numbers-named in-the-tray on-the-command-line for-agents "
         "doctor-sees-it no-credits-drops-the-old-balance balance-comes-back no-credits-is-no-error refused-field-named refused-field-in-file used-up-credits signed-out-again", needs=(*TRAY, "chromium"))
def browser_extension(j):
    from browser import Browser, chromium
    c = j.computer()
    ada = c.sign_in_claude()
    ada.resets_left, ada.api_credit, ada.api_spent = 2, 12345, 655
    d = started(j, c)
    done = c.run("setup", "--browser-extension")
    j.check("installed", done.returncode == 0 and (c.home / ".local/share/clawmeter/extension/manifest.json").is_file(), "the extension's files", done.stdout + done.stderr)
    browser = Browser(c, chromium())
    j.closers.append(browser.close)
    popup = browser.popup()
    j.check("waits-for-login", soon(lambda: "Signed out" in popup.words()), "a note that nobody is signed in", popup.words())
    c.outside.browser_login = [ada]
    popup.click("Open Claude")
    j.check("resets-in-popup", soon(lambda: "2 resets" in popup.words(), 25), "Ada Example, 2 resets", popup.words())
    j.check("credit-in-popup", soon(lambda: "$123.45" in popup.words(), 10), "$123.45", popup.words())
    j.check("account-numbers-named", soon(lambda: "Claude: numbers are missing." in popup.words(), 15)
            and "Couldn't check account numbers" not in popup.words(), "the account line names Claude, not the error line", popup.words())
    c.keep("popup.txt", popup.words())
    j.check("in-the-tray", soon(lambda: "$123.45" in d.words() and "Resets: 2" in d.words(), 15), "$123.45 left and 2 resets", d.words())
    d.keep("tray-extension.txt")
    j.has("on-the-command-line", c.run("--plain").stdout, "$123.45")
    j.has("for-agents", c.run("status", "--agent").stdout, "123.45")
    text = c.run("doctor").stdout
    j.check("doctor-sees-it", bool(re.search(r"Browser extension: +connected", text)), "a connected extension", text[-600:])
    # The Console now answers that this organization never bought credits: the
    # balance read before must not stay anywhere.
    never_bought = {"amount": None, "amount_without_scoped_credits": None, "currency": None, "balance": {"credits": None}}
    ada.credit_answer, ada.api_spent = never_bought, 0
    popup = browser.popup()
    popup.click("Refresh")
    said = soon(lambda: "no credits" in popup.words(), 25)
    gone = soon(lambda: "$123.45" not in d.words(), 15)
    shown = c.run("--plain").stdout + c.run("status", "--agent").stdout
    j.check("no-credits-drops-the-old-balance", said and gone and "123.45" not in shown,
            "no credits in the popup, and no $123.45 in the tray or on the command line", popup.words() + d.words() + shown)
    del ada.credit_answer
    ada.api_spent = 655
    popup.click("Refresh")
    # The popup shows the balance only when the whole check has ended.
    j.check("balance-comes-back", soon(lambda: "$123.45" in popup.words() and "$123.45" in d.words(), 25),
            "$123.45 in the popup and the tray again", popup.words() + d.words())
    # Two more organizations: one never bought credits, one has an answer that
    # the extension must refuse. Ada's credits are used up meanwhile.
    bea, cyd = (c.sign_in_claude(name, folder=c.home / name) for name in ("bea", "cyd"))
    bea.api_credit = cyd.api_credit = bea.api_spent = cyd.api_spent = 0
    bea.credit_answer = never_bought
    cyd.credit_answer = {"amount": "secret-4242", "amount_without_scoped_credits": 0, "currency": "USD"}
    ada.credit_answer = {"amount": 0, "amount_without_scoped_credits": 0, "currency": "USD", "tranches": [], "promo_tranches": []}
    c.outside.browser_login = [ada, bea, cyd]
    popup = browser.popup()
    popup.click("Refresh")
    soon(lambda: "no credits" in popup.words(), 25)
    words = popup.words()
    c.keep("popup-credits.txt", words)
    j.check("no-credits-is-no-error", f"{bea.name} API" in words and "no credits" in words and words.count("couldn't read") == 1, "Bea without credits, one refusal", words)
    j.has("refused-field-named", words, f"{cyd.name} API", "amount: text instead of a number", lacks=["secret-4242"])
    unread = c.home / ".cache/clawmeter/claude-api-unread.json"
    j.has("refused-field-in-file", unread.read_text() if soon(unread.is_file, 10) else "", '"field":"amount"', '"problem":"text instead of a number"', lacks=["secret-4242", cyd.name])
    j.check("used-up-credits", "$0.00" in words and soon(lambda: "$123.45" not in d.words(), 15), "a balance of $0.00, and not the old one in the tray", words + d.words())
    c.outside.browser_login = None
    again = browser.popup()
    j.check("signed-out-again", soon(lambda: again.words().strip() != "", 5) and "Clawmeter" in again.words(), "a popup that still works", again.words())
