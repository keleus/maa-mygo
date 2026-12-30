# /// script
# requires-python = ">=3.13,<3.14"
# dependencies = [
#   "numpy==2.2.6", "opencv-python-headless==4.12.0.88",
#   "onnx==1.24.0", "onnxruntime==1.29.0", "ziglang==0.14.1",
# ]
# ///
"""Exercise the stock, unmodified arm64 MaaCore and FastDeploy in isolated workers."""
import argparse
import hashlib
from zipfile import ZipFile
import json
from pathlib import Path
import shutil
from statistics import median
import subprocess
import sys

sys.dont_write_bytecode = True
from test_support import completion_adb, go_test, isolated_test

EXPT = Path(__file__).resolve().parents[1] / "experiments/recognition"
sys.path.insert(0, str(EXPT))
from ort.prepare import MODELS, ORT, build, sha
from build import SOURCES
from fixtures import fetch, public_frames
from report import battle, ocr
import onnxruntime
import cv2

REV = "778dc3e3c63c56cdcff6477085557cea742df22d"


def headers(folder, env, source):
    def run(*args):
        subprocess.run(args, cwd=folder, env=env, check=True)

    if not source:
        source = folder
        run("git", "init", "-q", "upstream")
        run("git", "-C", "upstream", "remote", "add", "origin",
            "https://github.com/MaaAssistantArknights/MaaAssistantArknights.git")
        run("git", "-C", "upstream", "fetch", "--depth=1", "--filter=blob:none", "origin", REV)
        run("git", "-C", "upstream", "sparse-checkout", "set", "src/MaaCore", "include", "3rdparty")
        run("git", "-C", "upstream", "checkout", "-q", "--detach", "FETCH_HEAD")
        for name in ("utils.tar.gz", "deps.tar.xz"):
            fetch(env, folder / name, *SOURCES[name], 128 << 20)
    up = source / "upstream"
    if subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=up, env=env, text=True).strip() != REV:
        raise ValueError("wrong source commit")
    for name in ("utils.tar.gz", "deps.tar.xz"):
        if sha(source / name) != SOURCES[name][1]:
            raise ValueError("unexpected archive " + name)
    (folder / "utils").mkdir()
    run("tar", "-xf", source / "utils.tar.gz", "-C", "utils", "--strip-components=1")
    inc = "vcpkg/installed/maa-arm64-osx/include"
    run("tar", "-xf", source / "deps.tar.xz", "./" + inc)
    return up, folder / inc


def stage_artifact(folder, digest, snapshot, runtime):
    meta = json.loads((folder / "manifest.json").read_bytes())
    tag = f"coreml-r3-alpha-19857-{meta['target']['upstream']['artifact']}"
    name = f"MaaCore-{tag}-macos-arm64.zip"
    path = folder / name
    if (meta["target"]["release"] != tag or meta["target"]["commit"] != REV or
            meta["official_version"] != runtime.name or meta["core"] != runtime.name + "+mygo.coreml.3" or
            meta["format"] != 3 or meta["kind"] != "macos-arm64-ort-coreml" or
            sha(path) != digest.removeprefix("sha256:") or
            meta["full"] != dict(name=name, size=path.stat().st_size, digest="sha256:" + sha(path))):
        raise ValueError("wrong adapter package or digest")
    libs = ("libMaaCore.dylib", "libMaaUtils.dylib", "libfastdeploy_ppocr.dylib", ORT)
    if meta["weights"] != {key: sha(runtime / "resource" / (spec[0] + ".onnx")) for key, spec in MODELS.items()}:
        raise ValueError("different original model weights")
    if meta["libraries"] != {lib: sha(runtime / lib) for lib in libs}:
        raise ValueError("different official library set")
    expected = {ORT, "coreml-ort.dylib"}
    expected.update("resource/mygo-r3/" + key + ".onnx" for key in MODELS)
    expected.update("resource/mygo-r3/" + doc for doc in ("LICENSE", "SOURCE.md", "ORT-LICENSE", "ORT-ThirdPartyNotices.txt"))
    with ZipFile(path) as z:
        prefix = meta["core"] + "/"
        if len(z.infolist()) != len(expected) or set(z.namelist()) != {prefix + k for k in expected}:
            raise ValueError("unexpected r3 file set")
        for key in expected:
            data = z.read(prefix + key)
            if hashlib.sha256(data).hexdigest() != meta["files"][key]:
                raise ValueError("unverified r3 file " + key)
            out = snapshot / "addon" / key
            out.parent.mkdir(parents=True, exist_ok=True)
            out.write_bytes(data)
            if key.endswith(".dylib"):
                subprocess.run(["codesign", "--verify", "--strict", out], check=True)
                subprocess.run(["lipo", out, "-verify_arch", "arm64"], check=True)
    print("verified r3 artifact", meta["builder"], meta["full"], flush=True)


