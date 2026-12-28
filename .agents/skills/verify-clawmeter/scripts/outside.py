"""Stand-ins for every service that Clawmeter asks. Nothing here leaves the computer.

The program finds its services through a local HTTPS proxy and a certificate that
lives as long as one run. A request for any host without a stand-in is refused and
remembered in `strangers`, so a run can say that nothing else was asked.
The shapes are those of the real services; every value is invented.
"""
import datetime
import http.server
import json
import pathlib
import ssl
import subprocess
import threading
import time
import urllib.parse

HOSTS = ("api.anthropic.com", "chatgpt.com", "status.anthropic.com", "status.openai.com",
         "api.github.com", "github.com", "claude.ai", "platform.claude.com", "codex-resets.com",
         "openrouter.ai", "status.openrouter.ai", "www.githubstatus.com", "api.deepseek.com", "api.z.ai", "api.kimi.com", "api.synthetic.new", "cloudcode-pa.googleapis.com",
         "platform.openai.com", "api.openai.com")


def iso(stamp):
    return datetime.datetime.fromtimestamp(stamp, datetime.timezone.utc).isoformat().replace("+00:00", "Z")


class ClaudeAccount:
    """One invented Claude login. Change its numbers and the next request sees them."""

    def __init__(self, word, session=40.0, week=30.0, session_left=9000, week_left=302400):
        self.token = f"invented-claude-token-{word}"
        self.organization = f"00000000-0000-4000-8000-{sum(map(ord, word)):012d}"
        self.email = f"{word}@example.invalid"
        self.name = f"{word.capitalize()} Example"
        self.session, self.week = session, week
        self.session_reset = time.time() + session_left
        self.week_reset = time.time() + week_left
        self.model_week = None
        self.extra = None
        self.answer = 200
        self.retry_after = None
        self.resets_left = 0
        self.fable_resets_left = 0
        self.api_credit = None     # cents left in the Console, or None without a Console organization
        self.api_spent = 0         # cents spent this month

    def usage(self):
        def window(used, reset):
            return {"utilization": used, "resets_at": iso(reset)}
        return {"five_hour": window(self.session, self.session_reset),
                "seven_day": window(self.week, self.week_reset),
                "seven_day_oauth_apps": None,
                "seven_day_opus": None,
                "seven_day_sonnet": None if self.model_week is None else window(self.model_week, self.week_reset),
                "extra_usage": self.extra, "maple_sundial": None}


class CodexAccount:
    def __init__(self, word, session=20.0, week=60.0, session_left=9000, week_left=302400):
        self.token = f"invented-codex-token-{word}"
        self.account = f"invented-workspace-{word}"
        self.email = f"{word}@example.invalid"
        self.session, self.week = session, week
        self.session_reset = time.time() + session_left
        self.week_reset = time.time() + week_left
        self.answer = 200
        self.reset_credits = 0
        self.api_organizations = {}   # organization -> (name, linked): OpenAI API organizations of this ChatGPT account
        self.api_balance = {}          # organization -> (dollars granted, dollars used)
        self.money_answer = (200, {})  # status and headers of the questions about API credits

    def usage(self):
        def window(used, seconds, reset):
            return {"used_percent": used, "limit_window_seconds": seconds, "reset_at": int(reset)}
        return {"plan_type": "pro", "rate_limit": {
            "allowed": True, "limit_reached": self.session >= 100 or self.week >= 100,
            "primary_window": window(self.session, 18000, self.session_reset),
            "secondary_window": window(self.week, 604800, self.week_reset)},
            "additional_rate_limits": []}


