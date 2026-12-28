"""Exercise Copilot with real MaaCore, without connecting to a device or voting."""
import json
import os
from pathlib import Path
import subprocess
import uuid

from test_support import isolated_test

root = Path(__file__).resolve().parents[1]
binary = Path(os.getenv("MAA_MAC_BIN", root / "dist/MaaMyGO.app/Contents/MacOS/MaaMyGO")).resolve()


def task(kind, **params):
    return {"kind": kind, "enabled": True, "params": params}


with isolated_test() as (folder, env):
    active = json.loads((folder / "installation.json").read_text())["active"]
    layers = [folder / name / active[k] / "resource/copilot"
              for name, k in [("runtime", "core"), ("resources", "resource"), ("ota", "ota")]
              if active.get(k)]
    files = {f.relative_to(layer).as_posix(): json.loads(f.read_text(encoding="utf-8-sig"))
             for layer in layers for f in layer.rglob("*.json")}
    sss = [key for key, doc in files.items() if doc.get("type") == "SSS"]
    current = [key for key in sss if not key.startswith("old/")]
    old = [key for key in sss if key.startswith("old/")]
    assert current and old, (current, old)
    print(f"{active['core']} built-in operations: {len(files)}, SSS: {len(current)} current + {len(old)} archived", flush=True)
    cache = folder / "copilot"
    cache.mkdir()
    standard = next(v for v in files.values() if "actions" in v and v.get("type") != "SSS")
    (cache / "21.json").write_text(json.dumps({**standard, "difficulty": 3}))
    (cache / "22.json").write_text(json.dumps({"stage_name": "mem_12fce_1", "opers": [], "actions": []}))
    (cache / "s23.json").write_text(json.dumps({"name": "offline set", "copilot_ids": [21, 21]}))

    def verify(name, tasks, expected_error=None, *, roster=None):
        profile = {"id": str(uuid.uuid4()), "name": name, "device": {}, "timers": [], "tasks": tasks}
        if roster is not None:
            results = folder / "results" / profile["id"]
            results.mkdir(parents=True)
            (results / "OperBoxData.json").write_text(json.dumps(roster))
            (results / "OperBox.json").write_text('{"own_opers":[]}')
        path = folder / "settings.json"
        path.write_text(json.dumps({"profiles": [profile], "selected": 0, "auto_resource": False, "auto_core": False}))
        before = path.read_bytes()
        result = subprocess.run([binary, "--verify"], cwd=folder, env=env, text=True,
                                capture_output=True, timeout=180)
        out = result.stdout + result.stderr
        assert "连接设备 " not in out and "设备已连接" not in out and path.read_bytes() == before
        if expected_error is not None:
            assert result.returncode and expected_error in out, out[-2500:]
        else:
            assert not result.returncode and "队列验证通过" in out, out[-2500:]
        print(f"{name}: passed", flush=True)

    # A Windows export may have both a site ID and a modified local copy.
    # Remove the source files after import and verify only the private copies.
    win = folder / "windows/config"
    (win / "copilot").mkdir(parents=True)
    sample = [standard, files[current[0]], json.loads((cache / "22.json").read_text())]
    rows = []
    for i, data in enumerate(sample):
        file = win / f"copilot/{i}.json"
        file.write_text(json.dumps(data), encoding="utf-8-sig")
        rows.append({"Name": data["stage_name"], "FilePath": f"config\\copilot\\{i}.json",
                     "CopilotId": 800001 + i, "IsChecked": i == 0})
    config = win / "gui.new.json"
    config.write_text(json.dumps({"Current": "迁移", "Configurations": {
        "迁移": {"TaskQueue": [], "Copilot": {"TaskList": rows}}}}))
    result = subprocess.run([binary, "--import", config], cwd=folder, env=env, text=True,
                            capture_output=True, timeout=30)
    assert result.returncode == 0 and "已迁移 3 份作业" in result.stdout, result.stderr
    settings = json.loads((folder / "settings.json").read_text())
    copied = settings["profiles"][settings["selected"]]["copilot"]["items"]
    assert [e["kind"] for e in copied] == ["Normal", "Sss", "Paradox"]
    assert [e["checked"] for e in copied] == [True, False, False]
    for i, entry in enumerate(copied):
        (win / f"copilot/{i}.json").unlink()
        assert entry["filename"].startswith("local://") and entry["windows_id"] == 800001 + i
        assert not (cache / f"{800001 + i}.json").exists()
    verify("Windows file copies after source removal", [
        task(kind, filename=entry["filename"])
        for kind, entry in zip(("Copilot", "SSSCopilot", "ParadoxCopilot"), copied)
    ])

    verify("offline single, selected list, paradox, current and archived SSS", [
        task("Copilot", filename="prts://21", loop_times=2),
        task("Copilot", copilot_list=[{"filename": "maa://s23"},
             {"filename": "missing.json", "checked": False},
             {"filename": "21", "id": 6, "nav_name_override": "OF-1", "is_raid": False}],
             formation=True, formation_index=1, support_unit_usage=1, user_additional=[{"name": "芬", "skill": 1}]),
        task("ParadoxCopilot", filename="maa://22"),
        task("ParadoxCopilot", list=[{"filename": "prts://22", "id": 1}, {"filename": "22", "id": 3}]),
        task("SSSCopilot", filename="builtin://" + current[0], loop_times=2),
        task("SSSCopilot", filename="builtin://" + old[0], loop_times=1),
    ])
    verify("mixed active types rejected", [task("Copilot", copilot_list=["21", "22"])], "悖论")
    verify("standalone operation verification", [task("Copilot", filename="prts://s23")])
    verify("precheck error from MaaCore", [task("Copilot", filename="21", formation=True,
           user_additional=[{"name": "MAA-不存在的额外干员"}])], "额外干员名称无效")
    # A precheck must use the selected snapshot and enforce both mastery
    # and the requested module. An empty local recognition file is a decoy.
    (cache / "24.json").write_text(json.dumps({
        "stage_name": "main_01-07", "actions": [{"type": "SpeedUp"}],
        "opers": [{"name": "能天使", "skill": 3,
                   "requirements": {"elite": 2, "level": 40, "skill_level": 10, "module": 1}}]}))
    oper = {"id": "char_103_angel", "name": "能天使", "elite": 2, "level": 90, "own": True,
            "potential": 3, "rarity": 6, "mainSkillLevel": 7,
            "skills": [{"id": f"s{i}", "level": lv} for i, lv in enumerate([0, 0, 3], 1)],
            "equips": [{"id": "x", "type": "X", "level": 2}]}
    roster = {"source": "yituliu", "own_opers": [oper]}
    precheck = dict(formation=True, assist_operbox=True, use_imported_roster=True)
    single = task("Copilot", filename="24", **precheck)
    group = task("Copilot", copilot_list=[{"filename": "24", "id": 2}], **precheck)
    verify("missing imported training data", [single], "导入 Windows 干员名册")
    verify("mastery and module precheck", [single, group], roster=roster)
    oper["skills"][2]["level"] = 2
    verify("insufficient mastery", [single], "自动编队缺少干员 · 能天使", roster=roster)
    oper["skills"][2]["level"] = 3
    oper["equips"][0]["level"] = 0
    verify("missing module in list", [group], "自动编队缺少干员 · 能天使", roster=roster)
    verify("all bundled SSS operations", [task("SSSCopilot", filename="builtin://" + key)
                                         for key in sss])
