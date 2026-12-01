#!/bin/bash
# Remove the Sourdine virtual microphone driver.
#
# The app runs this with admin rights:
#   osascript -e 'do shell script "\"/…/uninstall.sh\"" with administrator privileges'
#
# Removes exactly <HAL dir>/Sourdine.driver (only if it really is
# io.sourdine.driver) plus leftover temp folders <HAL dir>/.Sourdine.driver.*
# from an interrupted install, then restarts coreaudiod.
# Nothing installed -> nothing to do, exit 0.
#
# Test knobs (not for production):
#   SOURDINE_HAL_DIR=/tmp/x   use that dir instead of /Library/Audio/Plug-Ins/HAL
#   SOURDINE_SKIP_RESTART=1   do not restart coreaudiod
#   SOURDINE_SKIP_CHOWN=1     allow running as a normal user (tests)
set -euo pipefail
export PATH=/usr/bin:/bin:/usr/sbin:/sbin

BUNDLE_NAME="Sourdine.driver"
BUNDLE_ID="io.sourdine.driver"
HAL_DIR="${SOURDINE_HAL_DIR:-/Library/Audio/Plug-Ins/HAL}"

die() { echo "uninstall.sh: error: $*" >&2; exit 1; }
log() { echo "uninstall.sh: $*"; }

[[ $# -eq 0 ]] || die "usage: uninstall.sh (no arguments)"
[[ "$HAL_DIR" == /* ]] || die "HAL dir must be an absolute path: $HAL_DIR"
HAL_DIR="${HAL_DIR%/}"
[[ -n "$HAL_DIR" ]] || die "refusing to use / as HAL dir"
if [[ ! -d "$HAL_DIR" ]]; then
    log "nothing to remove ($HAL_DIR does not exist)"
    exit 0
fi
[[ ! -L "$HAL_DIR" ]] || die "HAL dir must not be a symlink: $HAL_DIR"
HAL_DIR="$(cd "$HAL_DIR" && pwd -P)"
[[ "$HAL_DIR" != "/" ]] || die "refusing to use / as HAL dir"

if [[ "${SOURDINE_SKIP_CHOWN:-}" != "1" && "$(id -u)" -ne 0 ]]; then
    die "must run as root (the app uses 'with administrator privileges')"
fi

DEST="$HAL_DIR/$BUNDLE_NAME"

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

removed=0
for leftover in "$HAL_DIR/.$BUNDLE_NAME.new."* "$HAL_DIR/.$BUNDLE_NAME.old."*; do
    if [[ -e "$leftover" ]]; then
        safe_rm "$leftover"
    fi
done

if [[ -L "$DEST" ]]; then
    safe_rm "$DEST" # a symlink: remove the link only, never its target
    removed=1
elif [[ -e "$DEST" ]]; then
    id="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$DEST/Contents/Info.plist" 2>/dev/null || true)"
    [[ "$id" == "$BUNDLE_ID" ]] || die "$DEST is not $BUNDLE_ID (found '$id'), not touching it"
    safe_rm "$DEST"
    removed=1
fi

if [[ $removed -eq 0 ]]; then
    log "nothing to remove ($DEST not installed)"
    exit 0
fi
log "removed $DEST"

if [[ "${SOURDINE_SKIP_RESTART:-}" == "1" ]]; then
    log "skipping coreaudiod restart (SOURDINE_SKIP_RESTART=1)"
else
    log "restarting coreaudiod"
    if ! launchctl kickstart -k system/com.apple.audio.coreaudiod 2>/dev/null; then
        killall coreaudiod 2>/dev/null || true
    fi
fi
exit 0
