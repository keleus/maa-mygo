"""Prove the selected binary never falls back to a daily profile during a test."""
import json
import os
from pathlib import Path
import subprocess

from test_support import isolated_test

root = Path(__file__).resolve().parents[1]
binary = Path(os.getenv("MAA_MAC_BIN", root / "dist/MaaMyGO.app/Contents/MacOS/MaaMyGO")).resolve()
with isolated_test(runtime=False) as (folder, env):
    # A synthetic user home stands in for the normal Application Support folder.
    # Never use or open the actual user's profile, even for negative cases.
    fake_home = Path(env["HOME"]) / "Library/Application Support/MaaMac"
    fake_home.mkdir(parents=True)
    sentinel = fake_home / "settings.json"
    sentinel.write_bytes(b"test sentinel")

    def check(run_env, allowed):
        result = subprocess.run([binary, "--init"], cwd=folder, env=run_env, text=True,
                                capture_output=True, timeout=15)
        assert (result.returncode == 0) == allowed, (result.stdout, result.stderr)
        assert sentinel.read_bytes() == b"test sentinel"
        assert list(fake_home.iterdir()) == [sentinel]

    missing = env.copy()
    del missing["MAA_MAC_HOME"]
    check(missing, False)
    check({**env, "MAA_MAC_HOME": str(fake_home)}, False)
    local = folder / "settings.json"
    local.symlink_to(sentinel)
    check(env, False)
    local.unlink()
    marker = folder / ".maamac-test"
    marker.unlink()
    check(env, False)
    marker.touch(mode=0o600)
    check(env, True)
    assert json.loads(local.read_text())["onboarding"] == "welcome"
    assert (folder / "instance.lock").exists()

assert not folder.exists()
print("Test home guards and cleanup passed")
