"""Shared isolated test session. The caller's MaaMac profile is never a fixture."""
from contextlib import contextmanager
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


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
