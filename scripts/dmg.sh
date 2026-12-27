#!/bin/bash
# Build a drag-and-drop disk image without AppleScript or Finder automation.
set -euo pipefail
cd "$(dirname "$0")/.."
app="$PWD/dist/MaaMac.app"
test -d "$app" || { echo "Run scripts/package.sh first"; exit 1; }
codesign --verify --strict --deep "$app"
version=$(plutil -extract CFBundleShortVersionString raw -o - "$app/Contents/Info.plist")
arch=$(lipo -archs "$app/Contents/MacOS/maa-mac" | tr ' ' '-')
if [[ "$arch" = arm64 ]]; then arch=aarch64; fi
image="MaaMac-v$version-macos-$arch.dmg"
stage=$(mktemp -d "$PWD/dist/.image.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
swift scripts/installer.swift "$stage"
"${DMGBUILD:-dmgbuild}" -s scripts/dmg-settings.py -Dapp="$app" -Dbackground="$stage/install.png" \
    "MaaMac $version" "$stage/$image"
hdiutil verify "$stage/$image" -quiet
mv "$stage/$image" dist/
(cd dist && shasum -a 256 "$image" > "$image.sha256" && cat "$image.sha256")
