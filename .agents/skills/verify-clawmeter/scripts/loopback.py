#!/usr/bin/env python3
"""The opencode journeys, against an invented OpenCode on this computer. verify.py starts them in its closed space."""
import argparse
import base64
import contextlib
import datetime
import http.server
import json
import pathlib
import re
import socket
import subprocess
import tempfile
import threading
import time
import traceback

ROOT = pathlib.Path(__file__).resolve().parents[4]
DISABLED = "alibaba alibaba_token antigravity kimi kimik2 openai gemini copilot deepseek openrouter jetbrains synthetic xai zai claude claude_api opencode_free openai_api claude_web".split()
SECRET = "synthetic-fixture-verify-only"
EMAIL = "verify@example.invalid"


class Failed(Exception):
    pass


class Blocked(Exception):
    pass


SAID = {}  # claim -> held


def claim(name, ok):
    if name not in CLAIMS[name.split("/")[0]]:
        raise KeyError(f"the claim {name} is not declared")
    SAID[name] = bool(ok)
    print(f"{'PASS' if ok else 'FAIL'} {name}", flush=True)


def parse_stamp(stamp):
    return datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp()


class Fixture:
    def __init__(self, home, evidence, rolling=50, seconds=10800):
        self.evidence = evidence
        self.home = home
        self.calls = 0
        self.requests = 0
        self.status = 200
        self.rolling = rolling
        self.reset = time.time() + seconds
        self.weekly_reset = time.time() + 345600
        fixture = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                fixture.requests += 1
                auth = "Basic " + base64.b64encode(f"opencode:{SECRET}".encode()).decode()
                if self.path.split("?", 1)[0] != "/api/experimental/usage/limits" or self.headers.get("Authorization") != auth:
                    self.send_error(400)
                    return
                if fixture.status != 200:
                    self.send_error(fixture.status)
                    return
                body = json.dumps({"data": {"go": {
                    "rolling": {"percent": fixture.rolling, "resetsAt": int(fixture.reset * 1000)},
                    "weekly": {"percent": 25, "resetsAt": int(fixture.weekly_reset * 1000)}
                }, "budgets": [], "email": EMAIL, "token": SECRET}}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_):
                pass

        for name in ("config", "cache", "state", "data", "tmp", "claude", "codex"):
            (home / name).mkdir(parents=True)
        try:
            self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        except OSError as err:
            raise Blocked(f"cannot bind loopback fixture: {err}") from err
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        (home / "state/opencode").mkdir()
        (home / "state/opencode/service.json").write_text(json.dumps({
            "url": f"http://127.0.0.1:{self.server.server_port}", "password": SECRET
        }))
        settings = (
            "providers:\n  opencode: {enabled: true}\n" +
            "".join(f"  {name}: {{enabled: false}}\n" for name in DISABLED) +
            "settings:\n  poll_interval: 300\n  check_for_updates: false\n"
            "  codex_reset_announcements: false\n  usage_history: false\n")
        (home / "config/clawmeter").mkdir()
        (home / "config/clawmeter/config.yaml").write_text(settings)
        self.env = {"PATH": "/usr/bin:/bin", "HOME": str(home), "LANG": "C.UTF-8",
                    "TZ": "UTC", "NO_PROXY": "127.0.0.1",
                    **{"XDG_" + key.upper() + "_HOME": str(home / key)
                       for key in ("config", "cache", "state", "data")},
                    "TMPDIR": str(home / "tmp"), "CLAUDE_CONFIG_DIR": str(home / "claude"),
                    "CODEX_HOME": str(home / "codex")}

    def run(self, *args, expected=0):
        command = [str(ROOT / "clawmeter"), "status", *args, "--no-history"]
        self.calls += 1
        p = subprocess.run(command, env=self.env, capture_output=True, text=True, timeout=30)
        (self.evidence / f"{self.calls:02d}.txt").write_text(
            f"argv={command[1:]}\nexit={p.returncode}\nstdout:\n{p.stdout}\nstderr:\n{p.stderr}")
        if p.returncode != expected:
            raise Failed(f"CLI {args}: expected exit {expected}, got {p.returncode}")
        return p.stdout

    def wait_for_reset(self, before):
        """The product keeps its reading for a while, so only real time brings the reset."""
        if time.time() >= self.reset:
            raise Blocked("this computer took longer than the 12 seconds before the reset; run it again")
        if "out now" not in before:
            raise Failed("the limit is not shown as used up before its reset")
        time.sleep(self.reset - time.time() + 0.5)

    def close(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join()


@contextlib.contextmanager
def fixture(evidence, **kwargs):
    with tempfile.TemporaryDirectory(prefix="verify-clawmeter-") as tmp:
        f = Fixture(pathlib.Path(tmp).resolve() / "home", evidence, **kwargs)
        try:
            yield f
        finally:
            f.close()


def opencode(raw):
    """The fixture's provider. Any other one would be a real account of the person who runs this."""
    providers = json.loads(raw)["providers"]
    if list(providers) != ["opencode"]:
        raise Failed(f"only the fixture may be read; saw {sorted(providers)}. Turn the others off in DISABLED")
    return providers["opencode"]


def windows(provider):
    return {w["name"]: w for w in provider["view"]["windows"]}


def forecast(evidence):
    with fixture(evidence / "normal") as f:
        plain = f.run("--plain")
        provider = opencode(f.run("--json"))
        v = windows(provider)
        observed = parse_stamp(provider["usage"]["fetched_at"])
        if abs(time.time() - observed) > 60:
            raise Failed(f"the reading has the wrong time: {provider['usage']['fetched_at']}")
        # Independent elapsed-window calculation, from fixture inputs and observed time.
        expect = {name: used * length / (length - (reset - observed))
                  for name, used, length, reset in (("5h", 50, 18000, f.reset),
                                                    ("7d", 25, 604800, f.weekly_reset))}
        claim("forecast/average-pace", all(
            v[n]["forecast"]["state"] == "known" and
            abs(v[n]["forecast"]["pct"] - exp) < 1 for n, exp in expect.items()))
        claim("forecast/runs-out-and-lasts", v["5h"]["exhaustion"]["state"] == "runs_out"
              and v["7d"]["exhaustion"]["state"] == "lasts"
              and "runs out in" in plain and "7d: 25%" in plain)
    with fixture(evidence / "expired", rolling=100, seconds=12) as f:
        plain = f.run("--plain")
        f.wait_for_reset(plain)
        claim("forecast/already-out", "out now" in plain and "5h: 100%" in plain)
        plain = f.run("--plain")
        v = windows(opencode(f.run("--json")))["5h"]
        claim("forecast/past-reset-unknown", "forecast pending" in plain and "out now" not in plain
              and v["forecast"]["state"] == "stale" and "pct" not in v["forecast"]
              and v["exhaustion"]["state"] == "unknown")


def json_for_programs(evidence):
    try:
        import jsonschema
    except ImportError as err:
        raise Blocked("install Python jsonschema in the harness environment") from err
    schema = json.loads((ROOT / "docs/schemas/status-v1.schema.json").read_text())
    validator = jsonschema.Draft202012Validator(schema)
    with fixture(evidence / "normal") as f:
        plain = f.run("--plain")
        raw = f.run("--json")
        agent = f.run("--agent")
        parsed = json.loads(raw)
        claim("json-for-programs/schema", not list(validator.iter_errors(parsed)))
        provider = opencode(raw)
        view = windows(provider)
        usage = {w["name"]: w for w in provider["usage"]["windows"]}
        claim("json-for-programs/screen-parity", all(
            view[n]["used"] == usage[n]["utilization"] == pct
            and f"{n}: {pct}%" in plain
            and f"OpenCode {n}(current={pct}%" in agent
            for n, pct in (("5h", 50), ("7d", 25))))
        claim("json-for-programs/forecast-parity",
              bool(re.search(r"OpenCode 5h\(current=50%,projected_at_reset=125%", agent))
              and abs(view["5h"]["forecast"]["pct"] - 125) < 1
              and abs(view["7d"]["forecast"]["pct"] - 58.33) < 1
              and "projected_at_reset=58.3%" in agent)
        claim("json-for-programs/no-private-fixture-values", all(
            marker not in plain + raw + agent for marker in (SECRET, EMAIL, str(f.home))))
    with fixture(evidence / "expired", rolling=100, seconds=12) as f:
        f.wait_for_reset(f.run("--plain"))
        raw = f.run("--json")
        agent = f.run("--agent")
        v = windows(opencode(raw))["5h"]
        claim("json-for-programs/unknown-not-zero", "pct" not in v["forecast"]
              and v["forecast"]["state"] == "stale"
              and not re.search(r"OpenCode 5h\([^)]*projected_at_reset=0%", agent)
              and not list(validator.iter_errors(json.loads(raw))))


def comes_back_later(evidence):
    with fixture(evidence / "recovery", rolling=100, seconds=12) as f:
        fresh = opencode(f.run("--provider", "opencode", "--json"))
        claim("comes-back-later/fresh", f.requests > 0 and windows(fresh)["5h"]["used"] == 100
              and fresh["view"]["reading"]["state"] == "fresh")
        f.wait_for_reset(f.run("--provider", "opencode", "--plain"))
        f.status = 503
        before = f.requests
        plain = f.run("--provider", "opencode", "--plain", expected=1)
        old = opencode(f.run("--provider", "opencode", "--json", expected=1))
        claim("comes-back-later/stale-retained", f.requests > before and "stale (updated" in plain
              and "5h: 100%" in plain and old["usage"].get("stale") is True
              and old["usage"]["fetched_at"] == fresh["usage"]["fetched_at"]
              and old["view"]["reading"]["state"] == "stale"
              and windows(old)["5h"]["used"] == 100)
        f.status = 200
        f.rolling = 35
        f.reset = time.time() + 10800
        before = f.requests
        new = opencode(f.run("--provider", "opencode", "--json"))
        claim("comes-back-later/restored", f.requests > before and windows(new)["5h"]["used"] == 35
              and new["view"]["reading"]["state"] == "fresh"
              and new["usage"]["fetched_at"] != fresh["usage"]["fetched_at"])


JOURNEYS = {"forecast": forecast, "json-for-programs": json_for_programs,
            "comes-back-later": comes_back_later}
SUBDIRS = {"forecast": ("normal", "expired"), "json-for-programs": ("normal", "expired"),
           "comes-back-later": ("recovery",)}


CLAIMS = {name: [f"{name}/{claim}" for claim in claims.split()] for name, claims in {
    "forecast": "average-pace runs-out-and-lasts already-out past-reset-unknown",
    "json-for-programs": "schema screen-parity forecast-parity no-private-fixture-values unknown-not-zero",
    "comes-back-later": "fresh stale-retained restored"}.items()}



def report_journey(name, evidence, run):
    """Record every declared claim and the child's result, even on an exception."""
    claims = CLAIMS[name]
    for one in claims:
        SAID.pop(one, None)
    stopped = None
    try:
        run(evidence)
    except Blocked as err:
        stopped = "BLOCKED"
        print(f"BLOCKED {name}: {err}", flush=True)
    except Exception as err:
        stopped = "FAIL"
        traceback.print_exc()
        print(f"FAIL {name}: {err}", flush=True)
    missing = [one for one in claims if one not in SAID]
    for one in missing:
        print(f"{stopped or 'FAIL'} {one}: not reached", flush=True)
    if stopped == "FAIL" or any(SAID.get(one) is False for one in claims):
        return 1
    if stopped == "BLOCKED":
        return 2
    return 1 if missing else 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("journey", choices=["all", *JOURNEYS])
    parser.add_argument("--evidence-dir", type=pathlib.Path, required=True)
    args = parser.parse_args()
    if any(name != "lo" for _, name in socket.if_nameindex()):
        print(f"BLOCKED {args.journey}: verify.py starts this file, in a space without a network")
        return 2
    args.evidence_dir.mkdir(parents=True, exist_ok=True)
    results = []
    for name in JOURNEYS if args.journey == "all" else [args.journey]:
        evidence = pathlib.Path(tempfile.mkdtemp(prefix=name + "-", dir=args.evidence_dir))
        for subdir in SUBDIRS[name]:
            (evidence / subdir).mkdir()
        print(f"EVIDENCE {name} {evidence}", flush=True)
        results.append(report_journey(name, evidence, JOURNEYS[name]))
    return 1 if 1 in results else 2 if 2 in results else 0


if __name__ == "__main__":
    raise SystemExit(main())
