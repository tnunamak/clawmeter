"""One invented person's computer: a fresh home folder and the built program in it."""
import base64
import datetime
import json
import os
import pathlib
import re
import shutil
import stat
import subprocess
import time

from outside import ClaudeAccount, CodexAccount, Outside

ROOT = pathlib.Path(__file__).resolve().parents[4]
PROGRAM = ROOT / "clawmeter"

# Codex's own program answers over stdin. This one gives the invented account's numbers.
CODEX = '''#!/usr/bin/python3
import json, sys, pathlib
here = pathlib.Path(__file__)
state = json.loads(here.with_name("codex-state.json").read_text())
for line in sys.stdin:
    message = json.loads(line)
    if message.get("method") == "account/read":
        result = {"account": {"type": "chatgpt", "email": state["email"], "planType": "pro"}, "requiresOpenaiAuth": True}
    elif message.get("method") == "account/rateLimits/read":
        with here.with_name("codex-asked").open("a") as asked:
            asked.write("x")
        if state["problem"]:
            print(json.dumps({"id": message["id"], "error": {"code": -1, "message": state["problem"]}}), flush=True)
            continue
        result = {"rateLimits": state["limits"], "rateLimitsByLimitId": {"codex": state["limits"]}}
    else:
        result = {}
    if "id" in message:
        print(json.dumps({"id": message["id"], "result": result}), flush=True)
'''


