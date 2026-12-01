#!/bin/bash
# Install (or upgrade) the Sourdine virtual microphone driver.
#
# The app runs this with admin rights:
#   osascript -e 'do shell script "\"/…/install.sh\" \"/…/Sourdine.driver\"" with administrator privileges'
#
#   install.sh /path/to/Sourdine.driver
#
# What it does:
#   1. checks the source really is our bundle (io.sourdine.driver, signed);
#   2. copies it next to the target as a hidden temp folder, sets root:wheel
#      and read-only-for-others permissions;
#   3. swaps it in place of /Library/Audio/Plug-Ins/HAL/Sourdine.driver
#      (old version kept aside until the new one is in place, then deleted);
#   4. restarts coreaudiod so the new driver is loaded (audio stops for ~1 s).
#
# It never deletes anything except <HAL dir>/Sourdine.driver and its own
# temp folders <HAL dir>/.Sourdine.driver.*
#
# Test knobs (not for production):
#   SOURDINE_HAL_DIR=/tmp/x   install there instead of /Library/Audio/Plug-Ins/HAL
#   SOURDINE_SKIP_RESTART=1   do not restart coreaudiod
#   SOURDINE_SKIP_CHOWN=1     do not chown to root:wheel (lets a normal user test)
set -euo pipefail
export PATH=/usr/bin:/bin:/usr/sbin:/sbin
umask 022

BUNDLE_NAME="Sourdine.driver"
BUNDLE_ID="io.sourdine.driver"
HAL_DIR="${SOURDINE_HAL_DIR:-/Library/Audio/Plug-Ins/HAL}"

die() { echo "install.sh: error: $*" >&2; exit 1; }
log() { echo "install.sh: $*"; }

plist_get() { # $1 plist, $2 key
    /usr/libexec/PlistBuddy -c "Print :$2" "$1" 2>/dev/null || true
}

# --- arguments and target --------------------------------------------------

[[ $# -eq 1 ]] || die "usage: install.sh /path/to/$BUNDLE_NAME"
SRC_ARG="$1"
[[ -n "$SRC_ARG" ]] || die "empty source path"
[[ ! -L "${SRC_ARG%/}" ]] || die "source must not be a symlink: $SRC_ARG"
[[ -d "$SRC_ARG" ]] || die "source is not a directory: $SRC_ARG"
SRC="$(cd "$SRC_ARG" && pwd -P)"
[[ "$(basename "$SRC")" == "$BUNDLE_NAME" ]] || die "source must be named $BUNDLE_NAME: $SRC"

[[ "$HAL_DIR" == /* ]] || die "HAL dir must be an absolute path: $HAL_DIR"
HAL_DIR="${HAL_DIR%/}"
[[ -n "$HAL_DIR" ]] || die "refusing to use / as HAL dir"
if [[ "${SOURDINE_SKIP_CHOWN:-}" != "1" && "$(id -u)" -ne 0 ]]; then
    die "must run as root (the app uses 'with administrator privileges')"
fi

mkdir -p "$HAL_DIR"
[[ ! -L "$HAL_DIR" ]] || die "HAL dir must not be a symlink: $HAL_DIR"
HAL_DIR="$(cd "$HAL_DIR" && pwd -P)"
[[ "$HAL_DIR" != "/" ]] || die "refusing to use / as HAL dir"

DEST="$HAL_DIR/$BUNDLE_NAME"
NEW="$HAL_DIR/.$BUNDLE_NAME.new.$$"
OLD="$HAL_DIR/.$BUNDLE_NAME.old.$$"

case "$SRC" in
    "$DEST" | "$DEST"/*) die "source is the installed bundle itself" ;;
esac

# Only ever removes our own bundle path or our own temp folders.
safe_rm() {
    local p="$1"
    case "$p" in
        "$DEST" | "$HAL_DIR/.$BUNDLE_NAME.new."* | "$HAL_DIR/.$BUNDLE_NAME.old."*) ;;
        *) die "internal: refusing to remove $p" ;;
    esac
    [[ "$(dirname "$p")" == "$HAL_DIR" ]] || die "internal: refusing to remove $p"
    if [[ -e "$p" || -L "$p" ]]; then
        rm -rf -- "$p"
    fi
}

# --- validate the source bundle ---------------------------------------------

PLIST="$SRC/Contents/Info.plist"
[[ -f "$PLIST" ]] || die "missing $PLIST"
[[ "$(plist_get "$PLIST" CFBundleIdentifier)" == "$BUNDLE_ID" ]] ||
    die "source is not $BUNDLE_ID"
EXE="$(plist_get "$PLIST" CFBundleExecutable)"
[[ -n "$EXE" && -f "$SRC/Contents/MacOS/$EXE" ]] || die "missing executable in bundle"
VERSION="$(plist_get "$PLIST" CFBundleShortVersionString)"
[[ -n "$VERSION" ]] || die "missing CFBundleShortVersionString"
codesign --verify --strict "$SRC" 2>/dev/null || die "bundle signature is invalid"

OLD_VERSION=""
if [[ -f "$DEST/Contents/Info.plist" ]]; then
    OLD_VERSION="$(plist_get "$DEST/Contents/Info.plist" CFBundleShortVersionString)"
fi

# --- stage the copy ---------------------------------------------------------

cleanup() {
    safe_rm "$NEW"
    # If we stopped between the two renames, put the old version back.
    if [[ -e "$OLD" && ! -e "$DEST" ]]; then
        mv "$OLD" "$DEST" || true
    fi
    if [[ -e "$OLD" ]]; then
        safe_rm "$OLD"
    fi
}
trap cleanup EXIT

# Leftovers from an interrupted earlier run.
for leftover in "$HAL_DIR/.$BUNDLE_NAME.new."* "$HAL_DIR/.$BUNDLE_NAME.old."*; do
    if [[ -e "$leftover" ]]; then safe_rm "$leftover"; fi
done

ditto --norsrc "$SRC" "$NEW"
if [[ "${SOURDINE_SKIP_CHOWN:-}" != "1" ]]; then
    chown -R root:wheel "$NEW"
fi
chmod -R u=rwX,go=rX "$NEW"
codesign --verify --strict "$NEW" 2>/dev/null || die "copied bundle fails signature check"

# --- swap in ------------------------------------------------------------------

if [[ -e "$DEST" || -L "$DEST" ]]; then
    mv "$DEST" "$OLD"
fi
mv "$NEW" "$DEST"
if [[ -e "$OLD" ]]; then
    safe_rm "$OLD"
fi
trap - EXIT

if [[ -n "$OLD_VERSION" ]]; then
    log "replaced version $OLD_VERSION with $VERSION at $DEST"
else
    log "installed version $VERSION at $DEST"
fi

# --- restart coreaudiod -----------------------------------------------------

if [[ "${SOURDINE_SKIP_RESTART:-}" == "1" ]]; then
    log "skipping coreaudiod restart (SOURDINE_SKIP_RESTART=1)"
else
    log "restarting coreaudiod"
    if ! launchctl kickstart -k system/com.apple.audio.coreaudiod 2>/dev/null; then
        killall coreaudiod 2>/dev/null || true
    fi
fi
exit 0
