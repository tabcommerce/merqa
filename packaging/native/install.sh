#!/bin/sh
set -eu
umask 077
export PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
base=${MERQA_DOWNLOAD_BASE:-https://downloads.merqa.app}
command -v python3 >/dev/null || { echo "Install Python 3 first" >&2; exit 1; }
# The temporary server must be executable even on hosts with noexec /tmp.
if [ "$(id -u)" = 0 ] && [ -d /opt ] && [ "${1:-}" != --stage ]; then
  tmp=$(mktemp -d /opt/.merqa-install.XXXXXXXX)
else
  tmp=$(mktemp -d)
fi
trap 'rm -rf "$tmp"' EXIT
(
cd "$tmp"
python3 -I - "$base" <<'PYTHON'
import sys
from urllib.parse import urlsplit
url = urlsplit(sys.argv[1])
local = url.scheme == "http" and url.hostname in ("127.0.0.1", "localhost") and url.port
if (not (local or url.scheme == "https") or not url.hostname or url.username is not None
        or url.query or url.fragment or any(c.isspace() for c in sys.argv[1])):
    sys.exit("Use HTTPS or a loopback test mirror")
PYTHON
fetch() {
  code=$(curl -q --proto '=https,http' --globoff -sS -w '%{http_code}' "$base/$1" -o "$1")
  if [ "$code" != 200 ]; then
    echo "Download failed for $1 (HTTP $code)" >&2
    exit 1
  fi
}
case "$(uname -s)-$(uname -m)" in
  Linux-x86_64) target=linux-amd64 ;;
  Linux-aarch64) target=linux-arm64 ;;
  Darwin-arm64) target=darwin-arm64 ;;
  *) echo "Unsupported platform" >&2; exit 1 ;;
esac
fetch latest
version=${MERQA_VERSION:-$(cat latest)}
case "$version" in ''|*[!a-zA-Z0-9._-]*) exit 1;; esac
file=merqa-$version-$target.tar.xz
fetch "$file.sha256"
fetch "$file"
python3 -I - "$file" <<'PY'
import hashlib, pathlib, sys
p = pathlib.Path(sys.argv[1])
if hashlib.sha256(p.read_bytes()).hexdigest() != pathlib.Path(p.name+'.sha256').read_text().split()[0]:
    sys.exit('Release checksum mismatch')
import tarfile
with tarfile.open(p) as archive:
    archive.extractall("release", **({"filter":"data"} if hasattr(tarfile,"data_filter") else {}))
PY
)
if [ "${1:-}" = --stage ]; then mv "$tmp/release" "$2"; exit; fi
python3 -I "$tmp/release/merqa" install "$@"
