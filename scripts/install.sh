#!/bin/bash
# Install only builds signed by the same pinned local identity.
# By default the app must be closed. --keep-open retains the complete old bundle.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $# -gt 1 || ( $# -eq 1 && ${1:-} != --keep-open ) ]]; then
    echo "Usage: $0 [--keep-open]" >&2
    exit 2
fi
app="$PWD/dist/MaaMyGO.app"
target="/Applications/MaaMyGO.app"
pin="$HOME/Library/Application Support/MaaMacSigning/identity.sha1"
[[ -f "$pin" ]] || { echo "Run scripts/sign-local.sh and scripts/package.sh first." >&2; exit 1; }
cert=$(cat "$pin")
[[ "$cert" =~ ^[0-9A-F]{40}$ ]]
req="identifier \"local.maamac.desktop\" and certificate leaf = H\"$cert\""
check_bundle() {
    test "$(/usr/bin/plutil -extract CFBundleIdentifier raw -o - "$1/Contents/Info.plist")" = local.maamac.desktop || return 1
    /usr/bin/codesign --verify --strict --deep "$1" || return 1
    /usr/bin/codesign --verify --strict -R="$req" "$1" || return 1
    /usr/bin/codesign -d -r- "$1" 2>&1 | grep -iFxq "designated => $req"
}
check_bundle "$app"
if [[ -L "$target" ]]; then echo "Destination is a symbolic link. Installation stopped." >&2; exit 1; fi
if [[ -e "$target" ]]; then
    check_bundle "$target"
    if /usr/bin/pgrep -f '^/Applications/MaaMyGO[.]app/Contents/MacOS/MaaMyGO( |$)' >/dev/null; then
        if [[ "${1:-}" != --keep-open ]]; then
            echo "Please quit the installed MaaMyGO before replacing it." >&2
            exit 1
        fi
        if /usr/bin/pgrep -f '^/Applications/MaaMyGO[.]app/Contents/MacOS/MaaMyGO ' >/dev/null; then
            echo "A MaaMyGO worker or command is active. Please wait until it finishes." >&2
            exit 1
        fi
        # No in-place writes, quit events or deferred installers. The running
        # process keeps its original executable and resources on the same volume.
        retained=$(mktemp -d "$PWD/dist/.MaaMyGO-retained.XXXXXXXX")
        replacement="$retained/MaaMyGO.app"
        /usr/bin/ditto "$app" "$replacement"
        check_bundle "$replacement"
        cmp "$app/Contents/MacOS/MaaMyGO" "$replacement/Contents/MacOS/MaaMyGO"
        swap_bundles() {
            /usr/bin/python3 - "$target" "$replacement" <<'SWAP'
import ctypes
import os
import sys
paths = [os.fsencode(p) for p in sys.argv[1:]]
if any(os.path.islink(p) or not os.path.isdir(p) for p in paths):
    raise SystemExit("Installation requires two application directories")
swap = ctypes.CDLL(None, use_errno=True).renamex_np
swap.argtypes = [ctypes.c_char_p, ctypes.c_char_p, ctypes.c_uint]
swap.restype = ctypes.c_int
if swap(*paths, 0x00000002) != 0:  # RENAME_SWAP
    err = ctypes.get_errno()
    raise OSError(err, os.strerror(err))
SWAP
        }
        check_bundle "$target"
        swap_bundles
        if ! check_bundle "$target" || ! cmp "$app/Contents/MacOS/MaaMyGO" "$target/Contents/MacOS/MaaMyGO"; then
            swap_bundles
            exit 1
        fi
        echo "Installed $target for next launch. Kept the running bundle at $replacement"
        exit 0
    fi
fi
stage=$(mktemp -d "/Applications/.MaaMyGO-install.XXXXXXXX")
cleanup() {
    if [[ -e "$stage/previous.app" ]]; then
        if [[ ! -e "$target" ]]; then
            mv "$stage/previous.app" "$target"
        else
            echo "The previous copy is retained in $stage" >&2
            return
        fi
    fi
    rm -rf "$stage"
}
trap cleanup EXIT
/usr/bin/ditto "$app" "$stage/MaaMyGO.app"
check_bundle "$stage/MaaMyGO.app"
cmp "$app/Contents/MacOS/MaaMyGO" "$stage/MaaMyGO.app/Contents/MacOS/MaaMyGO"
if [[ -e "$target" ]]; then mv "$target" "$stage/previous.app"; fi
mv "$stage/MaaMyGO.app" "$target"
if ! check_bundle "$target"; then
    mv "$target" "$stage/rejected.app"
    exit 1
fi
if [[ -d "$stage/previous.app" ]]; then rm -rf "$stage/previous.app"; fi
echo "Installed $target"
