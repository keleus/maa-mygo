"""Exercise the Go queue worker protocol with an isolated fake ADB.

The worker receives the same locked file description as its parent on fd 3.
No host completion action is executed by this test process.
"""

import fcntl
import json
import os
from pathlib import Path
import subprocess
import uuid

from test_support import completion_adb, isolated_test


ROOT = Path(__file__).resolve().parents[1]
BINARY = Path(
    os.getenv("MAA_MAC_BIN", ROOT / "dist/MaaMyGO.app/Contents/MacOS/MaaMyGO")
).resolve(strict=True)
COMPLETED = "@maamac:worker-completed"
SKIPPED = "@maamac:worker-skipped"
ERROR = "@maamac:error:"


def custom(name="Stop", *, enabled=True):
    return {
        "kind": "Custom",
        "enabled": enabled,
        "params": {"task_names": [name]},
    }


def close_down():
    return {"kind": "CloseDown", "enabled": True, "params": {}}


def run_worker(case, tasks, *, action="shutdown", mode="Queue", cancel=False):
    """Run one worker in a fresh test home and return exit status, log and ADB calls."""
    assert mode in {"Verify", "Connect", "Run", "Queue", "Scheduled", "LaunchGame", "CloseGame", "Rest"}
    with isolated_test() as (folder, base_env):
        adb, commands = completion_adb(folder)
        runtime = json.loads((folder / "installation.json").read_text())["active"]
        profile = {
            "id": str(uuid.uuid4()),
            "name": "completion-" + case,
            "timers": [],
            "tasks": tasks,
            "device": {
                "touch": "adb",
                "client": "Bilibili",
                "adb": str(adb),
                "address": "fixture",
                "launch": "",
            },
            "after_queue": action,
            "scheduled_power": False,
        }
        request = {"runtime": runtime, "profile": profile, "mode": mode}
        output_path = folder / "worker-output"
        lock_path = folder / "instance.lock"

        # InheritedLock requires fd 3 to be a duplicate of the parent's locked
        # open file description. Opening a second lock file in the child would
        # correctly fail its non-blocking flock check.
        with lock_path.open("a+b", buffering=0) as lock:
            fcntl.flock(lock.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            env = {**base_env, "MAA_MAC_WORKER_LOCK": "3"}

            def inherit_lock_on_fd3():
                if lock.fileno() != 3:
                    os.dup2(lock.fileno(), 3)
                    os.close(lock.fileno())
                os.set_inheritable(3, True)

            with output_path.open("w+") as output, subprocess.Popen(
                [BINARY, "--worker"],
                cwd=folder,
                env=env,
                text=True,
                stdin=subprocess.PIPE,
                stdout=output,
                stderr=subprocess.STDOUT,
                # macOS system Python can already hold fd 3. Preserve the
                # destination when subprocess closes fds after preexec_fn.
                pass_fds=tuple(sorted({3, lock.fileno()})),
                preexec_fn=inherit_lock_on_fd3,
            ) as child:
                try:
                    child.stdin.write(json.dumps(request) + "\n")
                    if cancel:
                        child.stdin.write("stop\n")
                    child.stdin.flush()
                    child.wait(timeout=45)
                finally:
                    if child.poll() is None:
                        child.kill()
                        child.wait()
                output.seek(0)
                log = output.read()
                returncode = child.returncode

        calls = commands.read_text().splitlines()
        return returncode, log, calls


def close_commands(commands):
    return [line for line in commands if "force-stop" in line]


def assert_status(log, *, completed=0, skipped=0, errors=0):
    lines = log.splitlines()
    assert lines.count(COMPLETED) == completed, log
    assert lines.count(SKIPPED) == skipped, log
    assert sum(line.startswith(ERROR) for line in lines) == errors, log


def check_completed():
    code, log, calls = run_worker("completed", [custom()])
    assert code == 0, (code, log)
    assert_status(log, completed=1)
    assert not close_commands(calls), calls
    assert "已加入 · 自定义任务" in log, log


def check_skipped():
    code, log, calls = run_worker("skipped", [custom(enabled=False)])
    assert code == 0, (code, log)
    assert_status(log, skipped=1)
    assert not calls, calls
    assert "未连接设备" in log, log


def check_cancelled():
    code, log, calls = run_worker("cancelled", [custom()], cancel=True)
    assert code != 0, (code, log)
    assert_status(log, errors=1)
    assert COMPLETED not in log and SKIPPED not in log, log
    assert not close_commands(calls), calls


def check_error():
    missing = "MaaMacMissingTaskForCompletionTest"
    code, log, calls = run_worker("error", [custom(), custom(missing)])
    assert code != 0, (code, log)
    assert_status(log, errors=1)
    assert COMPLETED not in log and SKIPPED not in log, log
    assert not close_commands(calls), calls


def check_close_game():
    expected = ["-s fixture shell am force-stop com.hypergryph.arknights.bilibili"]
    code, log, calls = run_worker("deadline-close", [], mode="CloseGame", action="none")
    assert code == 0, (code, log)
    assert_status(log, completed=1)
    assert close_commands(calls) == expected, (log, calls)
    for case, tasks in (
        ("close-game", [custom()]),
        ("close-game-already-present", [custom(), close_down()]),
    ):
        code, log, calls = run_worker(case, tasks, action="close_game")
        assert code == 0, (case, code, log)
        assert_status(log, completed=1)
        assert close_commands(calls) == expected, (case, log, calls)
        assert log.count("已加入 · 关闭游戏") == 1, log
        assert log.index("已加入 · 自定义任务") < log.index("已加入 · 关闭游戏"), log
        assert log.index("已加入 · 关闭游戏") < log.index(COMPLETED), log


if __name__ == "__main__":
    check_completed()
    check_skipped()
    check_cancelled()
    check_error()
    check_close_game()
    print("Go worker completion protocol passed with inherited fd 3 and simulated ADB")
