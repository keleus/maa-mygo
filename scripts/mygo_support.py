"""Paths and cross-platform checks for the standalone app."""
import json
import os
from pathlib import Path
import plistlib
import struct
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
APP = ROOT / "dist/MaaMyGO.app"


def bundle(app):
    with (app / "Contents/Info.plist").open("rb") as f:
        plist = plistlib.load(f)
    name = plist.get("CFBundleExecutable")
    if not isinstance(name, str) or name in ("", ".", "..") or Path(name).name != name:
        raise ValueError("Invalid CFBundleExecutable")
    if plist.get("CFBundleIdentifier") != "local.maamac.desktop":
        raise ValueError("Unexpected bundle identifier")
    return plist, app / "Contents/MacOS" / name


def client_binary():
    if override := os.getenv("MAA_MAC_BIN"):
        return Path(override).resolve()
    if not (APP / "Contents/Info.plist").is_file():
        raise SystemExit("请先在项目根目录运行 scripts/package.sh")
    return bundle(APP)[1]


def verify_package(app):
    plist, binary = bundle(app)
    config = json.loads((ROOT / "mygo.json").read_text())
    if (plist.get("CFBundleShortVersionString") != config["version"]
            or binary.name != "MaaMyGO" or plist.get("CFBundleName") != config["name"]):
        raise ValueError("Unexpected client version or executable name")
    if plist.get("LSMinimumSystemVersion") != "14.0":
        raise ValueError("Unexpected minimum macOS version")
    if not os.access(binary, os.X_OK):
        raise ValueError("MaaMyGO is not executable")
    with binary.open("rb") as f:
        if f.read(8) != struct.pack("<II", 0xfeedfacf, 0x0100000c):
            raise ValueError("Expected a single arm64 Mach-O")
    info = subprocess.check_output(["go", "version", "-m", binary], text=True)
    for required in ("CGO_ENABLED=0", "GOOS=darwin", "GOARCH=arm64", "mygo_nowebview"):
        if required not in info:
            raise ValueError(f"Missing {required} in Go build information")
    for source in (ROOT / "LICENSE", ROOT / "assets/mygo/THIRD-PARTY.txt"):
        if (app / "Contents/Resources" / source.name).read_bytes() != source.read_bytes():
            raise ValueError(f"Missing or changed notice {source.name}")
    print(f"MaaMyGO arm64 verified · {binary.stat().st_size:,} bytes · CGO_ENABLED=0")


if __name__ == "__main__":
    verify_package(Path(sys.argv[1]))
