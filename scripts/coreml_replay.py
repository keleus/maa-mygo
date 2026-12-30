"""Exercise an isolated installation through the client and a private ADB stub."""
from pathlib import Path
import shutil
import sys

from test_support import completion_adb, go_test, isolated_test

RULES = {"or-a", "or-b", "ep-b", "base-a", "base-b", "staff", "stage"}


def replay(snapshot, env, cache, *, samples=False, stress=False, webgpu=False):
    jobs = [("maacore", "TestIsolatedMaaCore", "fixture"), ("vision", "TestRecruitTiming", "recruit")]
    if samples or stress:
        sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "experiments/recognition"))
        import cv2
        from fixtures import public_frames
        frames = snapshot / "frames"
        frames.mkdir()
        if cache.get("MYGO_BENCH_ORT_R3"):
            import json
            version = json.loads((snapshot / "installation.json").read_bytes())["active"]["core"]
            shutil.copyfile(snapshot / "runtime" / version / "resource/ocr_compat/client_cn.png", frames / "client-cn.png")
        rows = []
        for row, pixels in public_frames(env, snapshot, None if stress else RULES):
            rows.append(row)
            if row["name"] in RULES:
                (frames / (row["name"] + ".png")).write_bytes(cv2.imencode(".png", pixels)[1].tobytes())
            if stress:
                (frames / (row["name"] + ".bgr")).write_bytes(pixels.tobytes())
            if row["name"] == "staff":
                (snapshot / "staff.bgr").write_bytes(pixels.tobytes())
        if stress:
            from replay import compare_stress
            compare_stress(snapshot, rows, "mac-only" if webgpu else "mac-only-cpu")
        jobs.extend([("maacore", "TestRecognitionRules", "recognition-rules"), ("rest", "TestClockTiming", "clocks")])
    for package, test, mode in jobs:
        with isolated_test(source=snapshot) as (home, child):
            _, commands = completion_adb(home)
            child.update(cache, MAA_MAC_CORE_TEST=mode, MYGO_BENCH_NATIVE_SKILL="1",
                         MYGO_BENCH_WEBGPU=str(int(webgpu)), MYGO_BENCH_CACHED="1")
            if mode == "recognition-rules":
                shutil.copytree(frames, home / "frames", ignore=shutil.ignore_patterns("*.bgr"))
            if mode == "clocks":
                shutil.copyfile(snapshot / "staff.bgr", home / "staff.bgr")
            log = go_test(package, test, child)
            adb = commands.read_text()
            if "input " in adb or (mode == "recognition-rules" and adb.count("screencap -p") < 13):
                raise RuntimeError("unexpected simulated controller traffic")
            for line in log.splitlines():
                if any(key in line for key in ("PASS:", "rules ", "median")):
                    print(line.strip(), flush=True)
