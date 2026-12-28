#!/bin/bash
# Build only the desktop client. No core, local settings or signing key is an input.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $# -eq 0 || ( $# -eq 1 && $1 == --prepare ) ]] || { echo "Usage: $0 [--prepare]" >&2; exit 2; }
unset GOOS GOARCH MYGO_INSPECTOR
export CGO_ENABLED=0
export GOFLAGS="${GOFLAGS:-} -tags=mygo_nowebview -trimpath"
go tool mygo build -platform darwin/arm64 -skip-dmg -skip-notarize -sign -
mkdir -p dist
stage=$(mktemp -d "$PWD/dist/.package.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
app="$stage/MaaMyGO.app"
cp -RP build/maa-mygo/darwin-arm64/MaaMyGO.app "$app"
case "$(uname -s)" in
  Darwin)
    if [[ ${1:-} != --prepare && ( -n ${MAAMAC_SIGN_IDENTITY:-} || -f "$HOME/Library/Application Support/MaaMacSigning/identity.sha1" ) ]]; then
        scripts/sign-app.sh "$app"
    fi
    /usr/bin/codesign --verify --strict --deep "$app"
    ;;
  Linux)
    # A Go linker signature only covers the executable. Seal the whole bundle
    # for CI. This is an ad hoc build, never a signed public release.
    if [[ ${1:-} != --prepare ]]; then
        command -v rcodesign >/dev/null || { echo "请安装 rcodesign 或运行 scripts/ci-signing-tool.sh" >&2; exit 1; }
        rcodesign sign --timestamp-url none "$app"
    fi
    ;;
  *) echo "请在 Linux 或 macOS 构建" >&2; exit 1 ;;
esac
python3 -B scripts/check-client-bundle.py "$app"
python3 -B scripts/mygo_support.py "$app"
if [[ -e dist/MaaMyGO.app || -L dist/MaaMyGO.app ]]; then
    python3 -B - <<'PY'
import plistlib
from pathlib import Path
app = Path("dist/MaaMyGO.app")
if app.is_symlink() or plistlib.loads((app / "Contents/Info.plist").read_bytes()).get("CFBundleIdentifier") != "local.maamac.desktop":
    raise SystemExit("已有客户端目录无效，未覆盖")
PY
    mv dist/MaaMyGO.app "$stage/old.app"
fi
if ! mv "$app" dist/; then
    if [[ -e "$stage/old.app" ]]; then mv "$stage/old.app" dist/MaaMyGO.app; fi
    exit 1
fi
echo "已生成 dist/MaaMyGO.app"
