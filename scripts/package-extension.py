#!/usr/bin/env python3
"""Build the Chrome Web Store upload for the Clawmeter extension.

The store rejects a manifest with a "key" field and assigns its own ID, so the
package drops the key that pins the unpacked extension's ID. Tests and docs
stay out of the package.
"""

import json
import os
import sys
import tempfile
import zipfile
from pathlib import Path

root = Path(__file__).resolve().parent.parent / "extension"
root = root.resolve()
manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
manifest.pop("key", None)

# Different manifest sizes may legitimately point to the same icon file.
# background.js registers the OpenAI page scripts and swaps to the "-off" toolbar icons at run time, so the manifest alone does not name them.
# The service worker and the popup page are named by the manifest, so a rename there cannot ship a zip without them.
worker = manifest.get("background", {}).get("service_worker", "background.js")
popup = manifest.get("action", {}).get("default_popup", "popup.html")
files = list(dict.fromkeys([
    worker, "console.js", "openai.js", "openai-observer.js", "openai-relay.js", "resets.js", "account-warnings.js", popup, "popup.js",
    "icons/icon-16-off.png", "icons/icon-32-off.png", *manifest["icons"].values(),
]))
unsafe = [name for name in files if Path(name).is_absolute() or ".." in Path(name).parts]
if unsafe:
    sys.exit(f"manifest names a path outside extension/: {', '.join(unsafe)}")
assets = {name: (root / name).resolve() for name in files}
unsafe = [name for name, path in assets.items() if not path.is_relative_to(root)]
if unsafe:
    sys.exit(f"asset resolves outside extension/: {', '.join(unsafe)}")
missing = [name for name, path in assets.items() if not path.is_file()]
if missing:
    sys.exit(f"missing from extension/: {', '.join(missing)}")

out = Path(sys.argv[1] if len(sys.argv) > 1 else f"clawmeter-extension-{manifest['version']}.zip")
inputs = {(root / 'manifest.json').resolve(), *assets.values()}
if out.resolve() in inputs or (out.exists() and any(os.path.samefile(out, path) for path in inputs)):
    sys.exit('refusing to overwrite an extension input')
# Fixed timestamps keep the archive identical across builds.
stamp = (2026, 1, 1, 0, 0, 0)
def write_entry(archive, name, data):
    entry = zipfile.ZipInfo(name, stamp)
    entry.compress_type = zipfile.ZIP_DEFLATED
    archive.writestr(entry, data)


# Never replace a usable output until the archive has been fully written and closed.
temporary = tempfile.NamedTemporaryFile(dir=out.parent, prefix=f".{out.name}.", suffix=".tmp", delete=False)
staged = Path(temporary.name)
try:
    with temporary, zipfile.ZipFile(temporary, "w") as archive:
        write_entry(archive, "manifest.json", json.dumps(manifest, indent=2) + "\n")
        for name, path in assets.items():
            write_entry(archive, name, path.read_bytes())
    # NamedTemporaryFile creates 0600; the output gets the mode a plain open() would give it.
    umask = os.umask(0)
    os.umask(umask)
    os.chmod(staged, 0o666 & ~umask)
    staged.replace(out)
finally:
    staged.unlink(missing_ok=True)
print(out)
