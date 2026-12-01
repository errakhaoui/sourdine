#!/bin/bash
# Dry-run tests for install.sh / uninstall.sh against a fake HAL dir.
# No admin rights, coreaudiod is not touched.
#
#   packaging/driver/test.sh [path/to/Sourdine.driver]   (default build/driver/Sourdine.driver)
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
HERE="$ROOT/packaging/driver"
BUNDLE="${1:-$ROOT/build/driver/Sourdine.driver}"
[[ -d "$BUNDLE" ]] || { echo "build the driver first: driver/build.sh" >&2; exit 1; }

WORK="$(mktemp -d "${TMPDIR:-/tmp}/sourdine-install-test.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT
HAL="$WORK/HAL"
mkdir -p "$HAL"

export SOURDINE_HAL_DIR="$HAL" SOURDINE_SKIP_RESTART=1 SOURDINE_SKIP_CHOWN=1

fails=0
pass() { echo "ok   - $1"; }
fail() { echo "FAIL - $1"; fails=$((fails + 1)); }
expect_ok() { # $1 label, rest: command
    local label="$1"; shift
    if "$@" >"$WORK/out" 2>&1; then pass "$label"; else fail "$label"; cat "$WORK/out"; fi
}
expect_fail() {
    local label="$1"; shift
    if "$@" >"$WORK/out" 2>&1; then fail "$label (should have failed)"; cat "$WORK/out"; else pass "$label"; fi
}
version_of() { /usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$1/Contents/Info.plist"; }

# Neighbours that must survive everything.
mkdir -p "$HAL/BlackHole2ch.driver/Contents"
echo keep > "$HAL/BlackHole2ch.driver/Contents/marker"
echo keep > "$HAL/Sourdine.driver.txt"

# A second build with a higher version, to test upgrades.
mkdir -p "$WORK/v2"
ditto "$BUNDLE" "$WORK/v2/Sourdine.driver"
/usr/libexec/PlistBuddy -c 'Set :CFBundleShortVersionString 9.9.9' "$WORK/v2/Sourdine.driver/Contents/Info.plist"
codesign --force --sign - "$WORK/v2/Sourdine.driver" 2>/dev/null

# Bad sources.
mkdir -p "$WORK/bad/Sourdine.driver/Contents/MacOS"
cat > "$WORK/bad/Sourdine.driver/Contents/Info.plist" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.evil.driver</string>
<key>CFBundleExecutable</key><string>Sourdine</string>
<key>CFBundleShortVersionString</key><string>1.0</string>
</dict></plist>
EOF
touch "$WORK/bad/Sourdine.driver/Contents/MacOS/Sourdine"
mkdir -p "$WORK/renamed"
ditto "$BUNDLE" "$WORK/renamed/Other.driver"
mkdir -p "$WORK/link"
ln -s "$BUNDLE" "$WORK/link/Sourdine.driver"
mkdir -p "$WORK/tampered"
ditto "$BUNDLE" "$WORK/tampered/Sourdine.driver"
echo x >> "$WORK/tampered/Sourdine.driver/Contents/MacOS/Sourdine"

echo "# install"
expect_fail "no argument" "$HERE/install.sh"
expect_fail "missing source" "$HERE/install.sh" "$WORK/nope/Sourdine.driver"
expect_fail "wrong bundle id" "$HERE/install.sh" "$WORK/bad/Sourdine.driver"
expect_fail "wrong bundle name" "$HERE/install.sh" "$WORK/renamed/Other.driver"
expect_fail "symlinked source" "$HERE/install.sh" "$WORK/link/Sourdine.driver"
expect_fail "tampered (bad signature)" "$HERE/install.sh" "$WORK/tampered/Sourdine.driver"
expect_fail "relative HAL dir" env SOURDINE_HAL_DIR=relative/HAL "$HERE/install.sh" "$BUNDLE"
expect_fail "not root without test knob" env -u SOURDINE_SKIP_CHOWN "$HERE/install.sh" "$BUNDLE"
[[ ! -e "$HAL/Sourdine.driver" ]] && pass "nothing installed after refusals" || fail "something got installed"

expect_ok "fresh install" "$HERE/install.sh" "$BUNDLE"
[[ "$(version_of "$HAL/Sourdine.driver")" == "$(version_of "$BUNDLE")" ]] && pass "installed version matches" || fail "version mismatch"
codesign --verify --strict "$HAL/Sourdine.driver" 2>/dev/null && pass "installed bundle signature valid" || fail "signature"
perm="$(stat -f %Lp "$HAL/Sourdine.driver/Contents/MacOS/Sourdine")"
[[ "$perm" == "755" ]] && pass "executable mode 755" || fail "executable mode $perm"
perm="$(stat -f %Lp "$HAL/Sourdine.driver/Contents/Info.plist")"
[[ "$perm" == "644" ]] && pass "Info.plist mode 644" || fail "Info.plist mode $perm"

expect_ok "reinstall same version" "$HERE/install.sh" "$BUNDLE"
expect_ok "upgrade to 9.9.9" "$HERE/install.sh" "$WORK/v2/Sourdine.driver"
[[ "$(version_of "$HAL/Sourdine.driver")" == "9.9.9" ]] && pass "upgraded version is 9.9.9" || fail "upgrade version"
grep -q "replaced version" "$WORK/out" && pass "upgrade message" || fail "upgrade message"

# Interrupted earlier run leaves temp folders: they get cleaned.
mkdir -p "$HAL/.Sourdine.driver.new.123" "$HAL/.Sourdine.driver.old.456"
expect_ok "downgrade back to build version" "$HERE/install.sh" "$BUNDLE"
ls -A "$HAL" | grep -q '^\.Sourdine' && fail "temp folders left" || pass "no temp folders left"

echo "# uninstall"
expect_fail "uninstall with argument" "$HERE/uninstall.sh" foo
expect_ok "uninstall" "$HERE/uninstall.sh"
[[ ! -e "$HAL/Sourdine.driver" ]] && pass "bundle removed" || fail "bundle still there"
expect_ok "uninstall again (no-op)" "$HERE/uninstall.sh"
grep -q "nothing to remove" "$WORK/out" && pass "no-op message" || fail "no-op message"

# Foreign bundle with our name: refuse to delete.
ditto "$WORK/bad/Sourdine.driver" "$HAL/Sourdine.driver"
expect_fail "uninstall refuses foreign bundle" "$HERE/uninstall.sh"
[[ -e "$HAL/Sourdine.driver" ]] && pass "foreign bundle kept" || fail "foreign bundle deleted"
# ...but install replaces it with ours.
expect_ok "install over foreign bundle" "$HERE/install.sh" "$BUNDLE"
expect_ok "uninstall ours" "$HERE/uninstall.sh"

# Symlink at the destination: only the link is removed.
mkdir -p "$WORK/target"
echo precious > "$WORK/target/file"
ln -s "$WORK/target" "$HAL/Sourdine.driver"
expect_ok "uninstall removes a symlink, not its target" "$HERE/uninstall.sh"
[[ -f "$WORK/target/file" ]] && pass "symlink target untouched" || fail "symlink target deleted"

expect_ok "uninstall with missing HAL dir" env SOURDINE_HAL_DIR="$WORK/does-not-exist" "$HERE/uninstall.sh"

echo "# neighbours"
[[ -f "$HAL/BlackHole2ch.driver/Contents/marker" && -f "$HAL/Sourdine.driver.txt" ]] &&
    pass "other files in HAL dir untouched" || fail "neighbour files touched"

echo
if [[ $fails -eq 0 ]]; then
    echo "install/uninstall dry-run: PASS"
else
    echo "install/uninstall dry-run: $fails FAILURE(S)"
    exit 1
fi
