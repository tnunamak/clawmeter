"""A Chromium without a window that has Clawmeter's extension loaded.

The extension is the copy that `clawmeter setup --browser-extension` installed. Its
pages, worker and requests are real; claude.ai and the Console are the stand-ins.
"""
import itertools
import json
import os
import pathlib
import shutil
import subprocess
import urllib.request

from websockets.sync.client import connect

from desktop import wait_for

EXTENSION = "hfpaojbfhfofabcaappnobhbfddeckjm"  # follows from the key in the manifest


def chromium():
    """Chrome itself no longer loads an unpacked extension from its command line; Chromium does."""
    chosen = os.environ.get("VERIFY_CHROMIUM")
    if chosen:
        return chosen
    found = sorted(pathlib.Path.home().glob(".cache/ms-playwright/chromium-*/chrome-linux64/chrome"))
    return str(found[-1]) if found else shutil.which("chromium")


class Page:
    def __init__(self, address):
        self.socket, self.numbers = connect(address, max_size=None, proxy=None), itertools.count(1)

    def call(self, method, **params):
        number = next(self.numbers)
        self.socket.send(json.dumps({"id": number, "method": method, "params": params}))
        while True:
            message = json.loads(self.socket.recv(timeout=20))
            if message.get("id") == number:
                if "error" in message:
                    raise RuntimeError(f"{method}: {message['error']['message']}")
                return message["result"]

    def run(self, script):
        answer = self.call("Runtime.evaluate", expression=script, awaitPromise=True, returnByValue=True, userGesture=True)
        if "exceptionDetails" in answer:
            raise RuntimeError(f"page script failed: {answer['exceptionDetails'].get('exception', {}).get('description')}")
        return answer["result"].get("value")

    def words(self):
        return self.run("document.body.innerText")

    def click(self, words):
        if not self.run("(w => { const b = [...document.querySelectorAll('button,a')].find(e => e.innerText.startsWith(w));"
                        " if (b) b.click(); return !!b })(" + json.dumps(words) + ")"):
            raise RuntimeError(f"the page has no button {words!r}:\n{self.words()}")


class Browser:
    def __init__(self, computer, program):
        self.computer = computer
        self.folder = computer.home / "browser"
        extension = computer.home / ".local/share/clawmeter/extension"
        self.log = open(computer.evidence / "browser-output.txt", "ab")
        port = self.folder / "DevToolsActivePort"
        port.unlink(missing_ok=True)  # an earlier start leaves it behind
        self.process = subprocess.Popen(
            [program, "--headless=new", "--no-sandbox", "--no-first-run", "--disable-gpu", "--disable-dev-shm-usage",
             "--disable-background-networking", "--disable-component-update", "--disable-sync",
             f"--user-data-dir={self.folder}", f"--load-extension={extension}",
             f"--disable-extensions-except={extension}", "--remote-debugging-port=0",
             f"--proxy-server={computer.outside.url}", "--ignore-certificate-errors", "about:blank"],
            env=computer.env, stdout=self.log, stderr=self.log)
        wait_for(lambda: port.exists() and port.read_text().strip(), 20, "the browser did not start")
        self.base = f"http://127.0.0.1:{port.read_text().split()[0]}"

    def http(self, path, method="GET"):
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        with opener.open(urllib.request.Request(self.base + path, method=method), timeout=10) as answer:
            return json.load(answer)

    def open(self, url):
        page = Page(self.http("/json/new?" + url, "PUT")["webSocketDebuggerUrl"])
        wait_for(lambda: page.run("location.href !== 'about:blank' && document.readyState") == "complete", 15, f"{url} did not load")
        return page

    def popup(self):
        """The page that opens under the toolbar button, here in a tab."""
        return self.open(f"chrome-extension://{EXTENSION}/popup.html")

    def close(self):
        self.process.terminate()
        try:
            self.process.wait(5)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait()
        self.log.close()
