#!/usr/bin/env bash
# Builds build/Sourdine.app: a self-contained, ad-hoc signed menu bar app.
#
#   packaging/build-app.sh            # real audio (needs Homebrew portaudio)
#   TAGS=demo packaging/build-app.sh  # demo backend, no audio
#
# The Sourdine microphone (docs/driver.md): driver/build.sh is run when it
# exists, then build/driver/Sourdine.driver and packaging/driver/{install,
# uninstall}.sh are embedded in Contents/Resources, where the app finds
# them for its "Install the Sourdine microphone" button. Without them the
# app still builds (with a warning) and says the installer is missing.
#
# Env: VERSION (default 0.9.0), TAGS (go build tags), GOFLAGS (passed through),
#      SKIP_DRIVER_BUILD=1 (embed build/driver as is, do not run driver/build.sh),
#      DRIVER_BUNDLE (default build/driver/Sourdine.driver),
#      DRIVER_SCRIPTS (default packaging/driver).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BUILD="$ROOT/build"
NAME="Sourdine"
APP="$BUILD/$NAME.app"
VERSION="${VERSION:-0.9.0}"
TAGS="${TAGS:-}"
cd "$ROOT"
# The bundle ID lives in one place: internal/brand (brand.BundleID).
BUNDLE_ID="$(sed -n 's/^[[:space:]]*BundleID = "\(.*\)"/\1/p' internal/brand/brand.go)"
[ -n "$BUNDLE_ID" ] || { echo "error: brand.BundleID not found" >&2; exit 1; }

echo "==> clean $APP"
rm -rf "$APP" "$BUILD/$NAME.iconset"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$APP/Contents/Frameworks"

echo "==> go build (arm64, cgo)"
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -trimpath -tags "$TAGS" \
	-ldflags "-s -w -extldflags=-Wl,-rpath,@executable_path/../Frameworks" \
	-o "$APP/Contents/MacOS/$NAME" ./cmd/sourdine
BIN="$APP/Contents/MacOS/$NAME"

# Every size is drawn by icon.App at that size (small sizes are hinted:
# thicker stroke, simpler wave), not scaled down from 1024.
echo "==> icon"
ICONSET="$BUILD/$NAME.iconset"
mkdir -p "$ICONSET"
go build -o "$BUILD/icongen" ./packaging/icongen
for s in 16 32 128 256 512; do
	"$BUILD/icongen" -size $s -o "$ICONSET/icon_${s}x${s}.png"
	"$BUILD/icongen" -size $((s * 2)) -o "$ICONSET/icon_${s}x${s}@2x.png"
done
iconutil -c icns "$ICONSET" -o "$APP/Contents/Resources/$NAME.icns"

echo "==> Sourdine microphone (driver)"
DRIVER_BUNDLE="${DRIVER_BUNDLE:-$BUILD/driver/Sourdine.driver}"
DRIVER_SCRIPTS="${DRIVER_SCRIPTS:-$ROOT/packaging/driver}"
RES="$APP/Contents/Resources"
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
if [ -f driver/build.sh ] && [ "${SKIP_DRIVER_BUILD:-}" != "1" ]; then
	bash driver/build.sh || warn "driver/build.sh failed; embedding the previous build if any"
fi
if [ -d "$DRIVER_BUNDLE" ] && [ -f "$DRIVER_SCRIPTS/install.sh" ] && [ -f "$DRIVER_SCRIPTS/uninstall.sh" ]; then
	ditto "$DRIVER_BUNDLE" "$RES/Sourdine.driver"
	install -m 0755 "$DRIVER_SCRIPTS/install.sh" "$RES/install.sh"
	install -m 0755 "$DRIVER_SCRIPTS/uninstall.sh" "$RES/uninstall.sh"
	# Keep the driver's own signature; sign it ad hoc only if it has none.
	codesign --verify --strict "$RES/Sourdine.driver" 2>/dev/null ||
		codesign --force -s - --timestamp=none "$RES/Sourdine.driver"
	DRIVER_VERSION="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' \
		"$RES/Sourdine.driver/Contents/Info.plist" 2>/dev/null || echo '?')"
	echo "    embedded Sourdine.driver $DRIVER_VERSION + install.sh + uninstall.sh"
