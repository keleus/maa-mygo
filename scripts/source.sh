#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(python3 -B -c 'import json; print(json.load(open("mygo.json"))["version"])')
mkdir -p dist
stage=$(mktemp -d "$PWD/dist/.source.XXXXXX")
trap 'rm -rf "$stage"' EXIT
folder="MaaMyGO-v$version-source"
mkdir "$stage/$folder"
cp -R .gitignore go.mod go.sum mygo.json AGENTS.md README.md LICENSE licenses assets docs scripts cmd internal experiments .github "$stage/$folder/"
(cd "$stage" && /usr/bin/zip -qr "$folder.zip" "$folder" -x '*/.DS_Store' '*/__pycache__/*' '*.pyc' '*.log')
mv "$stage/$folder.zip" dist/
(cd dist && shasum -a 256 "$folder.zip" > "$folder.zip.sha256" && cat "$folder.zip.sha256")
