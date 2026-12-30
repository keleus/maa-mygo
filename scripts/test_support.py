"""Shared isolated test session. The caller's MaaMac profile is never a fixture."""
from contextlib import contextmanager
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile
import zlib


def frame():
    """A solid 1280×720 PNG for simulated ADB devices."""
    def chunk(kind, data):
        return (struct.pack(">I", len(data)) + kind + data
                + struct.pack(">I", zlib.crc32(kind + data)))

    header = struct.pack(">IIBBBBB", 1280, 720, 8, 2, 0, 0, 0)
    pixels = (b"\0" + b"\x17\x58\xa3" * 1280) * 720
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header)
            + chunk(b"IDAT", zlib.compress(pixels)) + chunk(b"IEND", b""))


def completion_adb(folder):
    """A private ADB endpoint. Only the isolated skill replay opts into recording taps."""
    (folder / "fixture.png").write_bytes(frame())
    commands = folder / "commands"
    commands.touch()
    adb = folder / "fake-adb"
    adb.write_text(r"""#!/bin/bash
set -eu
cd "$MAA_MAC_HOME"
test -f .maamac-test
if test -f .record-skill-taps && [[ "$*" =~ ^-s\ fixture\ shell\ input\ tap\ [0-9]+\ [0-9]+$ ]]; then
  echo "$*" >> intercepted-taps
  exit 0
fi
echo "$*" >> commands
case "$*" in
  devices) printf 'List of devices attached\nfixture\tdevice\n';;
  *'shell echo '*) echo 11111111;;
  *'getprop ro.build.version.release'*) echo 13;;
  *'wm size'*) printf '1280\n720\n';;
  *'screencap | nc '*)
    test -f fixture.raw
    args="$*"
    python3 -c 'import socket, sys, time
time.sleep(0.1)
with socket.create_connection(("127.0.0.1", int(sys.argv[1])), timeout=3) as s:
    s.sendall(open("fixture.raw", "rb").read())' "${args##* }";;
  *'screencap -p'*) cat fixture.png;;
  '-s fixture shell am force-stop com.hypergryph.arknights.bilibili') exit 0;;
  *) exit 1;;
esac
""")
    adb.chmod(0o700)
    return adb, commands


def fixture_source():
    override = os.getenv("MAA_MAC_FIXTURES") or os.getenv("MAA_MAC_HOME")
    return (Path(override) if override else
            Path.home() / "Library/Application Support/MaaMac").resolve()


def clone_runtime(source, folder):
    manifest = json.loads((source / "installation.json").read_text())
    active = manifest["active"]
    for name, key in [("runtime", "core"), ("resources", "resource"), ("ota", "ota")]:
        version = active.get(key)
        if not version:
            continue
        if Path(version).name != version or version in (".", ".."):
            raise ValueError("Invalid fixture layer name")
        origin = (source / name / version).resolve(strict=True)
        destination = folder / name / version
        destination.parent.mkdir()
        # Use APFS copy-on-write clones on the same volume. Never symlink or
        # hardlink a writable test layer back to the source.
        result = subprocess.run(["/bin/cp", "-cRL", origin, destination],
                                capture_output=True)
        if result.returncode:
            shutil.copytree(origin, destination, dirs_exist_ok=True)
    (folder / "installation.json").write_text(json.dumps({"active": active, "previous": None}))


@contextmanager
def isolated_test(runtime=True, source=None):
    """Create a private MaaMac data directory and a private macOS user home."""
    with tempfile.TemporaryDirectory(prefix="maamac-test-") as tmp:
        folder = Path(tmp).resolve()
        user = folder / "user"
        user.mkdir(mode=0o700)
        (folder / ".maamac-test").touch(mode=0o600)
        if runtime:
            clone_runtime(source or fixture_source(), folder)
        env = {**os.environ, "MAA_MAC_HOME": str(folder), "MAA_MAC_TEST": "1",
               "HOME": str(user), "CFFIXED_USER_HOME": str(user)}
        env.pop("MAA_MAC_SMOKE", None)
        yield folder, env


def go_test(package, test, env, timeout=180):
    process = subprocess.run(["go", "test", "-tags=mygo_nowebview,maacore_integration",
                              "-count=1", "-run", f"^{test}$", "-v", "./internal/" + package],
                             cwd=Path(__file__).resolve().parents[1], env=env, timeout=timeout, text=True,
                             stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if process.returncode or f"--- PASS: {test}" not in process.stdout:
        raise RuntimeError(process.stdout[-2400:])
    return process.stdout
