#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
if ! command -v cargo >/dev/null; then source "$HOME/.cargo/env"; fi
version=$(sed -n 's/^version = "\([^"]*\)".*/\1/p' Cargo.toml | head -1)
arch=$(rustc -vV | sed -n 's/^host: \([^-]*\)-.*/\1/p')
cargo build --locked --release
mkdir -p dist
stage=$(mktemp -d "$PWD/dist/.package.XXXXXX")
trap 'rm -rf "$stage"' EXIT
app="$stage/MaaMac.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$stage/MaaMac.iconset"
swift scripts/icon.swift "$stage/MaaMac.iconset"
iconutil -c icns "$stage/MaaMac.iconset" -o "$app/Contents/Resources/MaaMac.icns"
install -m 755 target/release/maa-mac "$app/Contents/MacOS/maa-mac"
cp LICENSE "$app/Contents/Resources/"
cp -R licenses "$app/Contents/Resources/"
python3 scripts/notices.py >"$app/Contents/Resources/THIRD-PARTY.txt"
cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>maa-mac</string>
<key>CFBundleIdentifier</key><string>local.maamac.desktop</string>
<key>CFBundleName</key><string>MaaMac</string>
<key>CFBundleDisplayName</key><string>MaaMac</string>
<key>CFBundleIconFile</key><string>MaaMac</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>CFBundleVersion</key><string>$version</string>
<key>CFBundleDevelopmentRegion</key><string>zh_CN</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSMinimumSystemVersion</key><string>14.0</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSLocalNetworkUsageDescription</key><string>连接你指定的模拟器或游戏设备。</string>
<key>NSScreenCaptureUsageDescription</key><string>使用 PlayCover 的系统截图模式识别游戏窗口。</string>
<key>NSAppleEventsUsageDescription</key><string>仅在你确认整队完成后关机时，请求系统事件执行关机。</string>
</dict></plist>
PLIST
plutil -lint "$app/Contents/Info.plist"
scripts/sign-app.sh "$app"
archive="MaaMac-v$version-macos-$arch.zip"
(cd "$stage" && /usr/bin/zip -qry "$archive" MaaMac.app)
if [[ -e dist/MaaMac.app ]]; then
    test "$(/usr/bin/plutil -extract CFBundleIdentifier raw -o - dist/MaaMac.app/Contents/Info.plist)" = local.maamac.desktop
    mv dist/MaaMac.app "$stage/previous.app"
fi
mv "$app" dist/
mv "$stage/$archive" dist/
(cd dist && shasum -a 256 "$archive" > "$archive.sha256" && cat "$archive.sha256")