class Outside:
    def __init__(self, folder):
        self.folder = pathlib.Path(folder)
        self.claude, self.codex = [], []
        self.requests, self.strangers = [], []
        self.trouble = {}          # status page component -> status
        self.extra = {}            # (host, path) -> (status, body, headers) of a service without its own rules
        self.release = None        # {"tag": …, "files": {name: bytes}}
        self.announced = None      # when a public reset of Codex is announced for
        self.browser_login = None  # the ClaudeAccounts signed in to the browser
        self.openai_login = None   # the CodexAccount signed in to OpenAI's billing page in the browser
        self.certificate = self.folder / "stand-in.pem"
        key = self.folder / "stand-in.key"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
                        "-nodes", "-days", "2", "-subj", "/CN=stand-in.invalid", "-keyout", str(key),
                        "-out", str(self.certificate), "-addext",
                        "subjectAltName=" + ",".join("DNS:" + h for h in HOSTS)],
                       check=True, capture_output=True)
        self.tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        self.tls.load_cert_chain(self.certificate, key)
        outside = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"
            host = None

            def do_CONNECT(self):
                host = self.path.rsplit(":", 1)[0]
                if host not in HOSTS:
                    # A browser asks its own maker for things; that is not Clawmeter.
                    if "Chrome/" not in (self.headers.get("User-Agent") or ""):
                        outside.strangers.append(host)
                    self.send_error(502)
                    return
                self.send_response(200)
                self.end_headers()
                self.wfile.flush()
                try:
                    self.connection = outside.tls.wrap_socket(self.connection, server_side=True)
                except (OSError, ssl.SSLError):
                    self.close_connection = True
                    return
                self.rfile = self.connection.makefile("rb", -1)
                self.wfile = self.connection.makefile("wb", 0)
                self.host = host
                self.close_connection = False

            def answer(self):
                if self.host is None:
                    if "Chrome/" not in (self.headers.get("User-Agent") or ""):
                        outside.strangers.append(self.path)
                    self.send_error(502)
                    return
                length = int(self.headers.get("Content-Length") or 0)
                if length:
                    self.rfile.read(length)
                path = urllib.parse.urlsplit(self.path).path
                outside.requests.append((time.time(), self.command, self.host, path))
                status, body, headers = outside.reply(self.command, self.host, path, self.headers)
                if isinstance(body, (dict, list)):
                    body, headers = json.dumps(body).encode(), {"Content-Type": "application/json", **headers}
                self.send_response(status)
                for name, value in headers.items():
                    self.send_header(name, value)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                if self.command != "HEAD":
                    self.wfile.write(body)

            do_GET = do_HEAD = do_POST = do_PUT = do_PATCH = do_DELETE = do_OPTIONS = answer

            def log_message(self, *_):
                pass

            def handle(self):
                try:
                    super().handle()
                except (OSError, ValueError):
                    pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.url = f"http://127.0.0.1:{self.server.server_port}"

    def asked(self, host, path=None):
        return sum(1 for r in self.requests if r[2] == host and path in (None, r[3]))

    def reply(self, method, host, path, headers):
        bearer = (headers.get("Authorization") or "").removeprefix("Bearer ")
        missing = (404, {"error": "not here"}, {})
        if (host, path) in self.extra:
            return self.extra[host, path]
        if host == "api.anthropic.com":
            account = next((a for a in self.claude if a.token == bearer), None)
            if account is None:
                return 401, {"type": "error", "error": {"type": "authentication_error"}}, {}
            if path == "/api/oauth/usage":
                if account.answer != 200:
                    extra = {"Retry-After": str(account.retry_after)} if account.retry_after else {}
                    return account.answer, {"type": "error", "error": {"type": "api_error"}}, extra
                return 200, account.usage(), {}
            if path == "/api/oauth/profile":
                return 200, {"account": {"email": account.email},
                             "organization": {"uuid": account.organization}}, {}
        if self.openai_login and headers.get("Origin") == "https://platform.openai.com":
            return self.for_billing_page(method, host, path, headers)
        if host == "platform.openai.com":
            return self.billing_page() if self.openai_login else self.page("Sign in")
        if host == "chatgpt.com":
            account = next((a for a in self.codex if a.token == bearer), None)
            if account is None:
                return 401, {"detail": "unauthorized"}, {}
            if path == "/backend-api/wham/usage":
                return account.answer, account.usage() if account.answer == 200 else {"detail": "error"}, {}
            if path.startswith("/backend-api/product-account-links"):
                status, headers = account.money_answer
                return (status, {"detail": "error"}, headers) if status != 200 else self.product_links(account, path)
            if path == "/backend-api/wham/rate-limit-reset-credits":
                return 200, {"available_count": account.reset_credits, "credits": [
                    {"status": "available", "created_at": iso(int(time.time()) - 86400),
                     "expires_at": iso(int(time.time() // 86400 + 20 + n) * 86400)} for n in range(account.reset_credits)]}, {}
        if path == "/api/v2/status.json":
            return 200, {"status": {"indicator": "none", "description": "All Systems Operational"}}, {}
        if host.startswith("status.") and path == "/api/v2/components.json":
            names = {"status.anthropic.com": ("Claude API (api.anthropic.com)", "Claude Code"),
                     "status.openai.com": ("Codex API", "CLI")}[host]
            return 200, {"page": {"updated_at": iso(time.time())}, "components": [
                {"name": n, "status": self.trouble.get(n, "operational"), "updated_at": iso(time.time())}
                for n in names]}, {}
        if host == "api.github.com" and path.endswith("/releases/latest"):
            if self.release is None:
                return missing
            return 200, {"tag_name": self.release["tag"],
                         "assets": [{"name": n} for n in self.release["files"]]}, {}
        if host == "github.com" and "/releases/download/" in path and self.release:
            data = self.release["files"].get(path.rsplit("/", 1)[1])
            if data is not None and f"/{self.release['tag']}/" in path:
                return 200, data, {"Content-Type": "application/octet-stream"}
        if host == "codex-resets.com":
            return 200, {"data": {"scheduled_reset": self.announced and {
                "id": "invented-reset", "status": "scheduled", "reset_type": "regular",
                "announced_at": iso(time.time() - 3600), "scheduled_for": iso(self.announced),
                "source": {"url": "https://example.invalid/post/1"}}}}, {}
        if host == "claude.ai":
            return self.claude_ai(path)
        if host == "platform.claude.com":
            return self.console(path)
        return missing

    @staticmethod
    def page(title):
        return 200, f"<!doctype html><title>{title}</title><p>{title} stand-in".encode(), {"Content-Type": "text/html"}

    def product_links(self, account, path):
        rest = path.removeprefix("/backend-api/product-account-links")
        if rest == "/discovery":
            return 200, {"destinations": [{"destination_type": "api_org", "destination_account_id": org, "display_name": name}
                                          for org, (name, _) in account.api_organizations.items()]}, {}
        if rest.startswith("/organizations/"):
            linked = account.api_organizations[rest.rsplit("/", 1)[1]][1]
            return 200, {"link": {"source_account_id": account.account} if linked else None, "can_link": not linked}, {}
        return 200, {"eligible": False, "ineligibility_reason": "already_linked", "offer": None, "benefit": {
            "currency": "USD", "cadence": "monthly", "period_credit_amount_usd": "200.00",
            "expires_at": iso(time.time() + 12 * 86400)}}, {}

    def billing_page(self):
        """What OpenAI's billing page asks for by itself; the extension only listens."""
        account = self.openai_login
        links = "https://chatgpt.com/backend-api/product-account-links"
        script = f"""const get = (url, org) => fetch(url, org ? {{headers: {{"OpenAI-Organization": org}}}} : {{}});
            (async () => {{ await get("{links}/discovery?account_id={account.account}&destination_type=api_org");
            await get("{links}/accounts/{account.account}/benefits/chatgpt_api_credits_promo?destination_type=api_org");
            for (const org of {json.dumps(list(account.api_organizations))}) {{ await get("{links}/organizations/" + org);
              await get("https://api.openai.com/v1/dashboard/billing/credit_grants", org); }}
            document.title = "Billing read"; }})()"""
        return 200, f"<!doctype html><title>Billing</title><p>Billing stand-in<script>{script}</script>".encode(), {"Content-Type": "text/html"}

    def for_billing_page(self, method, host, path, headers):
        allow = {"Access-Control-Allow-Origin": "https://platform.openai.com", "Access-Control-Allow-Headers": "OpenAI-Organization"}
        if method == "OPTIONS":
            return 204, b"", allow
        if host == "chatgpt.com":
            status, body, more = self.product_links(self.openai_login, path)
            return status, body, {**more, **allow}
        granted, used = self.openai_login.api_balance.get(headers.get("OpenAI-Organization"), (0, 0))
        now = int(time.time())
        grants = [{"object": "credit_summary", "id": "grant-1", "grant_amount": granted, "used_amount": used, "is_scheduled": False,
                   "is_held_for_prepaid_transition": False, "effective_at": now - 86400, "expires_at": now // 86400 * 86400 + 30 * 86400}] if granted else []
        return 200, {"object": "credit_summary", "total_granted": granted, "total_used": used, "total_available": granted - used,
                     "grants": {"object": "list", "data": grants}}, allow

    def claude_ai(self, path):
        if not path.startswith("/api/"):
            return self.page("Claude")
        if not self.browser_login:
            return 403, {"error": "signed out"}, {}
        if path == "/api/organizations":
            return 200, [{"uuid": a.organization, "name": a.name} for a in self.browser_login], {}
        for a in self.browser_login:
            if path == f"/api/organizations/{a.organization}/usage":
                now = time.time()
                return 200, {**a.usage(), "cedar_ember": {"eligible": True, "grants": [
                    {"type": kind, "resets_left": left, "paused": False,
                     "starts_at": iso(now - 86400), "ends_at": iso(now + days * 86400)}
                    for kind, left, days in (("weekly", a.resets_left, 10), ("full", a.fable_resets_left, 70)) if left]}}, {}
        return 404, {"error": "not here"}, {}

    def console(self, path):
        if not path.startswith("/api/"):
            return self.page("Console")
        owners = [a for a in self.browser_login or [] if a.api_credit is not None]
        if not owners:
            return 401, {"error": "signed out"}, {}
        if path == "/api/organizations":
            return 200, [{"uuid": "api-" + a.organization, "name": a.name + " API", "capabilities": ["api"]}
                         for a in owners], {}
        now = time.time()
        for a in owners:
            for start in ("/api/organizations/", "/api/console/organizations/", "/api/quirky-lollipop/organizations/"):
                if not path.startswith(start + "api-" + a.organization + "/"):
                    continue
                rest = path.removeprefix(start + "api-" + a.organization)
                if rest == "/prepaid/credits" and hasattr(a, "credit_answer"):
                    return 200, a.credit_answer, {}
                if rest == "/prepaid/credits":
                    return 200, {"amount": a.api_credit, "amount_without_scoped_credits": 0, "currency": "USD",
                                 "balance": {"credits": {"exponent": 2}}, "tranches": [], "promo_tranches": [
                                     {"name": "Monthly credit", "granted_amount_minor_units": a.api_credit + a.api_spent,
                                      "remaining_amount_minor_units": a.api_credit, "granted_at": iso(now - 5 * 86400),
                                      "expires_at": iso(now + 20 * 86400)}]}, {}
                if rest == "/current_spend":
                    return 200, {"amount": a.api_spent, "resets_at": iso(now + 5 * 86400)}, {}
                if rest == "/workspaces":
                    return 200, [], {}
                if rest == "/workspaces/default/usage_cost":
                    return 200, {"costs": {iso(now)[:10]: [{"total": a.api_spent}]}}, {}
                if rest == "/link-state":
                    return 200, {"status": "linked", "plan": "max", "monthly_credit_usd_cents": 20000,
                                 "link": {"organization": {"id": a.organization}}}, {}
        return 404, {"error": "not here"}, {}

    def close(self):
        self.server.shutdown()
        self.server.server_close()
