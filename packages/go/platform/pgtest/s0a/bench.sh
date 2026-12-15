#!/usr/bin/env bash
# S0a: time the whole Go test suite under one pgtest isolation mode.
#
#   bench.sh <label> <mode: shared|test|package> <go test -p> [strategy: file_copy|wal_log]
#
# Run from the repository root with the worktree's test database up
# (pnpm test:db). Writes <out>/<label>.{log,time,mon,stats} where <out> is
# $S0A_OUT or tmp/s0a-bench, and prints one summary line.
set -u
label=$1 mode=$2 p=$3 strategy=${4:-file_copy}
case "$mode" in shared|test|package) ;; *) echo "invalid isolation mode" >&2; exit 2 ;; esac
case "$strategy" in file_copy|wal_log) ;; *) echo "invalid clone strategy" >&2; exit 2 ;; esac
out=$(realpath -m "${S0A_OUT:-tmp/s0a-bench}")
mkdir -p "$out"
rm -f "$out/$label".stats.*
export GOFLAGS=-trimpath PROJECTW_TEST_DSN
# Start each measurement from a new worktree test server.
go run ./services/db-migrator/cmd/testdb down > /dev/null 2>&1
go run ./services/db-migrator/cmd/testdb up > /dev/null 2>&1 || { echo "testdb up failed"; exit 1; }
# Build and test scratch space off /tmp: its tmpfs quota is shared by every worktree on the machine.
if [ -n "${S0A_TMP:-}" ]; then
  mkdir -p "$S0A_TMP"
  export GOTMPDIR=$S0A_TMP TMPDIR=$S0A_TMP
fi
PROJECTW_TEST_DSN=$(cat tmp/pgtest/dsn)
data=tmp/pgtest/data
[ -e tmp/pgtest/tmpfs ] && data=$(readlink -f tmp/pgtest/tmpfs)/data
unset PGTEST_ISOLATION PGTEST_CLONE_STRATEGY PGTEST_CLONE_STATS
if [ "$mode" != shared ]; then
  export PGTEST_ISOLATION=$mode PGTEST_CLONE_STRATEGY=$strategy PGTEST_CLONE_STATS=$out/$label.stats
fi
# Build the template outside the timed interval.
PGTEST_REBUILD_TEMPLATE=1 go test -count=1 -run 'TestTemplateClonesAreIsolatedAndReclaimed' ./packages/go/platform/pgtest > "$out/$label.template" 2>&1 || { cat "$out/$label.template"; exit 1; }
packages=$(sed -n 's/^\s\+\(\.\/\S\+\)$/\1\/.../p' go.work)

# Peak size of the server's data directory and of its database count, every half second.
( while :; do
    echo "$(date +%s.%N) $(du -sm "$data/base" 2>/dev/null | cut -f1) $(du -sm "$data/pg_wal" 2>/dev/null | cut -f1) $(ls "$data/base" 2>/dev/null | wc -l) $(cut -d' ' -f1 /proc/loadavg)"
    sleep 0.5
  done ) > "$out/$label.mon" &
monitor=$!
# shellcheck disable=SC2086
/usr/bin/time -f '%e wall_s %U user_s %S sys_s' -o "$out/$label.time" go test -count=1 -p "$p" $packages > "$out/$label.log" 2>&1
status=$?
kill $monitor 2>/dev/null
cat "$out/$label".stats.* > "$out/$label.stats" 2>/dev/null; rm -f "$out/$label".stats.*
echo "$label mode=$mode p=$p strategy=$strategy exit=$status $(cat "$out/$label.time" | tail -1)" \
  "ok=$(grep -c '^ok ' "$out/$label.log") fail=$(grep -c '^FAIL\s' "$out/$label.log")" \
  "failed_tests=$(grep -c '^--- FAIL' "$out/$label.log")" \
  "peak_base_mb=$(sort -k2 -n "$out/$label.mon" | tail -1 | cut -d' ' -f2)" \
  "peak_wal_mb=$(sort -k3 -n "$out/$label.mon" | tail -1 | cut -d' ' -f3)" \
  "peak_dbs=$(sort -k4 -n "$out/$label.mon" | tail -1 | cut -d' ' -f4)" \
  "clones=$(awk '{for(i=1;i<=NF;i++) if ($i ~ /^clones=/) {split($i,a,"="); s+=a[2]}} END {print s+0}' "$out/$label.stats" 2>/dev/null)" \
  "clone_s=$(awk '{for(i=1;i<=NF;i++) if ($i ~ /^clone_ms=/) {split($i,a,"="); s+=a[2]}} END {print s/1000}' "$out/$label.stats" 2>/dev/null)" \
  "drop_s=$(awk '{for(i=1;i<=NF;i++) if ($i ~ /^drop_ms=/) {split($i,a,"="); s+=a[2]}} END {print s/1000}' "$out/$label.stats" 2>/dev/null)" | tee -a "$out/summary.txt"
exit "$status"
