"""Offline Rust ↔ MyGo v1 CLI checks using only disposable synthetic homes.

Set MAA_MAC_RUST_BIN and MAA_MAC_BIN to override the two executables.
No GUI, actual shared library, network request or connected device is needed.
"""
from contextlib import contextmanager
from copy import deepcopy
import fcntl
from hashlib import sha256
import json
import os
from pathlib import Path
import subprocess
from uuid import UUID

from mygo_support import ROOT, client_binary
from test_support import isolated_test


RUST = Path(os.getenv("MAA_MAC_RUST_BIN", ROOT / "target/release/maa-mac")).resolve()


GO = client_binary()
PROFILE = "01234567-89ab-4cde-8fab-0123456789ab"
A = "11111111-1111-4111-8111-111111111111"
B = "22222222-2222-4222-8222-222222222222"
SECRET = "TEST_ONLY_PRIVATE_PUSH"
DAYS = [True, False, True, False, True, False, True]
REPORT = {"report_to_penguin", "report_to_yituliu", "penguin_id", "yituliu_id"}
MANIFEST = {
    "active": {"core": "v6.23.5-17-gab12cd3", "ci_run": 2**64 - 1,
               "base": "2026-12-26 12:00:00", "resource": "2026-12-28 08:00:00",
               "ota": "2026-12-28_08-30-00"},
    "previous": {"core": "v6.23.4", "base": "2026-12-20 12:00:00",
                 "resource": "2026-12-21 08:00:00", "ota": "2026-12-21_08-30-00"},
}


def dump(value):
    return (json.dumps(value, ensure_ascii=False, allow_nan=False) + "\n").encode()


def equal(actual, expected, path="settings"):
    """Check JSON types as well as values, reporting locations, never secrets."""
    assert type(actual) is type(expected), f"{path} changed JSON type"
    if isinstance(expected, dict):
        assert actual.keys() == expected.keys(), f"{path} fields changed: {actual.keys() ^ expected.keys()}"
        for key in expected:
            equal(actual[key], expected[key], f"{path}.{key}")
    elif isinstance(expected, list):
        assert len(actual) == len(expected), f"{path} length changed"
        for i, value in enumerate(expected):
            equal(actual[i], value, f"{path}[{i}]")
    else:
        assert actual == expected, f"{path} changed"


def seed_installation(folder, missing_core):
    (folder / "installation.json").write_bytes(dump(MANIFEST))
    for role, runtime in MANIFEST.items():
        for layer, key in [("runtime", "core"), ("resources", "resource"), ("ota", "ota")]:
            root = folder / layer / runtime[key]
            (root / "resource").mkdir(parents=True)
            (root / ".maa-managed").touch()
            (root / "resource/version.json").write_bytes(dump({"sentinel": [role, layer]}))
            if layer == "runtime" and not (role == "active" and missing_core):
                (root / "libMaaCore.dylib").write_bytes(b"non-loadable test sentinel " + role.encode())


def installation_snapshot(folder):
    paths = [folder / "installation.json"]
    for name in ("runtime", "resources", "ota"):
        root = folder / name
        paths.extend([root, *root.rglob("*")])
    return {path.relative_to(folder): (path.stat().st_ino, path.stat().st_mtime_ns,
                                      sha256(path.read_bytes()).digest() if path.is_file() else None)
            for path in paths}


@contextmanager
def home(*, missing_core=False):
    with isolated_test(runtime=False) as (folder, env):
        seed_installation(folder, missing_core)
        original = installation_snapshot(folder)

        def run(binary, *args, reject=False):
            result = subprocess.run([binary, *args], cwd=folder, env=env, stdin=subprocess.DEVNULL,
                                    capture_output=True, timeout=15)
            label = f"{binary.name} {args[0]}"
            assert SECRET.encode() not in result.stdout + result.stderr, f"{label} leaked a push target"
            assert installation_snapshot(folder) == original, f"{label} modified installed layers"
            assert result.returncode >= 0, f"{label} crashed ({result.returncode})"
            assert (result.returncode != 0) == reject, (
                label, result.returncode, result.stderr.decode(errors="replace")[:500])
            return result

        yield folder / "settings.json", run
    assert not folder.exists()


def init(path, run, binary):
    run(binary, "--init")
    raw = path.read_bytes()
    assert raw.endswith(b"\n") and raw.startswith(b"{\n  ")
    return json.loads(raw)


def version_fields(doc, modern):
    """Only these fields changed between the published and working v1 schemas."""
    out = deepcopy(doc)
    if modern:
        out.pop("app_repo", None)
        out.setdefault("auto_install_client", False)
        out.setdefault("update_lead_minutes", 5)
    else:
        out.pop("auto_install_client", None)
        out.pop("update_lead_minutes", None)
        out.setdefault("app_repo", "")
    return out


def check_id(value):
    uuid = UUID(value)
    assert str(uuid) == value and uuid.version == 4


