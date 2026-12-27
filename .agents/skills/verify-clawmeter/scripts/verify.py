#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["jsonschema", "jeepney", "websockets"]
# ///
"""Use the built Clawmeter the way a person does, on an invented computer.

Each journey runs in a closed space of its own: no network, an empty home folder, the
real one out of sight. Every claim is reported, also after a failure.
PASS: the claim held. FAIL: it did not. BLOCKED: it could not be judged. Exit 0, 1 or 2.
"""
import argparse
import concurrent.futures
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import time
import traceback

SCRIPTS = pathlib.Path(__file__).resolve().parent
ROOT = SCRIPTS.parents[3]
sys.path.insert(0, str(SCRIPTS))
sys.dont_write_bytecode = True
os.umask(0o022)

LIMIT = 120  # seconds for one journey
OLDER = "v0.65.2"  # the version from which a person updates in `after-an-update`


class Blocked(Exception):
    pass


class Journey:
    """What one journey gets: invented computers, and a place to report its claims."""

    def __init__(self, name, claims, evidence, folder):
        self.name, self.claims, self.evidence, self.folder = name, claims, evidence, folder
        self.said, self.computers, self.closers = set(), [], []

    def computer(self):
        from computer import Computer
        number = len(self.computers) + 1
        place = self.folder / str(number)
        place.mkdir()
        computer = Computer(place, self.evidence / f"computer-{number}")
        self.computers.append(computer)
        return computer

    def desktop(self, computer):
        from desktop import Desktop
        desktop = Desktop(computer)
        self.closers.append(desktop.close)
        return desktop

    def check(self, claim, ok, expected="", saw=""):
        if claim not in self.claims:
            raise KeyError(f"the claim {claim} is not declared for {self.name}")
        self.said.add(claim)
        short = lambda value: re.sub(r"\s+", " ", str(value))[:300]
        print(f"PASS {self.name}/{claim}" if ok else
              f"FAIL {self.name}/{claim}: expected {short(expected)}; saw {short(saw)}", flush=True)

    def has(self, claim, text, *pieces, lacks=()):
        """The claim holds when the text has every piece and none of `lacks`."""
        absent = [p for p in pieces if p not in text]
        extra = [p for p in lacks if p in text]
        wanted = " and ".join([repr(p) for p in absent] + [f"no {p!r}" for p in extra])
        self.check(claim, not absent and not extra, wanted, text)

    def close(self):
        for close in reversed(self.closers):
            close()
        for computer in self.computers:
            computer.close()


def inside(name, evidence):
    """Runs in the closed space."""
    import services  # noqa: F401 (registers its journeys)
    from journeys import JOURNEYS
    run, claims, _ = JOURNEYS[name]
    with tempfile.TemporaryDirectory(prefix="verify-") as folder:
        journey = Journey(name, claims, evidence, pathlib.Path(folder))
        try:
            run(journey)
            strangers = sorted({s for c in journey.computers for s in c.outside.strangers})
            journey.check("asks-no-one-else", not strangers, "no request to a host without a stand-in", strangers)
        except Blocked as reason:
            print(f"BLOCKED {name}: {reason}", flush=True)
        except Exception as error:
            traceback.print_exc()
            print(f"FAIL {name}: stopped early: {' '.join(str(error).split())[:300]}", flush=True)
        finally:
            journey.close()
        tokens = {a.token for c in journey.computers for a in c.outside.claude + c.outside.codex}
        leaks = [str(path.relative_to(evidence)) for path in evidence.rglob("*") if path.is_file()
                 and any(token in path.read_text(errors="replace") for token in tokens)]
        if journey.computers:
            journey.check("prints-no-login", not leaks, "no login token in any output", leaks)


def older_version(evidence):
    """Build the older version from this repository's history, once per evidence folder. None when that is not possible."""
    folder = evidence / f"older-{OLDER}"
    if not (folder / "clawmeter").exists() and shutil.which("go"):
        # Under its own name only when it is finished: a build that was stopped halfway is never used.
        building = pathlib.Path(tempfile.mkdtemp(prefix=f"building-{OLDER}-", dir=evidence))
        source = subprocess.run(["git", "archive", OLDER], cwd=ROOT, capture_output=True)
        if source.returncode == 0:
            subprocess.run(["tar", "-x", "-C", str(building)], input=source.stdout, check=True)
            subprocess.run(["go", "build", "-tags", "tray", "-ldflags", f"-X main.Version={OLDER}", "-o", "clawmeter",
                            "./cmd/clawmeter"], cwd=building, capture_output=True)
        if (building / "clawmeter").exists() and not folder.exists():
            building.rename(folder)
    return folder / "clawmeter" if (folder / "clawmeter").exists() else None


def space(evidence, older=None):
    """bubblewrap arguments: this computer read-only, no network, no home, no session bus."""
    home = pathlib.Path.home()
    packages = [p for p in sys.path if "site-packages" in p]
    seen = {ROOT, pathlib.Path(sys.base_prefix), pathlib.Path(sys.base_prefix).resolve(), *map(pathlib.Path, packages)}
    from browser import chromium
    if chromium():
        seen.add(pathlib.Path(chromium()).resolve().parent)
    hidden = ["--tmpfs", "/tmp", "--tmpfs", "/run", "--tmpfs", str(home)]
    shown = [word for path in sorted(seen) for word in ("--ro-bind-try", str(path), str(path))]
    return ["bwrap", "--die-with-parent", "--unshare-net", "--unshare-pid", "--ro-bind", "/", "/", "--dev", "/dev",
            "--proc", "/proc", *hidden, *shown, "--bind", str(evidence), str(evidence), "--chdir", "/tmp", "--clearenv",
            "--setenv", "PATH", "/usr/bin:/bin", "--setenv", "HOME", str(home), "--setenv", "LANG", "C.UTF-8",
            "--setenv", "PYTHONPATH", ":".join(packages),
            *(["--ro-bind", str(older.parent), str(older.parent), "--setenv", "VERIFY_OLDER", str(older)] if older else []),
            *(["--setenv", "VERIFY_CHROMIUM", chromium()] if chromium() else [])]


