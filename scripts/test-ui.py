"""Run the native UI harness without showing windows or borrowing the real profile."""
import json
from pathlib import Path
import subprocess
import sys
from test_support import isolated_test

binary = Path(__file__).resolve().parents[1] / "target/debug/maa-mac"
suite = sys.argv[1]
with isolated_test(runtime=suite in ("full", "background")) as (folder, env):
    (folder / "settings.json").write_text(json.dumps({"auto_resource": False, "auto_core": False}))
    (folder / ".ui-test").touch()
    if suite == "full":
        instances = Path(env["HOME"]) / "Library/Application Support/BlueStacks_polar/instances"
        instances.mkdir(parents=True)
        (instances / "example.conf").write_text('bst.instance.example.status.adb_port="6610"')
        adb = folder / "test-adb"
        adb.write_text(r"""#!/bin/bash
set -eu
echo "$*" >> "$MAA_MAC_HOME/adb-commands"
case "$*" in
  devices)
    echo "List of devices attached"
    if [[ -f "$MAA_MAC_HOME/connected" ]]; then printf '127.0.0.1:6610\tdevice\n'; fi
    ;;
  'connect 127.0.0.1:6610')
    touch "$MAA_MAC_HOME/connected"
    echo "connected to 127.0.0.1:6610"
    ;;
  *) exit 15 ;;
esac
""")
        adb.chmod(0o700)
    env["MAA_MAC_SMOKE"] = suite
    subprocess.run([binary], cwd=folder, env=env, check=True, timeout=180)
    if not (folder / "passed").is_file():
        raise RuntimeError("Background UI checks did not complete")
    if suite == "full":
        # Reopen the saved queue in a fresh, offline process after removing the source table.
        assert not (folder / "user/外部排班表.json").exists()
        check = subprocess.run([binary, "--verify"], cwd=folder, env=env,
                               text=True, capture_output=True, timeout=60)
        assert not check.returncode and "队列验证通过" in check.stdout, (check.stdout, check.stderr)
        assert (folder / "adb-commands").read_text().splitlines() == [
            "devices", "connect 127.0.0.1:6610", "devices"]
    print(f"Hidden native window and isolated {suite} checks passed")
