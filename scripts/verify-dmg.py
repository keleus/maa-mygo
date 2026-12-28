"""Verify an arm64 client disk image in an isolated, read-only mount on macOS."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys

from mygo_support import ROOT, bundle, verify_package
from test_support import isolated_test


def verify(image):
    checksum = Path(str(image) + ".sha256").read_text().split()
    with image.open("rb") as f:
        digest = hashlib.file_digest(f, "sha256").hexdigest()
    if checksum != [digest, image.name]:
        raise ValueError("Unexpected SHA-256 or disk image name")
    print(f"{image.name} · {digest}", flush=True)
    with isolated_test(runtime=False) as (home, env):
        def run(*args, **kwargs):
            return subprocess.run(args, check=True, cwd=home, env=env, timeout=90, **kwargs)

        run("hdiutil", "verify", "-quiet", image)
        mount = home / "volume"
        mount.mkdir()
        run("hdiutil", "attach", "-quiet", "-readonly", "-nobrowse", "-noautoopen",
            "-mountpoint", mount, image)
        try:
            app = mount / "MaaMyGO.app"
            run("codesign", "--verify", "--strict", "--deep", app)
            run(sys.executable, "-B", ROOT / "scripts/check-client-bundle.py", app)
            verify_package(app)
            info, binary = bundle(app)
            version = run(binary, "--version", capture_output=True, text=True).stdout.strip()
            if version != "MaaMyGO v" + info["CFBundleShortVersionString"]:
                raise ValueError(version)
            run(binary, "--init")
            settings = json.loads((home / "settings.json").read_text())
            if settings["version"] != 1 or (home / "installation.json").exists():
                raise ValueError("Client init unexpectedly modified the runtime")
            print(f"{version} · isolated startup passed")
        finally:
            run("hdiutil", "detach", "-quiet", mount)


if __name__ == "__main__":
    verify(Path(sys.argv[1]).resolve(strict=True))
