#!/bin/bash
# Builds dist/Sourdine-<version>.pkg: one installer that puts
#   Sourdine.app     -> /Applications
#   Sourdine.driver  -> /Library/Audio/Plug-Ins/HAL   (the "Sourdine" mic)
# then reloads Core Audio and opens the app. macOS asks for the password
# once, inside the normal installer window.
set -euo pipefail
cd "$(dirname "$0")/.."

APP=build/Sourdine.app
DRIVER=$APP/Contents/Resources/Sourdine.driver
[[ -d build/Sourdine.app ]] || bash packaging/build-app.sh
VERSION=$(/usr/libexec/PlistBuddy -c "Print :CFBundleShortVersionString" build/Sourdine.app/Contents/Info.plist)
WORK=build/pkg
OUT=dist/Sourdine-$VERSION.pkg

[[ -d $APP ]] || bash packaging/build-app.sh
[[ -d $DRIVER ]] || { echo "build-pkg: $DRIVER missing (driver not built)" >&2; exit 1; }

rm -rf "$WORK" && mkdir -p "$WORK/root/Applications" "$WORK/root/Library/Audio/Plug-Ins/HAL" dist
ditto "$APP" "$WORK/root/Applications/Sourdine.app"
ditto "$DRIVER" "$WORK/root/Library/Audio/Plug-Ins/HAL/Sourdine.driver"
chmod 755 packaging/pkg/scripts/*

# Never "relocate": without this the installer may update another copy of
# the app it finds on disk (e.g. build/Sourdine.app) instead of /Applications.
pkgbuild --analyze --root "$WORK/root" "$WORK/components.plist" >/dev/null
i=0
while /usr/libexec/PlistBuddy -c "Print :$i" "$WORK/components.plist" >/dev/null 2>&1; do
    /usr/libexec/PlistBuddy -c "Set :$i:BundleIsRelocatable false" "$WORK/components.plist" 2>/dev/null \
        || /usr/libexec/PlistBuddy -c "Add :$i:BundleIsRelocatable bool false" "$WORK/components.plist"
    i=$((i + 1))
done

pkgbuild --root "$WORK/root" \
    --component-plist "$WORK/components.plist" \
    --scripts packaging/pkg/scripts \
    --identifier io.sourdine.pkg \
    --version "$VERSION" \
    --install-location / \
    "$WORK/Sourdine-component.pkg"

cat >"$WORK/distribution.xml" <<EOF
<?xml version="1.0" encoding="utf-8"?>
<installer-gui-script minSpecVersion="2">
    <title>Sourdine</title>
    <options customize="never" require-scripts="true" hostArchitectures="arm64,x86_64"/>
    <domains enable_localSystem="true"/>
    <os-version min="14.0"/>
    <pkg-ref id="io.sourdine.pkg"/>
    <choices-outline><line choice="default"><line choice="io.sourdine.pkg"/></line></choices-outline>
    <choice id="default"/>
    <choice id="io.sourdine.pkg" visible="false"><pkg-ref id="io.sourdine.pkg"/></choice>
    <pkg-ref id="io.sourdine.pkg" version="$VERSION" onConclusion="none">Sourdine-component.pkg</pkg-ref>
</installer-gui-script>
EOF

productbuild --distribution "$WORK/distribution.xml" --package-path "$WORK" "$OUT"
# Remove the staging copy: Spotlight/Launchpad would list it as another app.
rm -rf "$WORK/root"
echo "==> $OUT"
