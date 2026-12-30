#!/bin/sh
set -eu
# Exercise a trial whose absolute memory.sock path exceeds Darwin's 104-byte limit.
case "$1" in
  /*) ;;
  *) set -- "$PWD/$1" ;;
esac
trial=$(mktemp -d "$PWD/merqa-trial-$(printf '%090d' 0).XXXXXX")
trap 'rmdir "$trial" 2>/dev/null || true' EXIT
cd "$trial"
sh "$1"
cd merqa
port=$(python3 -c 'import json;print(json.load(open("settings.json"))["port"])')
./merqa status
curl -fsS http://localhost:$port/readyz
curl -fsS "http://localhost:$port/admin/sign-up" -o admin-page.html
grep -q 'src="/admin/assets/' admin-page.html
rm admin-page.html
./merqa stop
test ! -e postgres-data/postmaster.pid
mv data/run data/run.before-restart
./merqa start
test -S data/run/memory.sock
./merqa check-backup --format 3
./merqa backup --leave-stopped --format 3 move
test -s move/move.json
if ./merqa start; then exit 1; fi
./merqa cancel-move --target-never-opened --effects-reconciled
./merqa backup backup
./merqa restore backup
./merqa status
mkdir -m700 corrupt
cp backup/keys.json corrupt/
head -c 100000 backup/store.zip >corrupt/store.zip
if ./merqa restore corrupt; then exit 1; fi
./merqa status
test -z "$(find data -maxdepth 1 -name 'tmp*')"

# Connections left by a trial stopped moments ago do not hold its ports.
./merqa stop
cd ..
merqa/merqa uninstall --purge
sh "$1"
merqa/merqa status
merqa/merqa uninstall --purge

# A program that really holds a port is reported by number.
python3 -c '
import socket, subprocess, sys
with socket.create_server(("127.0.0.1", 8094)):
    r = subprocess.run(["sh", sys.argv[1]], capture_output=True, text=True)
sys.exit(r.returncode == 0 or "Port 8094" not in r.stderr)
' "$1"
test ! -e merqa
