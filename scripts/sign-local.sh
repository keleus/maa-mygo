#!/bin/bash
# Create an app-specific, non-exportable code signing identity on this Mac.
# This is opt-in. It does not add a trusted root or change privacy settings.
set -euo pipefail
umask 077
name="MaaMac Local Signing"
keychain="$HOME/Library/Keychains/login.keychain-db"
dir="$HOME/Library/Application Support/MaaMacSigning"
pin="$dir/identity.sha1"
test -f "$keychain"
mkdir -p "$dir"
if [[ -f "$pin" ]]; then
    fingerprint=$(cat "$pin")
    if [[ ! "$fingerprint" =~ ^[0-9A-F]{40}$ ]] || ! /usr/bin/security find-identity -p codesigning "$keychain" | grep -Fq "$fingerprint"; then
        echo "The saved MaaMac signing identity is unavailable. No replacement was made." >&2
        exit 1
    fi
    echo "MaaMac local signing identity already configured"
    exit 0
fi
if /usr/bin/security find-certificate -c "$name" "$keychain" >/dev/null 2>&1; then
    echo "A certificate with this name already exists. Inspect it in Keychain Access before selecting an identity." >&2
    exit 1
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/maamac-sign.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
cat >"$work/request.cnf" <<'EOF'
[req]
prompt = no
distinguished_name = dn
x509_extensions = signing
[dn]
CN = MaaMac Local Signing
[signing]
basicConstraints = critical,CA:false
keyUsage = critical,digitalSignature
extendedKeyUsage = critical,codeSigning
subjectKeyIdentifier = hash
EOF
/usr/bin/openssl req -newkey rsa:3072 -sha256 -x509 -days 3650 -nodes \
    -config "$work/request.cnf" -keyout "$work/key.pem" -out "$work/cert.pem"
fingerprint=$(/usr/bin/openssl x509 -in "$work/cert.pem" -noout -fingerprint -sha1 | cut -d= -f2 | tr -d ':' | tr '[:lower:]' '[:upper:]')
[[ "$fingerprint" =~ ^[0-9A-F]{40}$ ]]
cat "$work/cert.pem" "$work/key.pem" >"$work/identity.pem"
/usr/bin/security import "$work/identity.pem" -k "$keychain" -f pemseq -x -T /usr/bin/codesign
/usr/bin/security find-identity -p codesigning "$keychain" | grep -Fq "$fingerprint"
printf '%s\n' "$fingerprint" > "$pin"
echo "Configured $name in the login keychain"
