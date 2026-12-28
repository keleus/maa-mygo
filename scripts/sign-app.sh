#!/bin/bash
# Keep the designated requirement stable across local rebuilds.
set -euo pipefail
app=${1:?Usage: scripts/sign-app.sh /path/to/MaaMyGO.app}
bundle=local.maamac.desktop
test "$(/usr/bin/plutil -extract CFBundleIdentifier raw -o - "$app/Contents/Info.plist")" = "$bundle"
pin="$HOME/Library/Application Support/MaaMacSigning/identity.sha1"
if [[ -n "${MAAMAC_SIGN_IDENTITY:-}" ]]; then
    /usr/bin/codesign --force --sign "$MAAMAC_SIGN_IDENTITY" "$app"
elif [[ -f "$pin" ]]; then
    cert=$(cat "$pin")
    if ! [[ "$cert" =~ ^[0-9A-F]{40}$ ]] ; then
        echo 'Invalid MaaMyGO signing fingerprint. Refusing to change identities.' >&2
        exit 1
    fi
    req="identifier \"$bundle\" and certificate leaf = H\"$cert\""
    /usr/bin/codesign --force --sign "$cert" --timestamp=none -r="designated => $req" "$app"
    /usr/bin/codesign --verify --strict -R="$req" "$app"
else
    echo 'No signing identity. Using an ad hoc signature for development.' >&2
    /usr/bin/codesign --force --sign - "$app"
fi
/usr/bin/codesign --verify --strict --deep "$app"