def replay(mode, snapshot, runtime, before):
    with isolated_test(source=snapshot) as (home, env):
        root = home / "runtime" / runtime.name
        env.update(MallocLargeCache="0", MAA_MYGO_DISABLE_COREML="1" if mode == "disabled" else "0")
        shutil.copytree(snapshot / "frames", home / "frames")
        addon = snapshot / "addon"
        if addon.exists():
            env["MYGO_BENCH_ORT_R3"] = "1"
        if mode != "stock":
            (root / ORT).rename(root / "stock-ort.dylib")
        if mode != "stock" and addon.exists():
            shutil.copytree(addon, root, dirs_exist_ok=True)
            if mode == "missing":
                (root / "resource/mygo-r3/rec.onnx").unlink()
            if mode == "modified":
                # ModelProto.doc_string changes the digest without changing the graph.
                with (root / "resource/PaddleOCR/rec/inference.onnx").open("ab") as f:
                    f.write(b"\x32\x05probe")
        elif mode != "stock":
            shutil.copyfile(snapshot / ORT, root / ORT)
            lib = Path(onnxruntime.__file__).parent / "capi" / ORT
            shutil.copyfile(lib, root / "coreml-ort.dylib")
            shutil.copytree(snapshot / "models", home / "models")
            for name in MODELS:
                (home / "cache" / name).mkdir(parents=True)
            if mode == "missing":
                (home / "models/rec.onnx").unlink()
        for name, digest in before.items():
            if sha(root / name) != digest:
                raise ValueError(f"{name} changed")
        if mode == "rules":
            _, commands = completion_adb(home)
            shutil.copyfile(root / "resource/ocr_compat/client_cn.png", home / "frames/client-cn.png")
            cache = json.loads(subprocess.check_output(["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"]))
            env.update(cache, MAA_MAC_CORE_TEST="recognition-rules", MYGO_BENCH_ORT="1", MYGO_BENCH_WEBGPU="0")
            log = go_test("maacore", "TestRecognitionRules", env)
            if "input " in commands.read_text() or commands.read_text().count("screencap -p") < 15:
                raise RuntimeError("unexpected simulated controller traffic")
            print("\n".join(line.strip() for line in log.splitlines() if "rules " in line or "PASS:" in line))
            return
        env["TMPDIR"] = str(home)
        subprocess.run(["clang++", "-dynamiclib", snapshot / "probe.o", "-L", root, "-lMaaCore", "-lMaaUtils",
                        "-lopencv_world4.4.12.0", "-Wl,-rpath," + str(root), "-o", home / "probe.dylib"],
                       cwd=home, check=True, env=env)
        subprocess.run([sys.executable, "-B", EXPT / "ort/offline.py", mode], cwd=home, check=True,
                       env=dict(env, PATH="/nonexistent"), timeout=150)
        report = json.loads((home / "result.json").read_text())
        if mode in ("modified", "disabled"):
            print(mode, "det/rec hits", report["hits"], flush=True)
            return report
        if mode != "stock":
            def cache_dir(k):
                return root / ("mygo-cache-" + k) if addon.exists() else home / "cache" / k
            compiled = {k for k in MODELS if list(cache_dir(k).rglob("compiled_model.mlmodelc"))}
            if compiled != set(MODELS) - ({"rec"} if mode == "missing" else set()):
                raise ValueError(f"unexpected Core ML cache contents: {compiled}")
        print(mode, "hot ms", {k: round(median(v), 3) for k, v in report["times"].items() if v},
              "counts", report["counts"], flush=True)
        return report


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--source", type=Path, help="verified upstream checkout and dependency archives")
    p.add_argument("--samples", action="store_true", help="compare all 35 public frames")
    p.add_argument("--artifact", type=Path, help="unpacked r3 GitHub Actions artifact")
    p.add_argument("--sha256", help="independently verified inner ZIP digest")
    args = p.parse_args()
    if bool(args.artifact) != bool(args.sha256):
        p.error("--artifact and --sha256 must be supplied together")
    with isolated_test() as (d, env):
        env.update(TMPDIR=str(d), CLANG_MODULE_CACHE_PATH=str(d / "modules"))
        a = json.loads((d / "installation.json").read_text())["active"]
        root = d / "runtime" / a["core"]
        if a["ci_commit"] != REV or a["core"] != "v6.24.0-beta.1-18-g778dc3e3c6":
            raise ValueError("requires the pinned official Alpha snapshot")
        before = {name: sha(root / name) for name in ("libMaaCore.dylib", "libMaaUtils.dylib", "libfastdeploy_ppocr.dylib")}
        print(a["core"], before, flush=True)
        up, inc = headers(d, env, args.source.resolve() if args.source else None)
        if args.artifact:
            stage_artifact(args.artifact, args.sha256, d, root)
        else:
            build(root / "resource", inc / "onnxruntime", d, env)
            subprocess.run(["codesign", "--verify", "--strict", d / ORT], env=env, check=True)
            print("adapter bytes", (d / ORT).stat().st_size, flush=True)
        subprocess.run(["clang++", "-std=c++20", "-DNDEBUG", "-O2", "-I", up / "src/MaaCore",
                        "-I", up / "include", "-I", d / "utils/include", "-I", up / "3rdparty/include",
                        "-isystem", inc, "-isystem", inc / "opencv4", "-c", EXPT / "BattleProbe.cpp", "-o", d / "probe.o"],
                       env=env, cwd=d, check=True)
        (d / "frames").mkdir()
        rows = []
        names = {"or-a", "or-b", "ep-b", "skill-n", "dir-down", "dir-left", "base-a", "base-b", "stage", "staff"}
        for row, image in public_frames(env, d, None if args.samples else names):
            (d / "frames" / (row["name"] + ".bgr")).write_bytes(image.tobytes())
            (d / "frames" / (row["name"] + ".png")).write_bytes(cv2.imencode(".png", image)[1].tobytes())
            rows.append(row)
        (d / "frames/rows.json").write_text(json.dumps(rows))
        replay("rules", d, root, before)
        base = replay("stock", d, root, before)["results"]
        modes = ["adapter", "missing"]
        if args.artifact:
            modes.extend(["modified", "disabled"])
        for mode in modes:
            report = replay(mode, d, root, before)
            result = report["results"]
            for key in ("page", "line"):
                if [(x["text"], x["rect"]) for x in result[key]] != [(x["text"], x["rect"]) for x in base[key]]:
                    raise ValueError("OCR changed")
            if mode in ("modified", "disabled"):
                continue
            if not battle(rows, result, base) or not ocr(rows, result, base):
                raise ValueError("battle or OCR comparison failed")
            for k, (hits, fallback, failures, reviewed) in report["counts"].items():
                if k == "rec" and mode == "missing":
                    if hits or not fallback or failures != 1:
                        raise ValueError("missing model did not fall back")
                elif not hits or failures:
                    raise ValueError(f"unexpected {k} routing")


if __name__ == "__main__":
    main()