def outside(name, evidence):
    """Start one journey in its space; give back its lines, completed for claims that it never reached."""
    import services  # noqa: F401 (registers its journeys)
    from journeys import JOURNEYS
    _, claims, needs = JOURNEYS[name]
    older = older_version(evidence) if "older" in needs else None
    missing = [n for n in ("bwrap", "openssl", *needs) if not (n == "older" and older) and not (n == "chromium" and find_chromium()) and not shutil.which(n)]
    if sys.platform != "linux":
        missing = ["Linux"]
    lines, reason = [], f"needs {', '.join(missing)}".replace("older", f"go and the tag {OLDER}") if missing else ""
    if not missing:
        folder = pathlib.Path(tempfile.mkdtemp(prefix=name + "-", dir=evidence))
        lines.append(f"EVIDENCE {name} {folder}")
        command = [*space(folder, older), os.path.realpath(sys.executable), "-B", str(SCRIPTS / "verify.py"), name, "--inside",
                   "--evidence-dir", str(folder)]
        with open(folder / "journey.txt", "w+") as log:
            try:
                subprocess.run(command, stdout=log, stderr=subprocess.STDOUT, timeout=LIMIT)
            except subprocess.TimeoutExpired:
                lines.append(f"FAIL {name}: stopped after {LIMIT} seconds")
            log.seek(0)
            output = log.read()
        lines += re.findall(r"^(?:PASS|FAIL|BLOCKED) .*$", output, re.M)
        if len(lines) == 1:
            reason = f"the closed space did not start: {' '.join(output.split())[-200:]}"
    said = {re.split(r"[ :]", line)[1] for line in lines}
    if reason:
        lines.append(f"BLOCKED {name}: {reason}")
    word = "BLOCKED" if reason or any(line.startswith("BLOCKED") for line in lines) else "FAIL"
    lines += [f"{word} {name}/{claim}: not reached" for claim in claims if f"{name}/{claim}" not in said]
    return lines


def find_chromium():
    from browser import chromium
    return chromium()


def loopback(name, evidence):
    if sys.platform != "linux" or not shutil.which("bwrap"):
        return [f"BLOCKED {name}: needs {'bwrap' if sys.platform == 'linux' else 'Linux'}"]
    try:
        done = subprocess.run([*space(evidence), os.path.realpath(sys.executable), "-B", str(SCRIPTS / "loopback.py"), name,
                               "--evidence-dir", str(evidence)], capture_output=True, text=True, timeout=LIMIT)
    except subprocess.TimeoutExpired:
        return [f"FAIL {name}: stopped after {LIMIT} seconds"]
    return [line for line in done.stdout.splitlines() if line] or [f"BLOCKED {name}: the closed space did not start: {done.stderr[-300:]}"]


def main():
    import services  # noqa: F401 (registers its journeys)
    from journeys import JOURNEYS
    from loopback import JOURNEYS as LOOPBACK
    old = {f"opencode-{name}": name for name in LOOPBACK}
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("journey", nargs="+", choices=["all", *JOURNEYS, *old])
    parser.add_argument("--evidence-dir", type=pathlib.Path, required=True)
    parser.add_argument("--inside", action="store_true", help=argparse.SUPPRESS)
    args = parser.parse_args()
    evidence = args.evidence_dir.resolve()
    if args.inside:
        inside(args.journey[0], evidence)
        return 0
    if evidence == pathlib.Path.home() or evidence in pathlib.Path.home().parents:
        print("BLOCKED the evidence folder is the one place that a journey can write to: choose a folder of its own")
        return 2
    if not (ROOT / "clawmeter").is_file():
        print("BLOCKED build this checkout first: make build-tray (Linux) or make build")
        return 2
    built = (ROOT / "clawmeter").stat().st_mtime
    newer = [path for top in ("cmd", "internal", "extension", "go.mod") for path in [ROOT / top, *(ROOT / top).rglob("*")]
             if path.is_file() and not path.name.endswith(("_test.go", ".test.js")) and path.stat().st_mtime > built]
    if newer:
        print(f"BLOCKED ./clawmeter is older than {newer[0].relative_to(ROOT)}: build again, or the old program is what gets tested")
        return 2
    evidence.mkdir(parents=True, exist_ok=True)
    names = [*JOURNEYS, *old] if "all" in args.journey else args.journey
    started, counts = time.time(), {"PASS": 0, "FAIL": 0, "BLOCKED": 0}
    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        for lines in pool.map(lambda n: loopback(old[n], evidence) if n in old else outside(n, evidence), names):
            print("\n".join(lines), flush=True)
            for line in lines:
                if line.split()[0] in counts:
                    counts[line.split()[0]] += 1
    print(f"{counts['PASS']} passed, {counts['FAIL']} failed, {counts['BLOCKED']} blocked "
          f"in {time.time() - started:.0f} seconds; evidence in {evidence}")
    return 1 if counts["FAIL"] else 2 if counts["BLOCKED"] else 0


if __name__ == "__main__":
    raise SystemExit(main())