class Computer:
    def __init__(self, folder, evidence):
        self.evidence = pathlib.Path(evidence)
        self.evidence.mkdir(parents=True, exist_ok=True)
        self.home = pathlib.Path(folder).resolve() / "home"
        self.bin = self.home / "bin"
        for name in (".config", ".cache", ".local/state", ".local/share", "tmp", "bin"):
            (self.home / name).mkdir(parents=True)
        self.calls = 0
        self.outside = Outside(folder)
        self.shim("gh", "#!/bin/sh\nexit 1\n")
        self.opened_log = self.home / "opened.txt"
        self.shim("xdg-open", f'#!/bin/sh\nprintf "%s\\n" "$1" >> "{self.opened_log}"\n')
        self.env = {
            "HOME": str(self.home), "PATH": f"{self.bin}:/usr/bin:/bin", "SHELL": "/bin/sh",
            "LANG": "C.UTF-8", "TZ": "UTC", "USER": "someone", "TMPDIR": str(self.home / "tmp"),
            "XDG_CONFIG_HOME": str(self.home / ".config"), "XDG_CACHE_HOME": str(self.home / ".cache"),
            "XDG_STATE_HOME": str(self.home / ".local/state"), "XDG_DATA_HOME": str(self.home / ".local/share"),
            "XDG_RUNTIME_DIR": str(self.home / "tmp"),
            "HTTPS_PROXY": self.outside.url, "HTTP_PROXY": self.outside.url, "NO_PROXY": "127.0.0.1,localhost",
            "SSL_CERT_FILE": str(self.outside.certificate), "SSL_CERT_DIR": str(self.home / "no-certificates"),
        }

    def shim(self, name, text):
        path = self.bin / name
        path.write_text(text)
        path.chmod(path.stat().st_mode | stat.S_IXUSR)

    @property
    def opened(self):
        return self.opened_log.read_text().splitlines() if self.opened_log.exists() else []

    @property
    def config(self):
        return self.home / ".config/clawmeter/config.yaml"

    def sign_in_claude(self, word="ada", folder=None, **numbers):
        account = ClaudeAccount(word, **numbers)
        self.outside.claude.append(account)
        folder = folder or self.home / ".claude"
        folder.mkdir(parents=True, exist_ok=True)
        self.write_login(folder, account)
        profile = {"oauthAccount": {"organizationUuid": account.organization, "emailAddress": account.email}}
        beside = self.home / ".claude.json" if folder == self.home / ".claude" else folder / ".claude.json"
        beside.write_text(json.dumps(profile))
        return account

    @staticmethod
    def write_login(folder, account, hours=8):
        path = folder / ".credentials.json"
        path.write_text(json.dumps({"claudeAiOauth": {
            "accessToken": account.token, "refreshToken": account.token + "-refresh",
            "expiresAt": int((time.time() + hours * 3600) * 1000),
            "scopes": ["user:inference", "user:profile"], "subscriptionType": "max"}}))
        path.chmod(0o600)

    def sign_in_codex(self, word="ada", folder=None, program=True, **numbers):
        account = CodexAccount(word, **numbers)
        self.outside.codex.append(account)
        folder = folder or self.home / ".codex"
        folder.mkdir(parents=True, exist_ok=True)
        part = lambda value: base64.urlsafe_b64encode(json.dumps(value).encode()).decode().rstrip("=")
        token = ".".join([part({"alg": "none"}), part({"email": account.email, "exp": int(time.time()) + 86400,
            "https://api.openai.com/auth": {"chatgpt_account_id": account.account, "chatgpt_plan_type": "pro"}}), "x"])
        (folder / "auth.json").write_text(json.dumps({"OPENAI_API_KEY": None, "tokens": {
            "access_token": account.token, "refresh_token": "invented", "id_token": token,
            "account_id": account.account}}))
        if program:
            self.shim("codex", CODEX)
            self.codex_program_says(account)
        return account

    def codex_program_says(self, account, problem=None):
        window = lambda used, minutes, reset: {"usedPercent": used, "windowDurationMins": minutes, "resetsAt": int(reset)}
        (self.bin / "codex-state.json").write_text(json.dumps({"email": account.email, "problem": problem, "limits": {
            "limitId": "codex", "limitName": None, "primary": window(account.session, 300, account.session_reset),
            "secondary": window(account.week, 10080, account.week_reset), "rateLimitReachedType": None}}))

    def codex_asked(self):
        """How often somebody asked Codex's program for the limits."""
        path = self.bin / "codex-asked"
        return len(path.read_text()) if path.exists() else 0

    def run(self, *args, stdin="", env=None, program=None, timeout=45):
        """Run the program as a person would. Returns the finished process."""
        self.calls += 1
        done = subprocess.run([str(program or PROGRAM), *args], env={**self.env, **(env or {})}, input=stdin,
                              capture_output=True, text=True, timeout=timeout, cwd=self.home)
        self.keep(f"{self.calls:02d}-{'-'.join(a.strip('-/').split('/')[-1] for a in args[:3]) or 'status'}.txt",
                  f"$ clawmeter {' '.join(args)}\nexit {done.returncode}\n--- out\n{done.stdout}\n--- err\n{done.stderr}")
        return done

    def keep(self, name, text):
        (self.evidence / name).write_text(text)

    def forget_cache(self):
        """The program keeps a reading for a while; a person waits, a test starts afresh."""
        shutil.rmtree(self.home / ".cache/clawmeter", ignore_errors=True)

    def later(self, minutes):
        """Let time pass without waiting: every stored time and every reset moves back together."""
        for account in self.outside.claude + self.outside.codex:
            account.session_reset -= minutes * 60
            account.week_reset -= minutes * 60

        def back(match):
            stamp = datetime.datetime.fromisoformat(match[1] + "+00:00") - datetime.timedelta(minutes=minutes)
            return stamp.strftime("%Y-%m-%dT%H:%M:%S") + (match[2] or "") + "Z"
        for folder in (".cache/clawmeter", ".local/state/clawmeter"):
            for path in (self.home / folder).rglob("*.json*"):
                text = path.read_text()
                path.write_text(re.sub(r"(2\d{3}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?Z", back, text))

    def close(self):
        self.keep("requests.txt", "\n".join(f"{m} {h}{p}" for _, m, h, p in self.outside.requests) +
                  "\nrefused hosts: " + json.dumps(sorted(set(self.outside.strangers))) + "\n")
        self.outside.close()