def defaults():
    fresh = []
    for binary in (RUST, GO):
        with home() as (path, run):
            doc = init(path, run, binary)
            assert doc["version"] == 1 and doc["auto_client"] is True
            assert doc["prevent_sleep"] is True and doc["update_hours"] == 6
            profile, = doc["profiles"]
            ids = [row.pop("id") for row in [profile, *profile["tasks"]]]
            assert len(set(ids)) == len(ids)
            for value in ids:
                check_id(value)
            fresh.append(doc)
    rust, go = fresh
    modern = "auto_install_client" in rust
    assert ("update_lead_minutes" in rust) == modern and ("app_repo" in rust) != modern
    assert go["auto_install_client"] is False and go["update_lead_minutes"] == 5
    equal(go, version_fields(rust, True), "defaults")
    return modern, go["profiles"][0]["device"]["adb"]


def fixture():
    def clock(hour, **extra):
        return {"time": f"{hour:02}:00", "days": DAYS, "enabled": True, **extra}

    return {
        "version": 1, "selected": 0, "onboarding": "complete", "core_channel": "stable",
        "auto_resource": False, "auto_core": True, "auto_client": True, "auto_install_client": True,
        "update_hours": 168, "update_lead_minutes": 0, "prevent_sleep": False, "dark": True,
        "menu_bar": True, "app_repo": "fixture/old", "profiles": [{
            "id": PROFILE, "name": "日常 <中文>&",
            "device": {"client": "YoStarJP", "adb": "/测试/adb", "launch": "/测试/模拟器.app",
                       "wait_seconds": 0, "pause": True, "gzip": True, "launch_hidden": True},
            "tasks": [
                {"id": A, "kind": "Fight", "name": "同名理智作战", "enabled": True, "days": DAYS,
                 "params": {"stage": "1-7", "times": 3, "report_to_penguin": True,
                            "penguin_id": "fixture-penguin", "report_to_yituliu": True,
                            "yituliu_id": "fixture-yituliu",
                            "future": {"rows": [2**64 - 1, -(2**63), 2**53 + 1, None, False, "<>&"]}}},
                {"id": B, "kind": "Fight", "name": "同名理智作战", "enabled": False,
                 "params": {"stage": "CE-6", "times": 9, "unknown": [{"数值": 2**53 + 3}]}},
            ],
            "timers": [clock(7), clock(8, task_ids=None), clock(9, task_ids=[]),
                       clock(10, task_ids=[A], once=True, last="2024-02-29"),
                       clock(11, task_ids=[B, A, A])],
            "push": {"bark": {"enabled": True, "target": SECRET},
                     "webhook": {"enabled": False, "target": SECRET}},
            "after_queue": ["sleep", "close_emulator", "close_game", "sleep"],
            "scheduled_power": True, "scheduled_start": "interrupt", "notify": True,
            "back_home": True, "reminder_minutes": 120, "run_limit_minutes": 10080,
        }],
    }


def check_round_trip(modern):
    for first, second in ((RUST, GO), (GO, RUST)):
        with home() as (path, run):
            source = fixture()
            path.write_bytes(dump(source))
            doc = init(path, run, first)
            profile, = doc["profiles"]
            original = source["profiles"][0]
            equal({k: v for k, v in doc.items() if k != "profiles"},
                  {k: v for k, v in version_fields(source, first == GO or modern).items()
                   if k != "profiles"})
            assert profile["id"] == PROFILE and profile["name"] == original["name"]
            assert profile["after_queue"] == ["close_game", "close_emulator", "sleep"]
            equal(profile["push"], original["push"], "push")
            original["tasks"][1]["days"] = [True] * 7
            equal(profile["tasks"], original["tasks"], "tasks")
            timers = profile["timers"]
            assert len(timers) == 5 and all("id" not in t for t in timers)
            assert all("task_ids" not in t for t in timers[:2])
            equal([t["task_ids"] for t in timers[2:]], [[], [A], [A, B]], "timer scopes")
            assert timers[3]["once"] is True and timers[3]["last"] == "2024-02-29"
            assert timers[0]["last"] is None and timers[0]["once"] is False
            for binary in (second, first):
                expected = version_fields(doc, binary == GO or modern)
                doc = init(path, run, binary)
                equal(doc, expected)
                assert b"<" in path.read_bytes() and b"&" in path.read_bytes()
                before = path.read_bytes()
                equal(json.loads(run(GO, "--runtime").stdout), MANIFEST, "installation")
                assert path.read_bytes() == before, "--runtime rewrote settings"

        with home() as (path, run):
            old = fixture()
            profile = old["profiles"][0]
            del profile["tasks"][1]["id"]
            profile["timers"].pop()
            old.pop("auto_install_client")
            old.pop("update_lead_minutes")
            path.write_bytes(dump(old))
            doc = init(path, run, first)
            task = doc["profiles"][0]["tasks"][1]
            check_id(task["id"])
            assert task["days"] == [True] * 7
            for binary in (second, first):
                expected = version_fields(doc, binary == GO or modern)
                doc = init(path, run, binary)
                equal(doc, expected)
                if binary == GO:
                    assert doc["auto_install_client"] is False and doc["update_lead_minutes"] == 5


