#!/bin/sh
# On an isolated systemd test machine with a local release mirror.
set -eu
merqa status | grep -q ready
merqa stop
test "$(systemctl show merqa -p ActiveState -p Result | sort | xargs)" = 'ActiveState=inactive Result=success'
! merqa status
merqa start
merqa check-backup
merqa backup --leave-stopped /root/final-move
test -s /root/final-move/move.json
test ! -e /opt/merqa/runtime.env
if merqa start; then exit 1; fi
if systemctl start merqa; then exit 1; fi
if merqa update-tick; then exit 1; fi
merqa cancel-move --target-never-opened --effects-reconciled
merqa status | grep -q ready
merqa backup /root/before
test -s /root/before/store.zip
merqa upgrade v2
grep -qx v2 /opt/merqa/current/VERSION
# The fixture must fail in migration or maintenance export, before startup.
if merqa upgrade broken-maintenance; then exit 1; fi
grep -qx v2 /opt/merqa/current/VERSION
merqa status | grep -q ready
merqa logs >/dev/null

# Restore removes its private copy of the archive whether or not it succeeds.
merqa restore /root/before
merqa status | grep -q ready
test -z "$(find /opt/merqa /var/lib/merqa -maxdepth 1 -name 'tmp*')"
mkdir -m700 /root/corrupt
cp /root/before/keys.json /root/corrupt/
head -c 100000 /root/before/store.zip >/root/corrupt/store.zip
if merqa restore /root/corrupt; then exit 1; fi
merqa status | grep -q ready
test -z "$(find /opt/merqa /var/lib/merqa -maxdepth 1 -name 'tmp*')"
