"""Isolate each replay backend and compare battle decisions on identical images."""
import json
from pathlib import Path
import subprocess
import sys

from test_support import isolated_test
from fixtures import stress_scenes, stress_skills
from report import battle, skill_diff

EXPERIMENT = Path(__file__).resolve().parent


def worker(home, env, mode, count, timeout):
    env["TMPDIR"] = str(home)
    process = subprocess.run([sys.executable, "-B", EXPERIMENT / "worker.py", mode, str(count)],
                             env=env, cwd=home, text=True, capture_output=True, timeout=timeout)
    if process.returncode:
        raise RuntimeError(f"{mode} exited {process.returncode}\n{process.stdout[-600:]}\n{process.stderr[-2200:]}")
    return json.loads((home / "result.json").read_text()), process.stderr


def compare_stress(snapshot, rows, target, configure=None):
    crops = stress_skills(snapshot, rows)
    cases = stress_scenes(snapshot, rows)
    expected = {"skill": crops.stat().st_size // (64 * 64 * 3),
                "direction": sum(len(row.get("direction", [])) for row in cases),
                "bars": sum("bars" in row for row in cases)}
    if min(expected.values()) < 2:
        raise ValueError("missing battle stress fixtures")
    # Only research builds expose the switch to bypass decision guards.
    modes = [("cpu", False), (target, False)]
    if configure is not None:
        modes.insert(1, (target, True))
    for mode, raw in modes:
        print(f"Battle stress ({mode}{', guards disabled' if raw else ''})", flush=True)
        with isolated_test(source=snapshot) as (home, env):
            if configure is None:
                env["MAA_MYGO_DISABLE_COREML"] = "1" if mode == "cpu" else "0"
            else:
                configure(snapshot, home, env, mode)
            if raw:
                env["MYGO_ML_UNGUARDED"] = "1"
            env["MYGO_BENCH_STRESS_INPUT"] = str(snapshot)
            result, _ = worker(home, env, mode, "stress", 360)
            if (len(result["scores"]) != expected["skill"] or any(result["failures"].values())
                    or any(result["hits"][key] != (0 if mode == "cpu" else n) for key, n in expected.items())
                    or (raw and any(result["reviews"].values()))):
                raise RuntimeError(f"incorrect stress path: {mode}")
            if mode == "cpu":
                reference = result
            stable = skill_diff(result, reference)
            print(f"  bar reviews {result['reviews']['bars']}")
            stable &= battle(cases, result["scenes"], reference["scenes"])
            if not raw and not stable:
                raise RuntimeError("guarded battle decisions diverged from CPU")
