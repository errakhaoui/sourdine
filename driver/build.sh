#!/bin/bash
# Build the Sourdine CoreAudio driver bundle.
#
#   driver/build.sh                 -> build/driver/Sourdine.driver (universal, ad-hoc signed)
#
# Environment (optional):
#   ARCHS="arm64 x86_64"            architectures to build (default: both)
#   SOURDINE_DRIVER_SANITIZE=address   build with AddressSanitizer (tests only,
#                                   never install such a build)
#   SOURDINE_DRIVER_OUT=dir         output dir (default build/driver)
#
# Needs only the Command Line Tools (clang++, codesign, plutil). Idempotent:
# the bundle is rebuilt in a temp dir and swapped in at the end.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ASPL="$ROOT/third_party/libASPL"
SRC="$ROOT/driver/src"
VERSION="$(tr -d '[:space:]' < "$ROOT/driver/VERSION")"
MIN_MACOS="11.0"
ARCHS="${ARCHS:-arm64 x86_64}"
SANITIZE="${SOURDINE_DRIVER_SANITIZE:-}"
OUT="${SOURDINE_DRIVER_OUT:-$ROOT/build/driver}"
CXX="${CXX:-clang++}"

if [[ -n "$SANITIZE" ]]; then
    OBJ="$OUT/obj-$SANITIZE"
else
    OBJ="$OUT/obj"
fi

ARCH_FLAGS=()
for a in $ARCHS; do ARCH_FLAGS+=(-arch "$a"); done

CXXFLAGS=(
    -std=c++17 -fPIC -fvisibility=hidden -fvisibility-inlines-hidden
    -Wall -Wextra -Wno-invalid-offsetof -Wno-unused-parameter -Wno-reorder-init-list -Wno-c99-designator
    -mmacosx-version-min="$MIN_MACOS"
    -I "$ASPL/include"
    "${ARCH_FLAGS[@]}"
)
LDFLAGS=()
if [[ -n "$SANITIZE" ]]; then
    CXXFLAGS+=(-O1 -g -fno-omit-frame-pointer "-fsanitize=$SANITIZE")
    LDFLAGS+=("-fsanitize=$SANITIZE")
else
    CXXFLAGS+=(-O2 -DNDEBUG)
fi

rm -rf "$OBJ"
mkdir -p "$OBJ"

# Compile libASPL + driver sources in parallel.
SOURCES=("$ASPL"/src/*.cpp "$SRC"/*.cpp)
echo "==> compiling ${#SOURCES[@]} files (archs: $ARCHS${SANITIZE:+, sanitize=$SANITIZE})"
JOBS="$(sysctl -n hw.ncpu 2>/dev/null || echo 4)"
printf '%s\n' "${SOURCES[@]}" | xargs -P "$JOBS" -I{} sh -c '
    src="$1"; shift; obj="$1"; shift
    name="$(basename "$src" .cpp)"
    case "$src" in */driver/src/*) name="drv_$name";; esac
    exec "$@" -c "$src" -o "$obj/$name.o"
' _ {} "$OBJ" "$CXX" "${CXXFLAGS[@]}"

# Link a Mach-O bundle (loadable plug-in).
STAGE="$OUT/.Sourdine.driver.tmp"
rm -rf "$STAGE"
mkdir -p "$STAGE/Contents/MacOS"
"$CXX" -bundle "${ARCH_FLAGS[@]}" -mmacosx-version-min="$MIN_MACOS" ${LDFLAGS[@]+"${LDFLAGS[@]}"} \
    -o "$STAGE/Contents/MacOS/Sourdine" "$OBJ"/*.o \
    -framework CoreFoundation -framework CoreAudio
strip -x "$STAGE/Contents/MacOS/Sourdine" 2>/dev/null || true

sed -e "s/@VERSION@/$VERSION/g" -e "s/@MIN_MACOS@/$MIN_MACOS/g" \
    "$ROOT/driver/Info.plist.in" > "$STAGE/Contents/Info.plist"
plutil -lint "$STAGE/Contents/Info.plist" >/dev/null

# Ad-hoc signature (coreaudiod loads ad-hoc signed plug-ins).
codesign --force --sign - --timestamp=none "$STAGE"
codesign --verify --strict "$STAGE"

# Swap into place.
FINAL="$OUT/Sourdine.driver"
if [[ -n "$SANITIZE" ]]; then
    FINAL="$OUT/Sourdine-$SANITIZE.driver"
fi
rm -rf "$FINAL"
mv "$STAGE" "$FINAL"

echo "==> built $FINAL (version $VERSION)"
lipo -info "$FINAL/Contents/MacOS/Sourdine"
