"""Run the native UI harness without showing windows or borrowing the real profile."""
import json
import os
from pathlib import Path
import subprocess
import sys
from test_support import completion_adb, isolated_test

binary = Path(os.getenv("MAA_MAC_BIN", Path(__file__).resolve().parents[1] / "target/debug/maa-mac")).resolve()
suite = sys.argv[1]
with isolated_test(runtime=suite in ("full", "background", "copilot", "daily")) as (folder, env):
    (folder / "settings.json").write_text(json.dumps({"auto_resource": False, "auto_core": False}))
    (folder / ".ui-test").touch()
    if suite == "copilot":
        cache = folder / "copilot"
        cache.mkdir()
        stage = {"stage_name": "main_01-07", "doc": {"title": "一份作业", "details": "测试说明"},
                 "opers": [{"name": "芬", "skill": 1}], "actions": [{"type": "SpeedUp"}]}
        (cache / "17.json").write_text(json.dumps(stage))
        (cache / "18.json").write_text(json.dumps({**stage, "stage_name": "main_01-08", "difficulty": 3}))
        (cache / "s19.json").write_text(json.dumps({"name": "第一章", "copilot_ids": [17, 18]}))
        (cache / "20.json").write_text(json.dumps({**stage, "stage_name": "mem_12fce_1"}))
        (folder / "带 空格的作业.json").write_text(json.dumps(stage))
        (folder / "第二份.json").write_text(json.dumps({**stage, "stage_name": "main_01-09"}))
        env.update({"https_proxy": "http://127.0.0.1:1", "HTTPS_PROXY": "http://127.0.0.1:1",
                    "no_proxy": "", "NO_PROXY": ""})
    if suite in ("full", "background"):
        completion_adb(folder)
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
    if suite in ("full", "background"):
        calls = (folder / "commands").read_text()
        assert "fixture shell" in calls and "force-stop" not in calls and "emu kill" not in calls, calls
    if suite == "full":
        # Reopen the saved queue in a fresh, offline process after removing the source table.
        assert not (folder / "user/外部排班表.json").exists()
        check = subprocess.run([binary, "--verify"], cwd=folder, env=env,
                               text=True, capture_output=True, timeout=60)
        assert not check.returncode and "队列验证通过" in check.stdout, (check.stdout, check.stderr)
        assert (folder / "adb-commands").read_text().splitlines() == [
            "devices", "connect 127.0.0.1:6610", "devices"]
    print(f"Hidden native window and isolated {suite} checks passed")
