"""Sign a short-lived release index offline. Never put the key in the download directory."""

import argparse
import json
import re
import runpy
import subprocess
import time
from pathlib import Path

helpers = runpy.run_path(
    str(Path(__file__).resolve().parents[1] / "compose/updates.py")
)
parser = argparse.ArgumentParser()
parser.add_argument("directory", type=Path)
parser.add_argument("version")
parser.add_argument("--key", type=Path, required=True)
parser.add_argument("--notes", type=Path, required=True)
parser.add_argument("--minimum", default="0.0.0")
parser.add_argument("--security", action="store_true")
parser.add_argument(
    "--image-digest", help="Published multi-platform image index sha256:..."
)
parser.add_argument("--days", type=int, default=30)
args = parser.parse_args()
out = args.directory.resolve()
key = args.key.resolve(strict=True)
if out in key.parents or not 1 <= args.days <= 92:
    parser.error("Use an offline key and a 1 to 92 day lifetime")
helpers["version"](args.version)
helpers["version"](args.minimum)
notes = args.notes.read_text(encoding="utf-8")
if len(notes) > 6000:
    parser.error("Release notes are too long")
targets = {}
for arch in ("linux-arm64", "linux-amd64"):
    file = out / f"merqa-{args.version}-{arch}.tar.xz"
    if file.exists():
        targets[arch] = helpers["sha256"](file)
if args.image_digest:
    if not re.fullmatch("sha256:[a-f0-9]{64}", args.image_digest):
        parser.error("Expected an immutable image digest")
    targets["compose"] = args.image_digest[7:]
if not targets:
    parser.error("No matching release artifacts")
manifest = {
    "version": args.version,
    "minimum": args.minimum,
    "security": args.security,
    "notes": notes,
    "expires": int(time.time() + args.days * 86400),
    "targets": targets,
}
raw = json.dumps(manifest, ensure_ascii=False).encode()
sig = subprocess.check_output(["openssl", "dgst", "-sha256", "-sign", key], input=raw)
helpers["atomic"](out / "updates.json.sig", sig, 0o644)
helpers["atomic"](out / "updates.json", raw, 0o644)
