#!/bin/bash
# Live check: start the real app, press the menu bar "Quit" item after 6 s,
# and require the process to be gone 4 s later (menu bar icon removed).
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(mktemp -d)
go build -o "$out/sourdine-quit-test" ./cmd/sourdine 2>/dev/null
# SOURDINE_TEST_NO_MEETINGS: never record into the owner's meetings folder
# (vocabulary and config also go to a throw-away folder).
SOURDINE_TEST_NO_MEETINGS=1 SOURDINE_LOG_STDERR=1 SOURDINE_TEST_QUIT_AFTER=6s "$out/sourdine-quit-test" >"$out/log" 2>&1 &
pid=$!
sleep 10
if kill -0 "$pid" 2>/dev/null; then
    kill -9 "$pid"
    echo "FAIL: app still running 4 s after Quit"; cat "$out/log"; exit 1
fi
grep -q "forcing exit" "$out/log" && { echo "FAIL: clean quit hung, watchdog forced exit"; exit 1; }
grep -q '^sourdine: .* quit$' "$out/log" || { echo "FAIL: Quit item did nothing"; cat "$out/log"; exit 1; }
echo "PASS: Quit closes the app cleanly"
rm -rf "$out"
