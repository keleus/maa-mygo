"""Exercise the real MaaCore ABI with a local fake ADB, without opening the GUI."""
import json
import os
from pathlib import Path
import struct
import subprocess
from test_support import completion_adb, frame, isolated_test
import uuid

root = Path(__file__).resolve().parents[1]
binary = Path(os.getenv("MAA_MAC_BIN", root / "dist/MaaMyGO.app/Contents/MacOS/MaaMyGO")).resolve()


with isolated_test() as (folder, env):
    (folder / "fixture.png").write_bytes(frame())
    adb = folder / "fake-adb"
    adb.write_text(r"""#!/bin/bash
cd "$MAA_MAC_HOME" || exit 1
case "$*" in
    devices) printf 'List of devices attached\nfixture\tdevice\n';;
    *'shell echo '*) echo 11111111;;
    *'getprop ro.build.version.release'*) echo 13;;
    *'wm size'*) printf '1280\n720\n';;
    *'screencap -p'*) cat fixture.png;;
    *'input tap'*) echo "$*" >> taps;;
    *) exit 1;;
esac
""")
    adb.chmod(0o700)
    profile = {"id": str(uuid.uuid4()), "name": "fixture", "timers": [], "tasks": [],
               "device": {"touch": "adb", "adb": str(adb), "address": "fixture"}}
    settings = folder / "settings.json"
    original = json.dumps({"profiles": [profile]})
    settings.write_text(original)

    def run(commands):
        return subprocess.run([binary, "--control", "fixture"], cwd=folder, env=env, text=True,
                              input="".join(json.dumps(c) + "\n" for c in commands),
                              capture_output=True, timeout=45)

    # In an isolated process MaaCore assigns ids starting at 1.
    result = run([
        {"op": "screenshot", "path": "preview.png"},
        {"op": "screenshot", "path": "preview.bgr"},
        {"op": "click", "x": 341, "y": 245},
        {"op": "append", "kind": "Custom", "params": {"task_names": ["Stop"]}},
        {"op": "start"}, {"op": "wait"},
        {"op": "append", "kind": "Fight", "params": {"times": 4, "stage": "1-7"}},
        {"op": "set_params", "id": 2, "params": {"times": 3}},
        {"op": "start"},
        {"op": "set_params", "id": 2, "params": {"times": 1}},
        {"op": "stop"},
    ])
    assert result.returncode == 0, (result.stdout, result.stderr)
    replies = [json.loads(line[9:]) for line in result.stdout.splitlines() if line.startswith("@control ")]
    assert {"completed": True} in replies and replies.count({"updated": 2}) == 2, replies
    assert (folder / "preview.bgr").read_bytes() == b"\xa3\x58\x17" * (1280 * 720)
    assert (folder / "preview.png").read_bytes()[16:24] == struct.pack(">II", 1280, 720)
    result = run([{"op": "click", "x": 1280, "y": 0}, {"op": "click", "x": 1, "y": 1}])
    assert result.returncode > 0 and "点击位置超出" in result.stderr, result

    # In the private resource clone, start at the terminal. The plain fixture
    # has no annihilation entry, so the real core must skip without tapping.
    active = json.loads((folder / "installation.json").read_text())["active"]
    resource = folder / "runtime" / active["core"] / "resource"
    path = resource / "tasks/tasks.json"
    tasks = json.loads(path.read_text())
    tasks["StageBegin"] = {"algorithm": "JustReturn"}
    path.write_text(json.dumps(tasks, ensure_ascii=False))
    result = run([
        {"op": "append", "kind": "Fight", "params": {"stage": "Annihilation", "times": 1}},
        {"op": "append", "kind": "Custom", "params": {"task_names": ["Stop"]}},
        {"op": "start"}, {"op": "wait"},
    ])
    assert result.returncode == 0, (result.stdout, result.stderr)
    assert result.stdout.count("@maa 跳过 · 剿灭作战") == 1 and "未找到剿灭入口" in result.stdout, result.stdout
    assert "执行完成 · 理智作战" not in result.stdout and "合成玉已达上限" not in result.stdout, result.stdout
    assert "@maa 执行完成 · 自定义任务" in result.stdout, result.stdout
    assert (folder / "taps").read_text().splitlines() == ["-s fixture shell input tap 341 245"]
    assert settings.read_text() == original
    print("Control session passed with simulated ADB")


def check_bluestacks_capture(raw_available):
    # A valid but slower raw first frame must win over an inexpensive PNG.
    # A truncated frame must cause exactly one switch before tasks start.
    with isolated_test() as (folder, env):
        adb, commands = completion_adb(folder)
        raw = struct.pack("<IIII", 1280, 720, 1, 0)
        if raw_available:
            raw += b"\x17\x58\xa3\xff" * (1280 * 720)
        (folder / "fixture.raw").write_bytes(raw)
        profile = {"id": str(uuid.uuid4()), "name": "fixture", "timers": [], "tasks": [],
                   "device": {"touch": "adb", "adb": str(adb), "address": "fixture",
                              "launch": "/Applications/BlueStacks Desktop.app"}}
        (folder / "settings.json").write_text(json.dumps({"profiles": [profile]}))
        result = subprocess.run([binary, "--control", "fixture"], cwd=folder, env=env, text=True,
                                input='{"op":"screenshot","path":"preview.bgr"}\n',
                                capture_output=True, timeout=45)
        calls = commands.read_text()
        assert result.returncode == 0, (result.stdout, result.stderr, calls)
        assert (folder / "preview.bgr").read_bytes() == b"\xa3\x58\x17" * (1280 * 720)
        assert calls.count("screencap | nc") == (2 if raw_available else 1), calls
        assert calls.count("screencap -p") == (0 if raw_available else 2), calls
        assert ("蓝叠截图 · RawByNc" if raw_available else "回退到 PNG") in result.stdout, result.stdout
        assert not list(folder.glob(".capture-*"))
        print("BlueStacks capture passed", "RawByNc" if raw_available else "PNG fallback")


check_bluestacks_capture(True)
check_bluestacks_capture(False)
