# /// script
# requires-python = ">=3.11,<3.14"
# dependencies = [
#   "numpy==2.2.6", "onnx==1.24.0", "onnxconverter-common==1.16.0",
#   "onnxruntime==1.29.0", "opencv-python-headless==4.12.0.88",
# ]
# ///
"""Run the arm64/CN size and recognition experiment in disposable clones only."""
import argparse
import json
from pathlib import Path
import platform
import re
import struct
import subprocess
import time
import warnings

import cv2
import onnx
from onnxconverter_common import float16
import onnxruntime as ort
from onnxruntime.quantization import QuantType, quantize_dynamic

import lite_battle
from lite_fixtures import diagnose_dorm, download_samples, run_core, verify_client, verify_regions
from test_support import isolated_test

ROOT = Path(__file__).resolve().parents[1]
LAYERS = (("core", "runtime"), ("resource", "resources"), ("ota", "ota"))
REC = ("PaddleOCR/rec/inference.onnx", "PaddleCharOCR/rec/inference.onnx")
DET = "PaddleOCR/det/inference.onnx"
DIR, BARS, SKILL, CORRIDOR = (
    f"onnx/{name}.onnx" for name in
    ("deploy_direction_cls", "operators_det", "skill_ready_cls", "BlackFlow_corridor_net"))
VARIANTS = {
    "original": {},
    "compact": {},
    "fp16": dict.fromkeys((*REC, DIR, BARS, SKILL, CORRIDOR), "fp16"),
    "mixed": {**dict.fromkeys(REC, "fp16"), **dict.fromkeys((DIR, BARS, SKILL, CORRIDOR), "int8")},
    "balanced": {**dict.fromkeys((*REC, BARS, SKILL), "fp16"), DIR: "int8"},
    "int8": dict.fromkeys((*REC, DET, DIR, BARS, SKILL, CORRIDOR), "int8"),
}
# Match complete strings first. Whitespace inside them, numeric lexemes, key
# order and duplicate object members must survive even in the tile tables.
JSON_PARTS = re.compile(rb'"(?:[^"\\]++|\\.)*+"|[ \r\n\t]+')


def compact_json(path):
    raw = path.read_bytes()
    tiny = JSON_PARTS.sub(lambda m: m[0] if m[0].startswith(b'"') else b"", raw)
    if raw != tiny:
        if json.loads(raw, object_pairs_hook=tuple) != json.loads(tiny, object_pairs_hook=tuple):
            raise ValueError(f"JSON changed: {path.name}")
        path.write_bytes(tiny)


def arm64(data):
    magic, count = struct.unpack_from(">II", data)
    fmt = {0xcafebabe: ">5I", 0xcafebabf: ">IIQQII"}.get(magic)
    if not fmt or not 1 <= count <= 32:
        raise ValueError("expected a universal Mach-O file")
    end = 8 + count * struct.calcsize(fmt)
    for i in range(count):
        cpu, _, start, size, *_ = struct.unpack_from(fmt, data, 8 + i * struct.calcsize(fmt))
        if cpu == 0x0100000c and end <= start < start + size <= len(data):
            return data[start:start + size]
    raise ValueError("missing arm64 slice")


def thin(path, env):
    copy = path.with_suffix(".arm64")
    subprocess.run(["/usr/bin/lipo", path, "-thin", "arm64", "-output", copy], env=env, check=True)
    if copy.read_bytes() != arm64(path.read_bytes()):
        raise ValueError(f"arm64 mismatch: {path.name}")
    copy.replace(path)
    subprocess.run(["/usr/bin/codesign", "--verify", "--strict", path], env=env, check=True)


def convert(path, method):
    out = path.with_suffix(".new.onnx")
    model = onnx.load(path)
    ir_version = model.ir_version
    if method == "fp16":
        with warnings.catch_warnings():
            warnings.filterwarnings("ignore", message=".*will be truncated to.*", category=UserWarning)
            model = float16.convert_float_to_float16(model, keep_io_types=True)
    elif method == "int8":
        quantize_dynamic(str(path), str(out), weight_type=QuantType.QUInt8,
                         op_types_to_quantize=["Conv", "MatMul", "Gemm"])
        model = onnx.load(out)
    else:
        raise ValueError(method)
    model.ir_version = ir_version
    onnx.checker.check_model(model)
    onnx.save(model, out)
    lite_battle.session(out)  # Also check the unexercised corridor model loads.
    out.replace(path)


def prepare(home, env, variant, active):
    runtime = home / "runtime" / active["core"]
    if not (home / ".maamac-test").is_file() or not runtime.resolve().is_relative_to(home):
        raise RuntimeError("expected private runtime")
    if variant == "original":
        return runtime
    libs = list(runtime.glob("*.dylib"))
    for path in libs:
        thin(path, env)
    count = 0
    for key, directory in LAYERS:
        if not active.get(key):
            continue
        resource = home / directory / active[key] / "resource"
        if (resource / "global").is_dir():
            (resource / "global").rename(home / f"regions-{key}")
        for path in resource.rglob("*.json"):
            compact_json(path)
            count += 1
        for relative, method in VARIANTS[variant].items():
            if key == "core" or (resource / relative).exists():
                convert(resource / relative, method)
    print(f"verified {len(libs)} arm64 signatures · {count} JSON files", flush=True)
    return runtime


