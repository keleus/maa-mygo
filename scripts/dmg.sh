#!/bin/bash
# Pure-Go disk writer keeps the Linux and macOS packaging paths identical.
set -euo pipefail
cd "$(dirname "$0")/.."
app=dist/MaaMyGO.app
test -d "$app" || { echo 'Run scripts/package.sh first' >&2; exit 1; }
python3 -B scripts/check-client-bundle.py "$app"
python3 -B scripts/mygo_support.py "$app"
if [[ $(uname -s) == Darwin ]]; then /usr/bin/codesign --verify --strict --deep "$app"; fi
version=$(python3 -B -c 'import json; print(json.load(open("mygo.json"))["version"])')
file="MaaMyGO-v$version-macos-aarch64.dmg"
stage=$(mktemp -d "$PWD/dist/.dmg.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/volume"
cp -RP "$app" "$stage/volume/"
ln -s /Applications "$stage/volume/Applications"
unset GOOS GOARCH
CGO_ENABLED=0 go run ./cmd/dmg "$stage/volume" "$stage/$file"
if [[ $(uname -s) == Darwin ]]; then /usr/bin/hdiutil verify -quiet "$stage/$file"; fi
mv "$stage/$file" dist/
(cd dist && shasum -a 256 "$file" > "$file.sha256" && cat "$file.sha256")
