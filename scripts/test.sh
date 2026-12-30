#!/bin/bash
# Run go vet and every Go test, in about two minutes on a machine with many cores:
#
#   scripts/test.sh
#
# Many tests of internal/calico set variables of the whole process, so those run
# one after another; 8 processes at once share them out. A failure prints what
# the failed tests said and keeps the full logs.
set -uo pipefail
cd "$(dirname "$0")/.." || exit
out=$(mktemp -d "${TMPDIR:-/tmp}/calico-test-XXXXXX") || exit
junk=$out # what goes at the end: all of it, unless tests failed
# In a go-build directory, as go test has it: only from there does the test
# binary pass itself on under the name calico (stableBin), which tests check.
bin=$out/go-build/calico.test
# Stopped early, it stops each job with all it started, and lets go clean up.
exec </dev/null
set -m
trap 'for p in $(jobs -pr); do kill -INT -- "-$p"; done 2>/dev/null; wait; rm -rf "$junk"' EXIT

go vet ./... >"$out/vet.log" 2>&1 &
pids=($!)
go test -count=1 $(go list ./... | grep -v '/internal/calico$') >"$out/others.log" 2>&1 &
pids+=($!)
go test -c -o "$bin" ./internal/calico || exit
cd internal/calico || exit
"$bin" -test.list . | grep -E '^(Test|Fuzz|Example)' >"$out/listed" || exit
for i in 0 1 2 3 4 5 6 7; do
  names=$(awk -v i=$i 'NR % 8 == i' "$out/listed" | paste -sd '|' -)
  "$bin" -test.v -test.timeout 10m -test.run "^($names)\$" >"$out/shard$i.log" 2>&1 &
  pids+=($!)
done
failed=0
for pid in "${pids[@]}"; do wait "$pid" || failed=1; done

cat "$out/vet.log"
grep -vE '^ok|\[no test files\]$' "$out/others.log"
# What a test says is indented and follows a line with its name.
awk 'FNR == 1 { rest = 0 }
  /^=== / { test = $3; next }
  /^ *--- FAIL: / { printf "%s\n%s", $0, said[$3]; next }
  /^(panic|fatal error): / { rest = 40 }
  rest > 0 { print; rest--; next }
  /^ / && !/^ *--- / { said[test] = said[test] $0 "\n" }' "$out"/shard?.log
# A paused test has started too, so only a result counts.
comm -23 <(sort "$out/listed") <(grep -aohE -- '--- (PASS|FAIL|SKIP): [^/ ]+ \(' "$out"/shard?.log | awk '{ print $3 }' | sort -u) >"$out/unfinished"
if [ -s "$out/unfinished" ]; then
  failed=1
  echo "$(grep -c . "$out/unfinished") tests gave no result, see $out/unfinished"
fi
if [ $failed != 0 ]; then
  junk=$out/go-build
  echo "FAILED in ${SECONDS}s, logs in $out"
  exit 1
fi
echo "ok: go vet and every test, $(grep -c . "$out/listed") of them in internal/calico, in ${SECONDS}s"