def sizes(runtime, env):
    stats = [p.stat() for p in runtime.rglob("*") if p.is_file()]
    logical = sum(st.st_size for st in stats)
    blocks = sum(st.st_blocks * 512 for st in stats)
    archive = runtime.parent / "runtime.zip"
    subprocess.run(["/usr/bin/zip", "-qr", "-9", "-X", archive, "."],
                   cwd=runtime, env=env, check=True)
    return logical, blocks, archive.stat().st_size


def region_packs(snapshot, env, active):
    packs = {}
    for client in ("YoStarEN", "YoStarJP", "YoStarKR", "txwy"):
        roots = [snapshot / directory / active[key] / "resource/global" / client
                 for key, directory in LAYERS if active.get(key)]
        if not roots[0].is_dir():
            raise ValueError(f"missing original {client} pack")
        archive = snapshot / (client + ".zip")
        subprocess.run(["/usr/bin/zip", "-qr", "-9", "-X", archive,
                        *(p.relative_to(snapshot) for p in roots if p.is_dir())],
                       cwd=snapshot, env=env, check=True)
        packs[client] = archive
        print(f"{client} add-on with active layers · ZIP {archive.stat().st_size / 2**20:.2f} MiB")
    return packs


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--samples", action="store_true", help="fetch SHA-256 pinned public game images")
    parser.add_argument("--regions", action="store_true", help="reinstall one local region at a time and check OCR")
    parser.add_argument("--dorm-check", action="store_true", help="also check two DormMini scales with --samples")
    parser.add_argument("--client", type=Path, help="also verify the isolated queue with this MaaMyGO executable")
    parser.add_argument("--require-equivalent", action="store_true",
                        help="exit nonzero on changed decisions, unmatched boxes or OCR regressions")
    parser.add_argument("--variants", nargs="+", choices=list(VARIANTS)[1:],
                        default=list(VARIANTS)[1:], help="compare these variants against the original")
    args = parser.parse_args()
    if args.dorm_check and not args.samples:
        parser.error("--dorm-check requires --samples")
    if (platform.system(), platform.machine()) != ("Darwin", "arm64"):
        parser.error("requires an Apple Silicon Mac")
    go = json.loads(subprocess.check_output(["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"],
                                           cwd=ROOT))
    with isolated_test() as (snapshot, env):
        active = json.loads((snapshot / "installation.json").read_bytes())["active"]
        print(f"{active} · ORT {ort.__version__} · OpenCV {cv2.__version__}", flush=True)
        binary = snapshot / "recognition.test"
        subprocess.run(["go", "test", "-c", "-tags=maacore_integration,mygo_nowebview",
                        "-o", binary, "./internal/maacore"], cwd=ROOT, check=True,
                       env={**env, **go, "CGO_ENABLED": "0", "GOENV": "off"})
        public = download_samples(env) if args.samples else {}
        packs = region_packs(snapshot, env, active) if args.regions else {}
        changed = []
        if not public:
            print("Using local fixtures. Add --samples for gameplay model tests.")
        for name in ["original", *dict.fromkeys(args.variants)]:
            with isolated_test(source=snapshot) as (home, env):
                print(f"\n--- {name} ---", flush=True)
                start = time.monotonic()
                runtime = prepare(home, env, name, active)
                print(f"prepare {time.monotonic() - start:.2f}s", flush=True)
                logical, disk, archive = (n / 2**20 for n in sizes(runtime, env))
                print(f"MiB: files {logical:.2f} · disk {disk:.2f} · ZIP {archive:.2f}", flush=True)
                equivalent = True
                if public:
                    battle = lite_battle.recognize(runtime / "resource", public, env)
                    if name == "original":
                        baseline = battle
                    equivalent = lite_battle.compare(battle, baseline)
                if args.client:
                    verify_client(args.client.resolve(strict=True), home, env, active)
                errors, decisions = run_core(binary, home, env, runtime / "resource", public)
                regions = verify_regions(binary, home, active, packs, name == "original")
                if name == "original":
                    initial = errors, decisions, regions
                    if any(key not in public for key in errors):
                        raise RuntimeError("original failed built-in OCR or clock checks")
                    if any(regions.values()):
                        raise RuntimeError("original failed regional OCR checks")
                elif not equivalent or (errors, decisions, regions) != initial:
                    changed.append(name)
        print("Different from original on tested decisions:", ", ".join(changed) or "none")
        if args.dorm_check:
            print("Separate dorm diagnostic on original clones (excluded from variant scores)")
            diagnose_dorm(binary, snapshot, active, public)
        if args.require_equivalent and changed:
            raise SystemExit(1)


if __name__ == "__main__":
    main()
