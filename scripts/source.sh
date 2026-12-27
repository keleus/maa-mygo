#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(sed -n 's/^version = "\([^"]*\)".*/\1/p' Cargo.toml | head -1)
mkdir -p dist
stage=$(mktemp -d "$PWD/dist/.source.XXXXXX")
trap 'rm -rf "$stage"' EXIT
folder="MaaMac-v$version-source"
mkdir "$stage/$folder"
cp -R .gitignore Cargo.toml Cargo.lock AGENTS.md README.md LICENSE licenses assets docs scripts src "$stage/$folder/"
(cd "$stage" && /usr/bin/zip -qr "$folder.zip" "$folder" -x '*/.DS_Store' '*/__pycache__/*' '*.pyc' '*.log')
mv "$stage/$folder.zip" dist/
(cd dist && shasum -a 256 "$folder.zip" > "$folder.zip.sha256" && cat "$folder.zip.sha256")
