# /// script
# requires-python = ">=3.13,<3.14"
# dependencies = [
#   "numpy==2.2.6", "opencv-python-headless==4.12.0.88",
#   "onnx==1.24.0", "onnxruntime==1.29.0", "cmake==3.31.10", "ninja==1.13.2",
# ]
# ///
"""Offline recognition benchmark. No app, controller, network ADB or game."""
import argparse
import json
from pathlib import Path
import platform
import shutil
import subprocess
import sys

# Keep imported benchmark modules out of the user's working tree.
sys.dont_write_bytecode = True
from test_support import completion_adb, isolated_test

EXPERIMENT = Path(__file__).resolve().parents[1] / "experiments/recognition"
sys.path.insert(0, str(EXPERIMENT))
from build import VERSION, build, stage_macos
from fixtures import prepare, stress_clocks, stress_scenes, stress_skills
from report import battle, ocr, skill_diff, summarize

# Order matches mygo::Model. Official uses the installed ABI, CPU is the
# matched source build without acceleration. FP16 OCR modes are diagnostic.
MASKS = {"official": "00000", "cpu": "00000", "mac": "11111", "webgpu": "00000", "ort": "00000",
         "hybrid": "11100", "fp16": "11111", "review": "11111", "missing": "11111",
         "missing-hybrid": "11100", "mac-only": "11100", "mac-only-cpu": "11100", "official-webgpu": "00000"}
STOCK = {"official", "official-webgpu"}
ARM64_CANDIDATES = ("mac-only", "mac-only-cpu")
WEBGPU = {"webgpu", "hybrid", "missing-hybrid", "mac-only", "official-webgpu"}
MISSING = {"missing", "missing-hybrid"}


def configure(snapshot, home, env, mode):
    active = json.loads((home / "installation.json").read_text())["active"]
    core = home / "runtime" / active["core"]
    for key in list(env):
        if key.startswith(("MYGO_ML_", "MYGO_BENCH_")):
            del env[key]
    if mode not in STOCK:
        active["core"] += "-mygo-perf"
        core = core.rename(core.with_name(active["core"]))
        (home / "installation.json").write_text(json.dumps({"active": active, "previous": None}))
        for name in ("libMaaCore.dylib", "libMaaUtils.dylib"):
            shutil.copy2(snapshot / "build/bin" / name, core / name)
        if mode == "ort":
            import onnxruntime as ort
            lib = Path(ort.__file__).parent / "capi/libonnxruntime.1.29.0.dylib"
            shutil.copy2(lib, core / lib.name)
    # Share immutable compiled assets only. No mutable data or ORT session
    # crosses the isolated worker boundary.
    env.update(MYGO_ML_MODELS=MASKS[mode], MYGO_ML_RESOURCE=str(core / "resource"),
               MYGO_ML_DIR=str((home if mode in MISSING else snapshot) / "apple"),
               MYGO_ML_UNITS="mixed" if mode in ("mac", "missing") else "ane")
    if mode == "review":
        env["MYGO_ML_REVIEW"] = "1"
    if mode in ARM64_CANDIDATES:
        stage_macos(snapshot, home, core, env)


def worker(home, env, mode, count, timeout):
    env["TMPDIR"] = str(home)
    process = subprocess.run([sys.executable, "-B", EXPERIMENT / "worker.py", mode, str(count)],
                             env=env, cwd=home, text=True, capture_output=True, timeout=timeout)
    if process.returncode:
        raise RuntimeError(f"{mode} exited {process.returncode}\n{process.stdout[-600:]}\n{process.stderr[-2200:]}")
    return json.loads((home / "result.json").read_text()), process.stderr


def run(snapshot, mode, rounds):
    with isolated_test(source=snapshot) as (home, env):
        configure(snapshot, home, env, mode)
        frames = home / "frames"
        frames.mkdir()
        for path in (snapshot / "frames").iterdir():
            if path.suffix in (".json", ".bgr", ".png"):
                shutil.copyfile(path, frames / path.name)
        print(f"Replaying {mode}, {rounds} pass(es)", flush=True)
        result, stderr = worker(home, env, mode, rounds, 180 + 90 * rounds)
        if mode not in STOCK and result["version"] != VERSION + "-mygo-perf":
            raise RuntimeError("wrong test library")
        expected = ["webgpu"] if mode in WEBGPU else ["cpu"]
        if result["backends"] != expected:
            raise RuntimeError(f"unexpected underlying OCR backend: {result['backends']}")
        for key, bit in zip(("skill", "direction", "bars", "det", "rec"), MASKS[mode]):
            failed = result["failures"].get(key, 0)
            hits = result["hits"].get(key, 0)
            enabled = bit == "1"
            if failed != int(enabled and mode in MISSING) or bool(hits) != (enabled and mode not in MISSING):
                raise RuntimeError(f"{mode} {key}: {hits} calls, {failed} failures\n{stderr[-1000:]}")
            if hits and key in ("skill", "direction", "bars"):
                expected_hits = 1 + sum(len(values) for values in result["times"][key].values())
                if hits != expected_hits:
                    raise RuntimeError(f"{mode} {key}: {hits} Core ML calls, expected {expected_hits}")
        return result


