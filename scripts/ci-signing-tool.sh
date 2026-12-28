#!/bin/bash
# Print a private tool directory suitable for adding to PATH on a Linux CI runner.
set -euo pipefail
test "$(uname -sm)" = 'Linux x86_64'
target=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/maamygo-sign.XXXXXXXX")
name=apple-codesign-0.29.0-x86_64-unknown-linux-musl
sha=dbe85cedd8ee4217b64e9a0e4c2aef92ab8bcaaa41f20bde99781ff02e600002
cd "$target"
curl --proto '=https' --tlsv1.2 -fsSL --retry 3 --max-time 180 \
  "https://github.com/indygreg/apple-platform-rs/releases/download/apple-codesign/0.29.0/$name.tar.gz" -o signing.tar.gz
printf '%s  signing.tar.gz\n' "$sha" | sha256sum --check - >&2
tar -xzf signing.tar.gz --strip-components=1 "$name/rcodesign"
rm signing.tar.gz
test -x rcodesign
printf '%s\n' "$target"