else
	DRIVER_VERSION=""
	warn "Sourdine.driver not embedded (missing $DRIVER_BUNDLE or $DRIVER_SCRIPTS/{install,uninstall}.sh)."
	warn "The app builds, but its \"Install the Sourdine microphone\" button stays unavailable."
fi

echo "==> Info.plist"
sed -e "s/__VERSION__/$VERSION/g" -e "s/__BUNDLE_ID__/$BUNDLE_ID/g" -e "s/__NAME__/$NAME/g" \
	packaging/Info.plist >"$APP/Contents/Info.plist"
plutil -lint "$APP/Contents/Info.plist" >/dev/null
printf 'APPL????' >"$APP/Contents/PkgInfo"

# Copy every non-system dylib (Homebrew portaudio...) into Frameworks and
# point the binary at @rpath, so the app does not need /opt/homebrew.
echo "==> bundle dylibs"
FW="$APP/Contents/Frameworks"
external_libs() { otool -L "$1" | tail -n +2 | awk '{print $1}' | grep -E '^/(opt|usr/local)/' || true; }
bundle_libs() { # $1 = Mach-O file to fix
	local f="$1" dep name
	for dep in $(external_libs "$f"); do
		name="$(basename "$dep")"
		if [ ! -f "$FW/$name" ]; then
			cp -L "$dep" "$FW/$name"
			chmod u+w "$FW/$name"
			install_name_tool -id "@rpath/$name" "$FW/$name" 2>/dev/null
			bundle_libs "$FW/$name"
		fi
		install_name_tool -change "$dep" "@rpath/$name" "$f" 2>/dev/null
	done
}
bundle_libs "$BIN"

# Transcription: sherpa-onnx + onnxruntime are linked as @rpath/... with an
# rpath into the Go module cache. Copy them in and drop that build-machine rpath.
SHERPA_DIR="$(go list -m -f '{{.Dir}}' github.com/k2-fsa/sherpa-onnx-go-macos 2>/dev/null || true)"
if [ -n "$SHERPA_DIR" ]; then
	case "$(uname -m)" in arm64) arch=aarch64-apple-darwin ;; *) arch=x86_64-apple-darwin ;; esac
	for name in libsherpa-onnx-c-api.dylib libonnxruntime.dylib; do
		if otool -L "$BIN" | grep -q "@rpath/$name"; then
			cp -L "$SHERPA_DIR/lib/$arch/$name" "$FW/$name"
			chmod u+w "$FW/$name"
		fi
	done
	install_name_tool -delete_rpath "$SHERPA_DIR/lib/$arch" "$BIN" 2>/dev/null || true
fi

for lib in "$FW"/*.dylib; do
	[ -e "$lib" ] || continue
	# dylibs inside Frameworks find each other through @loader_path
	install_name_tool -add_rpath "@loader_path" "$lib" 2>/dev/null || true
done

echo "==> check: no /opt/homebrew references left"
if otool -L "$BIN" "$FW"/*.dylib 2>/dev/null | grep -E '^\s+/(opt|usr/local)/'; then
	echo "error: external library references remain" >&2
	exit 1
fi
otool -L "$BIN" | sed 's/^/    /'

echo "==> codesign (ad-hoc)"
for lib in "$FW"/*.dylib; do
	[ -e "$lib" ] || continue
	codesign --force -s - "$lib"
done
# No --deep: the dylibs and the driver are signed above; this seals them
# (and the scripts) into the app's signature without re-signing the driver.
codesign --force -s - --entitlements packaging/entitlements.plist \
	--identifier "$BUNDLE_ID" "$APP"
codesign --verify --deep --strict "$APP"
if [ -n "$DRIVER_VERSION" ]; then
	codesign --verify --strict "$APP/Contents/Resources/Sourdine.driver"
fi
codesign -d --entitlements - "$APP" 2>/dev/null | grep -q audio-input || {
	echo "error: audio-input entitlement missing" >&2
	exit 1
}
rm -rf "$ICONSET" "$BUILD/icongen"
echo "==> done: $APP ($(du -sh "$APP" | cut -f1))${DRIVER_VERSION:+, Sourdine microphone $DRIVER_VERSION}"
