"""Run real queue workers against an isolated fake ADB. No host actions are sent."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import uuid

from test_support import completion_adb, isolated_test

root = Path(__file__).resolve().parents[1]
binary = Path(os.getenv("MAA_MAC_BIN", root / "target/debug/maa-mac")).resolve(strict=True)
marker = "@maamac:queue-completed"
custom = {"kind": "Custom", "enabled": True, "params": {"task_names": ["Stop"]}}
close = {"kind": "CloseDown", "enabled": True, "params": {}}


def run(mode, action, tasks, *, success=True, cancel=False):
    with isolated_test() as (folder, env):
        adb, commands = completion_adb(folder)
        runtime = json.loads((folder / "installation.json").read_text())["active"]
        profile = {"id": str(uuid.uuid4()), "name": "fixture", "timers": [], "tasks": tasks,
                   "device": {"touch": "adb", "client": "Bilibili", "adb": str(adb), "address": "fixture"},
                   "after_queue": action}
        request = {"runtime": runtime, "profile": profile, "mode": mode}
        # Keep stdin open; an EOF is itself a worker cancellation request.
        with (folder / "output").open("w+") as output, subprocess.Popen(
                [binary, "--worker"], cwd=folder, env=env, text=True, stdin=subprocess.PIPE,
                stdout=output, stderr=subprocess.STDOUT) as child:
            try:
                child.stdin.write(json.dumps(request) + "\n" + ("stop\n" if cancel else ""))
                child.stdin.flush()
                child.wait(timeout=40)
            finally:
                if child.poll() is None:
                    child.kill()
                    child.wait()
            output.seek(0)
            log = output.read()
        assert (child.returncode == 0) == success, (mode, action, child.returncode, log)
        return log, commands.read_text().splitlines()


def close_commands(commands):
    return [text for text in commands if "force-stop" in text]


if __name__ == "__main__":
    expected = ["-s fixture shell am force-stop com.hypergryph.arknights.bilibili"]
    log, calls = run("Queue", "close_game", [custom])
    assert close_commands(calls) == expected, (log, calls)
    assert log.index("执行完成 · 自定义任务") < log.index("已加入 · 关闭游戏"), log
    log, calls = run("Queue", "close_game", [custom, close])
    assert close_commands(calls) == expected and log.count("已加入 · 关闭游戏") == 1, (log, calls)
    for mode in ("Run", "Battle", "Verify", "Connect"):
        log, calls = run(mode, "close_game", [custom])
        assert not close_commands(calls) and marker not in log, (log, calls)
    for action in ("shutdown", "sleep", "close_emulator"):
        log, calls = run("Queue", action, [custom])
        assert log.splitlines().count(marker) == 1 and not close_commands(calls), (log, calls)
    for mode in ("Run", "Battle", "Verify"):
        log, calls = run(mode, "shutdown", [custom])
        assert marker not in log and not close_commands(calls), (log, calls)
    # This is a valid weekly schedule with nothing due on today's server day.
    later = (datetime.now(timezone.utc).weekday() + 3) % 7
    other_day = {**custom, "days": [day == later for day in range(7)]}
    log, calls = run("Queue", "shutdown", [other_day])
    assert marker not in log and not calls and "未连接设备" in log, (log, calls)
    # Invalid input and explicit cancellation must never request a host action.
    log, calls = run("Queue", "shutdown", [{**custom, "enabled": False}], success=False)
    assert marker not in log and not calls, (log, calls)
    # A connection and one accepted task do not mean the full queue succeeded.
    rejected = {**custom, "params": {"task_names": ["MaaMacMissingTaskForCompletionTest"]}}
    for action in ("close_game", "shutdown"):
        log, calls = run("Queue", action, [custom, rejected], success=False)
        assert "已加入 · 自定义任务" in log and "核心拒绝" in log, log
        assert marker not in log and not close_commands(calls), (log, calls)
    log, calls = run("Queue", "shutdown", [custom], cancel=True, success=False)
    assert marker not in log and not close_commands(calls), (log, calls)
    print("Isolated completion actions passed with simulated ADB")
