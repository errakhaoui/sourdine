#!/bin/bash
# Live end-to-end check of the Bluetooth crackling fix (docs/audio.md,
# "Clock drift"): a Bluetooth headset mic (20 ms bursts, its own clock)
# drives the engine, the "Sourdine" mic is read back like a meeting app.
# Skips when no Bluetooth mic is connected. Then the same with the Mac's
# built-in mic (bit-exact).
#
# Before each run: waits while an app uses the "Sourdine" mic (the owner is
# in a call), re-checking every 2 minutes. Each run stops the installed app
# (pkill -x Sourdine) and always restarts it afterwards.
#
#   RUNS=3 WAV=long.wav bash scripts/e2e-bluetooth.sh
set -u
cd "$(dirname "$0")/.."
RUNS=${RUNS:-3}
WAV=${WAV:-}
APP=/Applications/Sourdine.app
dir=$(mktemp -d)
e2e="$dir/sw-e2e"
go build -o "$e2e" ./cmd/sw-e2e 2>/dev/null || { echo "FAIL: build"; exit 2; }

restart_app() { [ -d "$APP" ] && open "$APP"; }

wait_idle() {
    while true; do
        "$e2e" -idle Sourdine >/dev/null
        case $? in
            0) return 0 ;;
            1) echo "the Sourdine mic is in use (a call?): retrying in 2 min"; sleep 120 ;;
            *) echo "FAIL: cannot tell whether the Sourdine mic is in use"; exit 2 ;;
        esac
    done
}

# one <mic> : one run with the app stopped, app restarted whatever happens.
one() {
    wait_idle
    pkill -x Sourdine && sleep 1
    trap restart_app EXIT
    args=(-mic "$1" -out "" -read Sourdine)
    [ -n "$WAV" ] && args+=(-wav "$WAV")
    "$e2e" "${args[@]}"
    code=$?
    restart_app
    trap - EXIT
    return $code
}

fails=0
if bt=$("$e2e" -dry -mic bluetooth); then
    echo "== Bluetooth mic: $bt ($RUNS runs)"
    for i in $(seq "$RUNS"); do
        echo "-- run $i"
        one bluetooth || fails=$((fails + 1))
        sleep 3 # let the app settle before the next check
    done
else
    echo "SKIP: no Bluetooth microphone connected"
fi
if "$e2e" -dry -mic builtin >/dev/null; then
    echo "== built-in mic"
    one builtin || fails=$((fails + 1))
fi
rm -rf "$dir"
if [ "$fails" -gt 0 ]; then
    echo "FAIL: $fails run(s) failed"
    exit 1
fi
echo "PASS"
