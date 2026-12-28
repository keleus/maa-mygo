"""Exercise Fight callbacks on simulated ADB with inert tasks and no game input."""
import json
import os
from pathlib import Path
import subprocess
import uuid

from test_support import completion_adb, isolated_test

root = Path(__file__).resolve().parents[1]
binary = Path(os.getenv("MAA_MAC_BIN", root / "target/debug/maa-mac")).resolve()

with isolated_test() as (folder, env):
    active = json.loads((folder / "installation.json").read_text())["active"]
    adb, commands = completion_adb(folder)
    graph = folder / "runtime" / active["core"] / "resource/tasks/tasks.json"
    nodes = json.loads(graph.read_text())
    # This private graph emits a single StoneConfirm ProcessTask start without
    # performing the real action. A missing settlement must not create a win.
    for prefix in ("", "Fight@"):
        nodes[prefix + "LastOrCurBattleBegin"] = {"algorithm": "JustReturn"}
        nodes[prefix + "FightBegin"] = {"algorithm": "JustReturn", "next": ["StoneConfirm"]}
        nodes[prefix + "StoneConfirm"] = {"algorithm": "JustReturn"}
    graph.write_text(json.dumps(nodes, ensure_ascii=False))

    profile = {"id": str(uuid.uuid4()), "name": "日报", "timers": [],
               "device": {"touch": "adb", "adb": str(adb), "address": "fixture", "launch": ""},
               "tasks": [{"kind": "Fight", "enabled": True,
                          "params": {"stage": "", "times": 1, "stone": 1, "series": 1, "medicine": 0}}]}
    request = {"runtime": active, "profile": profile, "mode": "Run"}
    log = folder / "output"
    with log.open("w") as stream, subprocess.Popen(
            [binary, "--worker"], cwd=folder, env=env, text=True, stdin=subprocess.PIPE,
            stdout=stream, stderr=subprocess.STDOUT) as child:
        try:
            child.stdin.write(json.dumps(request) + "\n")
            child.stdin.flush()
            child.wait(timeout=45)
        finally:
            if child.poll() is None:
                child.kill()
                child.wait()
    reports = list((folder / "results" / profile["id"] / "DailyReport").glob("*.json"))
    assert child.returncode == 0 and len(reports) == 1, log.read_text()[-2000:]
    day = json.loads(reports[0].read_text())
    assert day["version"] == 1 and len(day["sessions"]) == 1
    row = day["sessions"][0]
    assert row["stonesUsed"] == 1 and row["times"] == row["rounds"] == row["sanity"] == 0, row
    assert row["endTime"] and not row["drops"] and "input " not in commands.read_text(), row
    print("MaaCore Fight chain, synthetic StoneConfirm and daily report passed with simulated ADB")
