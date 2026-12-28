#!/bin/bash
# Use the pinned certificate from the local backup or the manual CI environment.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
[[ $# -eq 0 || ( $# -eq 1 && $1 == --local ) ]] || { echo "Usage: $0 [--local]" >&2; exit 2; }
app=dist/MaaMyGO.app
dir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/maamac-sign.XXXXXXXX")
chain="$dir/signing.keychain-db"
cleanup() {
    if [[ -f "$chain" ]]; then
        /usr/bin/security delete-keychain "$chain" >/dev/null 2>&1 || true
        /usr/bin/security list-keychains -d user -s "${chains[@]}"
    fi
    rm -rf "$dir"
}
trap cleanup EXIT
pem="$dir/identity.pem"
if [[ ${1:-} == --local ]]; then
    backup="$HOME/Library/Application Support/MaaMacSigning/github-release.p12"
    test -f "$backup"
    # Never pass the backup password in arguments, a file or an environment variable.
    /usr/bin/security find-generic-password -a keleus -s 'keleus/maa-mac GitHub release signing' -w |
        "${OPENSSL3:-/opt/homebrew/opt/openssl@3/bin/openssl}" pkcs12 -legacy -nodes \
            -in "$backup" -passin stdin -out "$pem"
else
    : "${MAAMAC_SIGNING_IDENTITY_BASE64:?Missing macos-release signing secret}"
    printf '%s' "$MAAMAC_SIGNING_IDENTITY_BASE64" | /usr/bin/base64 -D > "$pem"
    unset MAAMAC_SIGNING_IDENTITY_BASE64
fi
hash=$(/usr/bin/openssl x509 -in "$pem" -outform der | /usr/bin/shasum -a 256 | cut -d' ' -f1)
test "$hash" = "$(cat scripts/release-cert.sha256)" || { echo 'Unexpected release identity' >&2; exit 1; }
cert=$(/usr/bin/openssl x509 -in "$pem" -noout -fingerprint -sha1 | cut -d= -f2 | tr -d ':' | tr '[:lower:]' '[:upper:]')
[[ "$cert" =~ ^[0-9A-F]{40}$ ]]
password=$(/usr/bin/openssl rand -hex 32)
# Creating a keychain can change the search list. Snapshot it first.
chains=()
while IFS= read -r path; do
    [[ -z "$path" || "$path" == "$chain" ]] || chains+=("$path")
done < <(/usr/bin/security list-keychains -d user | sed -E 's/^[[:space:]]*"//; s/"$//')
test "${#chains[@]}" -gt 0
/usr/bin/security create-keychain -p "$password" "$chain"
/usr/bin/security unlock-keychain -p "$password" "$chain"
/usr/bin/security list-keychains -d user -s "$chain" "${chains[@]}"
/usr/bin/security import "$pem" -k "$chain" -f pemseq -x -T /usr/bin/codesign
rm -f "$pem"
/usr/bin/security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$password" "$chain" >/dev/null
/usr/bin/security find-identity -p codesigning "$chain" | grep -Fi "$cert"
req="identifier \"local.maamac.desktop\" and certificate leaf = H\"$cert\""
/usr/bin/codesign --force --sign "$cert" --timestamp=none -r="designated => $req" "$app"
/usr/bin/codesign --verify --strict --deep -R="$req" "$app"
/usr/bin/codesign -d -r- "$app" 2>&1 | grep -iFx "designated => $req"