def compare_stress(snapshot, rows, target):
    crops = stress_skills(snapshot, rows)
    cases = stress_scenes(snapshot, rows)
    expected = {"skill": crops.stat().st_size // (64 * 64 * 3),
                "direction": sum(len(row.get("direction", [])) for row in cases),
                "bars": sum("bars" in row for row in cases)}
    if min(expected.values()) < 2:
        raise ValueError("missing battle stress fixtures")
    for mode, raw in (("cpu", False), (target, True), (target, False)):
        print(f"Battle stress ({mode}{', guards disabled' if raw else ''})", flush=True)
        with isolated_test(source=snapshot) as (home, env):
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


def go_test(package, test, env, timeout=180):
    process = subprocess.run(["go", "test", "-tags=mygo_nowebview,maacore_integration",
                              "-count=1", "-run", f"^{test}$", "-v", "./internal/" + package],
                             cwd=EXPERIMENT.parents[1], env=env, timeout=timeout, text=True,
                             stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if process.returncode or f"--- PASS: {test}" not in process.stdout:
        raise RuntimeError(process.stdout[-2400:])
    return process.stdout


def compare_regions(snapshot, modes):
    active = json.loads((snapshot / "installation.json").read_text())["active"]
    folder = snapshot / "runtime" / active["core"] / "resource/ocr_compat"
    cases = json.loads((folder / "cases.json").read_text())["cases"]
    regions = {"Official": "cn", "Bilibili": "cn", "txwy": "tw",
               "YoStarEN": "en", "YoStarJP": "jp", "YoStarKR": "kr"}
    rows = []
    for region, language in regions.items():
        case, = [c for c in cases if c["id"] == "word_" + language and region in c["clients"]]
        if case["min_score"] != .75 or case["image"] != f"ocr_compat/client_{language}.png":
            raise ValueError(f"unexpected regional OCR fixture: {region}")
        rows.append({"name": region, "ocr": ["".join(text.split()) for text in case["expected_texts"]]})
    cache = json.loads(subprocess.check_output(["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"]))
    reference = None
    for mode in modes:
        print(f"Checking {len(regions)} client overlays ({mode})", flush=True)
        results = {"ocr": {}}
        for region, language in regions.items():
            with isolated_test(source=snapshot) as (home, env):
                configure(snapshot, home, env, mode)
                env.update(cache, MAA_MAC_CORE_TEST="recognition-region", MYGO_BENCH_REGION=region,
                           MYGO_BENCH_WEBGPU="1" if mode in WEBGPU else "0")
                shutil.copyfile(folder / f"client_{language}.png", home / "region.png")
                go_test("maacore", "TestRecognitionRegion", env)
                results["ocr"][region] = json.loads((home / "region.json").read_text())
        if mode == "official":
            reference = results
        if not ocr(rows, results, reference):
            raise RuntimeError(f"regional OCR mismatch: {mode}")


def client(snapshot, mode, stress=False, rules=False):
    label = "task rules" if rules else "clock stress" if stress else "recognition"
    print(f"Simulating Go client ({mode}, {label})", flush=True)
    cache = json.loads(subprocess.check_output(["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"]))
    jobs = [("vision", "TestRecruitTiming", "recruit"), ("rest", "TestClockTiming", "clocks")]
    if stress:
        jobs = [("rest", "TestClockStress", "clocks")]
    if rules:
        jobs = [("maacore", "TestRecognitionRules", "recognition-rules")]
    for package, test, action in jobs:
        with isolated_test(source=snapshot) as (home, env):
            configure(snapshot, home, env, mode)
            _, commands = completion_adb(home)
            env.update(cache, MAA_MAC_CORE_TEST=action, MYGO_BENCH_CACHED="1",
                       MYGO_BENCH_WEBGPU="1" if mode in WEBGPU else "0")
            if rules:
                env["MYGO_BENCH_NATIVE_SKILL"] = str(int(MASKS[mode][0] == "1" and mode not in MISSING))
                (home / "frames").mkdir()
                for name in ("or-a", "or-b", "ep-b", "base-a", "base-b", "staff", "stage"):
                    src = snapshot / "frames" / (name + ".png")
                    shutil.copyfile(src, home / "frames" / src.name)
            if package == "rest":
                src = snapshot / "frames/staff.bgr"
                if not src.exists():
                    if stress:
                        raise RuntimeError("clock stress needs the staff sample")
                    continue
                shutil.copy2(src, home / "staff.bgr")
                if stress:
                    env["MYGO_BENCH_STRESS"] = "1"
                    stress_clocks(home)
            output = go_test(package, test, env, 360 if stress else 180)
            log = commands.read_text()
            if "input " in log:
                raise RuntimeError("unexpected input command to simulated ADB")
            if rules and log.count("screencap -p") < 13:
                raise RuntimeError("not all rules requested a simulated frame")
            for line in output.splitlines():
                if "median" in line or "false 0 MaaCore-OCR" in line or "stress " in line or "rules " in line:
                    print(" ", line.strip())


def measure(snapshot, rows, options):
    modes = ["official"]
    if options.stock_webgpu:
        modes.append("official-webgpu")
    if options.native:
        modes += ["cpu", "mac", "missing"]
        if options.webgpu:
            modes += ["webgpu", "hybrid", "missing-hybrid"]
        if options.mac_only:
            modes.extend(ARM64_CANDIDATES)
        if options.ort:
            modes.append("ort")
        if options.fp16:
            modes += ["fp16", "review"]
    runs = {}
    failures = []
    target = "mac-only" if options.mac_only else "hybrid" if options.webgpu else "mac"
    for mode in modes:
        result = run(snapshot, mode, 1 if mode in MISSING else options.rounds)
        runs[mode] = result
        stable = summarize(rows, result, runs["official"], runs.get("cpu"))
        if not stable and mode not in ("fp16", "review"):
            failures.append(mode)
        if options.client and mode in (*STOCK, "cpu", "mac", "hybrid", "ort", *ARM64_CANDIDATES):
            client(snapshot, mode)
        if options.stress and mode in ("official", "official-webgpu", "cpu", target):
            client(snapshot, mode, stress=True)
        if options.rules and mode in (*STOCK, "cpu", target, "mac-only-cpu"):
            client(snapshot, mode, rules=True)
    if options.stress and options.native:
        compare_stress(snapshot, rows, target)
    if options.regions:
        compare_regions(snapshot, [mode for mode in modes if mode in STOCK or mode in ("cpu", target)])
    if failures:
        raise RuntimeError(f"accuracy gate failed for {failures}")


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--rounds", default=3, type=int, help="alternating forward/reverse passes (default 3)")
    cli.add_argument("--samples", action="store_true", help="fetch 35 checksummed public screenshots")
    cli.add_argument("--stock-webgpu", action="store_true", help="compare the unmodified core's GPU switch")
    cli.add_argument("--native", action="store_true", help="fetch pinned sources and build the arm64 Core ML prototype")
    cli.add_argument("--mac-only", action="store_true",
                     help="stage six arm64 dylibs + three Core ML models with CPU and WebGPU OCR (implies --native --webgpu)")
    cli.add_argument("--webgpu", action="store_true", help="also test WebGPU and WebGPU OCR + Core ML battle")
    cli.add_argument("--fp16", action="store_true", help="also measure unguarded and reviewed FP16 OCR drift")
    cli.add_argument("--ort", action="store_true", help="also test the arm64 Python wheel's CPU library")
    cli.add_argument("--client", action="store_true", help="exercise Go recruitment, plus staff clocks with --samples")
    cli.add_argument("--regions", action="store_true", help="check the six clients against built-in OCR fixtures")
    cli.add_argument("--stress", action="store_true",
                     help="check degraded clocks and, with --native, battle decisions (requires --samples)")
    cli.add_argument("--rules", action="store_true",
                     help="replay Custom and SingleStep against a private fake ADB (requires --samples)")
    opts = cli.parse_args()
    if opts.mac_only:
        opts.native = opts.webgpu = True
    if not opts.native and (opts.webgpu or opts.fp16 or opts.ort):
        cli.error("--webgpu, --ort and --fp16 require --native")
    if (opts.stress or opts.rules) and not opts.samples:
        cli.error("--stress and --rules require --samples")
    if not 1 <= opts.rounds <= 100:
        cli.error("--rounds must be between 1 and 100")
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        cli.error("requires Apple Silicon macOS")
    with isolated_test() as (snapshot, env):
        active = json.loads((snapshot / "installation.json").read_text())["active"]
        print(f"macOS {platform.mac_ver()[0]} arm64, {active}")
        if opts.native and active["core"] != VERSION:
            cli.error(f"native comparison requires {VERSION}, use MAA_MAC_FIXTURES to select a matching copy")
        rows = prepare(snapshot, env, opts.samples)
        if opts.native:
            build(snapshot, env, opts.fp16, opts.mac_only)
        measure(snapshot, rows, opts)


if __name__ == "__main__":
    main()
