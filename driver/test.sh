#!/bin/bash
# Build the driver and run the in-process harness against it:
#   1. normal build  (build/driver/Sourdine.driver, the one we ship)
#   2. AddressSanitizer build (build/driver/Sourdine-address.driver)
#   3. ThreadSanitizer build  (build/driver/Sourdine-thread.driver)
# plus the install.sh/uninstall.sh dry-run (packaging/driver/test.sh).
# No admin rights needed: nothing is installed, coreaudiod is not touched.
#
#   driver/test.sh            all three
#   SKIP_TSAN=1 driver/test.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/build/driver"
CXX="${CXX:-clang++}"
ARCH="$(uname -m)"
mkdir -p "$OUT"

build_harness() { # $1 output, rest: extra flags
    local out="$1"; shift
    "$CXX" -std=c++17 -O1 -g -Wall -Wextra -Wno-unused-parameter -arch "$ARCH" "$@" \
        -o "$out" "$ROOT/driver/test/harness.cpp" \
        -framework CoreFoundation -framework CoreAudio
}

run() { # $1 label, $2 harness, $3 bundle
    echo
    echo "================ $1 ================"
    "$2" "$3"
}

echo "==> normal build"
"$ROOT/driver/build.sh"
build_harness "$OUT/harness"
run "normal" "$OUT/harness" "$OUT/Sourdine.driver"

echo
echo "================ install/uninstall dry-run ================"
"$ROOT/packaging/driver/test.sh" "$OUT/Sourdine.driver"

echo
echo "==> AddressSanitizer build"
ARCHS="$ARCH" SOURDINE_DRIVER_SANITIZE=address "$ROOT/driver/build.sh"
build_harness "$OUT/harness-asan" -fsanitize=address -fno-omit-frame-pointer
ASAN_OPTIONS="detect_leaks=0:abort_on_error=1:halt_on_error=1" \
    run "AddressSanitizer" "$OUT/harness-asan" "$OUT/Sourdine-address.driver"

if [[ "${SKIP_TSAN:-}" != "1" ]]; then
    echo
    echo "==> ThreadSanitizer build"
    ARCHS="$ARCH" SOURDINE_DRIVER_SANITIZE=thread "$ROOT/driver/build.sh"
    build_harness "$OUT/harness-tsan" -fsanitize=thread
    TSAN_OPTIONS="halt_on_error=1" \
        run "ThreadSanitizer" "$OUT/harness-tsan" "$OUT/Sourdine-thread.driver"
fi

echo
echo "ALL DRIVER TESTS PASSED"
