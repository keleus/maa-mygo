#!/bin/bash
# Sign only the standalone application. No signing inputs go in the workspace.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
: "${MAAMAC_SIGNING_IDENTITY_BASE64:?Missing macos-release signing secret}"
export -n MAAMAC_SIGNING_IDENTITY_BASE64
work=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/maamygo-sign.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
app=dist/MaaMyGO.app
bin="$app/Contents/MacOS/MaaMyGO"
printf '%s' "$MAAMAC_SIGNING_IDENTITY_BASE64" | base64 --decode > "$work/identity.pem"
unset MAAMAC_SIGNING_IDENTITY_BASE64

# The environment holds the same combined PEM as sign-release.sh. Normalize
# the private key to PKCS#8, ignoring PKCS#12 bag attributes in the export.
openssl x509 -in "$work/identity.pem" -out "$work/cert.pem"
openssl x509 -in "$work/cert.pem" -outform DER -out "$work/leaf.der"
pin=$(cat scripts/release-cert.sha256)
test "$(sha256sum "$work/leaf.der" | cut -d' ' -f1)" = "$pin"
openssl x509 -in "$work/cert.pem" -checkend 0 -noout
openssl pkey -in "$work/identity.pem" -passin pass: -out "$work/key.pem"
rm -f "$work/identity.pem"

# Output of csreq -r '=identifier "local.maamac.desktop" and certificate leaf = H"…"' -b …
# Apple compares the compiled requirement against the existing signed app.
base64 --decode > "$work/requirement.bin" <<'REQUIREMENT'
+t4MAAAAAEwAAAABAAAABgAAAAIAAAAUbG9jYWwubWFhbWFjLmRlc2t0b3AAAAAEAAAAAAAAABTEX8PpoJganjzISuhxBEVXHp47kQ==
REQUIREMENT
rcodesign sign --timestamp-url none --pem-file "$work/cert.pem" --pem-file "$work/key.pem" \
    --code-requirements-file "$work/requirement.bin" "$app"
rm -f "$work/key.pem"

# Check the resulting binary, including the detached CMS signature, its
# actual signer, and the exact designated requirement expected by old clients.
rcodesign verify "$bin"
rcodesign extract cms-raw "$bin" > "$work/cms"
rcodesign extract code-directory-raw "$bin" > "$work/code-directory"
openssl cms -verify -inform DER -binary -in "$work/cms" -content "$work/code-directory" \
    -noverify -signer "$work/signer.pem" -out /dev/null
openssl x509 -in "$work/signer.pem" -outform DER -out "$work/signer.der"
cmp "$work/leaf.der" "$work/signer.der"
leaf=$(sha1sum "$work/signer.der" | cut -d' ' -f1)
test "$(rcodesign extract requirements "$bin")" = \
    "designated(3) => (identifier \"local.maamac.desktop\") and (certificate leaf = H\"$leaf\")"
echo 'Verified the release signature, pinned certificate and update requirement.'