def check_rejections(modern):
    cases = {
        "truncated": b'{"profiles":', "BOM": b"\xef\xbb\xbf{}", "extra JSON": b"{} {}",
        "UTF-8": b'{"onboarding":"\xff"}', "duplicate field": b'{"dark":true,"dark":false}',
        "version": b'{"version":2}', "fraction": b'{"version":1.0}', "selected": b'{"selected":1}',
        "channel": b'{"core_channel":"Stable"}', "null": b'{"profiles":null}',
        "bad hours": b'{"update_hours":169}', "overflow": b'{"update_hours":4294967297}',
    }
    if modern:
        cases["update lead"] = b'{"update_lead_minutes":61}'
    for field, value in [("name", None), ("device", None), ("scheduled_start", "Queue"),
                         ("after_queue", ["sleep", "shutdown"]), ("push", {"Bark": {}}),
                         ("tasks", None), ("timers", None)]:
        doc = fixture()
        doc["profiles"][0][field] = value
        cases[field] = dump(doc)
    for group, field, value in [("tasks", "id", B), ("tasks", "enabled", None),
                                ("tasks", "params", []), ("tasks", "days", DAYS[:-1]),
                                ("timers", "days", DAYS + [True]), ("timers", "time", "8:00"),
                                ("timers", "last", "2025-02-29"), ("timers", "task_ids", ["bad"])]:
        doc = fixture()
        doc["profiles"][0][group][0][field] = value
        cases[f"{group}.{field}"] = dump(doc)
    for name, data in cases.items():
        with home() as (path, run):
            path.write_bytes(data)
            for binary in (RUST, GO):
                run(binary, "--init", reject=True)
                assert path.read_bytes() == data, f"{binary.name} replaced rejected {name}"
    return len(cases)


def check_lock():
    with home() as (path, run):
        path.write_bytes(dump(fixture()))
        lock = path.parent / "instance.lock"
        with lock.open("wb") as handle:
            fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
            for binary in (RUST, GO):
                original = path.read_bytes()
                result = run(binary, "--init", reject=True)
                assert "已有实例" in result.stderr.decode(), "unexpected lock error"
                assert path.read_bytes() == original and lock.stat().st_ino == os.fstat(handle.fileno()).st_ino
        for binary in (GO, RUST):
            init(path, run, binary)


def check_transfer(modern, default_adb):
    with home() as (path, run):
        path.write_bytes(dump(fixture()))
        initial = init(path, run, GO)
        before = path.read_bytes()
        profile, = initial["profiles"]
        public = deepcopy(profile)
        del public["push"]
        equal(json.loads(run(GO, "--export").stdout), public, "export")
        assert path.read_bytes() == before
        source = path.parent / "导入配置.json"
        invalid = deepcopy(profile)
        invalid["tasks"][0]["id"] = B
        source.write_bytes(dump(invalid))
        run(GO, "--import", source, reject=True)
        assert path.read_bytes() == before
        foreign = deepcopy(initial)
        foreign.update(dark=False, auto_install_client=False, core_channel="alpha")
        source.write_bytes(b"\xef\xbb\xbf" + dump(foreign))
        run(GO, "--import", source)
        saved = json.loads(path.read_bytes())
        original, imported = saved["profiles"]
        equal(original, profile, "original")
        equal({**saved, "profiles": [original], "selected": 0}, initial)
        assert saved["selected"] == 1 and imported["name"] == profile["name"] + " 2"
        ids = [imported["id"], *(t["id"] for t in imported["tasks"])]
        assert len(set(ids + [PROFILE, A, B])) == 6
        for value in ids:
            check_id(value)
        expected = deepcopy(public)
        expected.update(id=ids[0], name=imported["name"], after_queue="none", scheduled_power=False)
        expected["device"].update(adb=default_adb, launch="")
        remap = {A: ids[1], B: ids[2]}
        for task in expected["tasks"]:
            task["id"] = remap[task["id"]]
            task["params"] = {k: v for k, v in task["params"].items() if k not in REPORT}
        for timer in expected["timers"]:
            timer.update(enabled=False, last=None)
            if "task_ids" in timer:
                timer["task_ids"] = sorted(remap[value] for value in timer["task_ids"])
        equal(imported, expected, "import")
        equal(json.loads(run(GO, "--export", profile["name"]).stdout), public, "named export")
        equal(init(path, run, RUST), version_fields(saved, modern), "Rust after Go import")


def main():
    for path in (RUST, GO):
        if not path.is_file() or not os.access(path, os.X_OK):
            raise SystemExit(f"Missing executable: {path}")
    if RUST.samefile(GO):
        raise SystemExit("Choose separate Rust and MyGo executables")
    modern, adb = defaults()
    check_round_trip(modern)
    count = check_rejections(modern)
    check_lock()
    check_transfer(modern, adb)
    with home(missing_core=True) as (path, run):
        init(path, run, GO)
        run(GO, "--runtime", reject=True)  # Must not fall back to the previous build.
    baseline = "current" if modern else "v0.3.5"
    print(f"Rust ({baseline}) ↔ MyGo v1 passed: both directions, {count} rejection cases, "
          "flock, import/export and unchanged synthetic Alpha installation")


if __name__ == "__main__":
    main()
