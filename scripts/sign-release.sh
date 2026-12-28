#!/bin/bash
# Run on a disposable macOS runner, after building the app. Never sign ad hoc.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
: "${MAAMAC_SIGNING_IDENTITY_BASE64:?Missing macos-release signing secret}"
app=dist/MaaMac.app
dir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/maamac-sign.XXXXXXXX")
chain="$dir/signing.keychain-db"
cleanup() {
    /usr/bin/security delete-keychain "$chain" >/dev/null 2>&1 || true
    rm -rf "$dir"
}
trap cleanup EXIT
printf '%s' "$MAAMAC_SIGNING_IDENTITY_BASE64" | /usr/bin/base64 -D > "$dir/identity.pem"
unset MAAMAC_SIGNING_IDENTITY_BASE64
pem="$dir/identity.pem"
hash=$(/usr/bin/openssl x509 -in "$pem" -outform der | /usr/bin/shasum -a 256 | cut -d' ' -f1)
test "$hash" = "$(cat scripts/release-cert.sha256)" || { echo 'Unexpected release identity' >&2; exit 1; }
cert=$(/usr/bin/openssl x509 -in "$pem" -noout -fingerprint -sha1 | cut -d= -f2 | tr -d ':' | tr '[:lower:]' '[:upper:]')
[[ "$cert" =~ ^[0-9A-F]{40}$ ]]
password=$(/usr/bin/openssl rand -hex 32)
/usr/bin/security create-keychain -p "$password" "$chain"
/usr/bin/security unlock-keychain -p "$password" "$chain"
# A custom keychain is not automatically searched by codesign on hosted Macs.
# Append it temporarily. delete-keychain removes it from the search list.
chains=()
while IFS= read -r path; do
    [[ -z "$path" || "$path" == "$chain" ]] || chains+=("$path")
done < <(/usr/bin/security list-keychains -d user | sed -E 's/^[[:space:]]*"//; s/"$//')
/usr/bin/security list-keychains -d user -s "$chain" ${chains[@]+"${chains[@]}"}
/usr/bin/security import "$pem" -k "$chain" -f pemseq -x -T /usr/bin/codesign
/usr/bin/security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$password" "$chain" >/dev/null
/usr/bin/security find-identity -p codesigning "$chain" | grep -Fi "$cert"
req="identifier \"local.maamac.desktop\" and certificate leaf = H\"$cert\""
/usr/bin/codesign --force --sign "$cert" --timestamp=none -r="designated => $req" "$app"
/usr/bin/codesign --verify --strict --deep -R="$req" "$app"
/usr/bin/codesign -d -r- "$app" 2>&1 | grep -iFx "designated => $req"
