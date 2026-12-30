# /// script
# requires-python = ">=3.11"
# dependencies = ["numpy==2.2.6", "opencv-python-headless==4.12.0.88"]
# ///
"""Stage a Core ML prerelease in a new test home, then exercise the real Go client."""
import argparse
from collections import Counter
import hashlib
import json
from pathlib import Path
import platform
import re
import shutil
import subprocess
import sys

sys.dont_write_bytecode = True
from test_support import completion_adb, go_test, isolated_test

REPO = "keleus/maa-core-delta"
TAG = re.compile(r"coreml-r([1-9][0-9]*)-(v[0-9]+\.[0-9]+\.[0-9]+(?:-(?:beta|rc)\.[0-9]+)?|alpha-[0-9]+-[0-9]+)")
RULES = {"or-a", "or-b", "ep-b", "base-a", "base-b", "staff", "stage"}


def download(env, path, url, limit):
    subprocess.run(["curl", "-q", "-fsSL", "--proto", "=https", "--max-filesize", str(limit),
                    "--retry", "3", "--max-time", "600", "--connect-timeout", "20", "-o", path, url],
                   env=env, check=True)


def fetch_release(tag, folder, env):
    if not TAG.fullmatch(tag):
        raise ValueError("expected an Apple Silicon release tag")
    info = folder / "release.json"
    download(env, info, f"https://api.github.com/repos/{REPO}/releases/tags/{tag}", 1 << 20)
    release = json.loads(info.read_bytes())
    if (release["draft"] or not release["prerelease"] or release["tag_name"] != tag
            or release["author"]["login"] != "github-actions[bot]"):
        raise ValueError("unexpected release")
    name = f"MaaCore-{tag}-macos-arm64.zip"
    assets = {a["name"]: a for a in release["assets"]}
    if len(release["assets"]) != 2 or set(assets) != {name, "manifest.json"}:
        raise ValueError("unexpected attachments")
    for key, limit in [("manifest.json", 256 << 10), (name, 1 << 30)]:
        asset = assets[key]
        url = f"https://github.com/{REPO}/releases/download/{tag}/{key}"
        if asset["state"] != "uploaded" or asset["browser_download_url"] != url or not 0 < asset["size"] <= limit:
            raise ValueError("invalid attachment")
        path = folder / key
        download(env, path, url, asset["size"])
        with path.open("rb") as f:
            checksum = "sha256:" + hashlib.file_digest(f, "sha256").hexdigest()
        if path.stat().st_size != asset["size"] or checksum != asset["digest"]:
            raise ValueError(f"download mismatch: {key}")
    return assets[name]["digest"]


def stage(folder, home, env, digest, tag=None):
    manifest = folder / "manifest.json"
    if manifest.stat().st_size > 256 << 10:
        raise ValueError("manifest too large")
    meta = json.loads(manifest.read_bytes())
    release = meta["target"]["release"]
    match = TAG.fullmatch(release)
    name = f"MaaCore-{release}-macos-arm64.zip"
    if (not match or tag and release != tag or meta["kind"] != "macos-arm64-coreml" or meta["format"] != 1
            or meta["core"] != f"{meta['official_version']}+mygo.coreml.{match[1]}"
            or meta["target"]["upstream"]["tag"] != match[2] or meta["full"]["name"] != name
            or meta["full"]["digest"] != digest or not re.fullmatch("sha256:[0-9a-f]{64}", digest)):
        raise ValueError("unexpected runtime manifest or digest")
    archive = folder / name
    if archive.is_symlink() or not 0 < archive.stat().st_size == meta["full"]["size"] < 1 << 30:
        raise ValueError("invalid ZIP")
    shutil.copyfile(archive, home / "candidate.zip")
    env.update(MAA_MAC_CORE_TEST="stage-coreml", MYGO_ARCHIVE_DIGEST=digest, MYGO_ARCHIVE_VERSION=meta["core"])
    go_test("update", "TestStageCoreMLRuntime", env)
    print(f"Verified {meta['core']} with the Go installer, {digest}", flush=True)
    for lib in (home / "runtime" / meta["core"]).glob("*.dylib"):
        subprocess.run(["codesign", "--verify", "--strict", lib], env=env, check=True)
        if subprocess.check_output(["lipo", "-archs", lib], env=env, text=True).strip() != "arm64":
            raise ValueError("expected arm64")
    return meta["core"]


def regions(snapshot, version, cache, webgpu):
    folder = snapshot / "runtime" / version / "resource/ocr_compat"
    if not (folder / "cases.json").is_file():
        print("This upstream version has no regional OCR fixtures.", flush=True)
        return
    cases = json.loads((folder / "cases.json").read_bytes())["cases"]
    clients = {"Official": "cn", "Bilibili": "cn", "txwy": "tw",
               "YoStarEN": "en", "YoStarJP": "jp", "YoStarKR": "kr"}
    for client, lang in clients.items():
        case, = [c for c in cases if c["id"] == "word_" + lang and client in c["clients"]]
        if case["min_score"] != .75 or not case["expected_texts"]:
            raise ValueError("unexpected OCR acceptance criteria")
        with isolated_test(source=snapshot) as (home, child):
            child.update(cache, MAA_MAC_CORE_TEST="recognition-region", MYGO_BENCH_REGION=client,
                         MYGO_BENCH_WEBGPU=str(int(webgpu)))
            shutil.copyfile(folder / f"client_{lang}.png", home / "region.png")
            go_test("maacore", "TestRecognitionRegion", child)
            results = json.loads((home / "region.json").read_bytes())
            expected = Counter("".join(s.split()) for s in case["expected_texts"])
            actual = Counter("".join(w["text"].split()) for w in results if w["score"] >= .75)
            if expected - actual:
                raise ValueError(f"{client}: missing {expected - actual}")
    print("In-memory OCR passed for all six regional clients", flush=True)


def verify(args):
    cache = json.loads(subprocess.check_output(["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"]))
    with isolated_test(runtime=False) as (snapshot, env):
        env.update(cache)
        if args.tag:
            digest = fetch_release(args.tag, snapshot, env)
        else:
            digest = "sha256:" + args.sha256.removeprefix("sha256:")
        version = stage(args.local or snapshot, snapshot, env, digest, args.tag)
        regions(snapshot, version, cache, args.webgpu)
        jobs = [("maacore", "TestIsolatedMaaCore", "fixture"), ("vision", "TestRecruitTiming", "recruit")]
        if args.samples or args.stress:
            sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "experiments/recognition"))
            import cv2
            from fixtures import public_frames
            frames = snapshot / "frames"
            frames.mkdir()
            rows = []
            for row, pixels in public_frames(env, snapshot, None if args.stress else RULES):
                rows.append(row)
                if row["name"] in RULES:
                    (frames / (row["name"] + ".png")).write_bytes(cv2.imencode(".png", pixels)[1].tobytes())
                if args.stress:
                    (frames / (row["name"] + ".bgr")).write_bytes(pixels.tobytes())
                if row["name"] == "staff":
                    (snapshot / "staff.bgr").write_bytes(pixels.tobytes())
            if args.stress:
                from replay import compare_stress
                compare_stress(snapshot, rows, "mac-only" if args.webgpu else "mac-only-cpu")
            jobs.extend([("maacore", "TestRecognitionRules", "recognition-rules"), ("rest", "TestClockTiming", "clocks")])
        for package, test, mode in jobs:
            with isolated_test(source=snapshot) as (home, child):
                _, commands = completion_adb(home)
                child.update(cache, MAA_MAC_CORE_TEST=mode, MYGO_BENCH_NATIVE_SKILL="1",
                             MYGO_BENCH_WEBGPU=str(int(args.webgpu)), MYGO_BENCH_CACHED="1")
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


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    source = cli.add_mutually_exclusive_group(required=True)
    source.add_argument("--tag", help="explicit coreml-rN-... prerelease from keleus/maa-core-delta")
    source.add_argument("--local", type=Path, help="trusted directory containing manifest.json and its ZIP")
    cli.add_argument("--sha256", help="independently verified ZIP SHA-256, required with --local")
    cli.add_argument("--webgpu", action="store_true", help="also enable MaaCore WebGPU OCR for client replay")
    cli.add_argument("--samples", action="store_true", help="download seven checksummed public samples for rule replay")
    cli.add_argument("--stress", action="store_true", help="include rule replay and compare 35 perturbed samples to ONNX")
    opts = cli.parse_args()
    if bool(opts.local) != bool(opts.sha256):
        cli.error("use --sha256 only with --local and supply both")
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        cli.error("an Apple Silicon Mac is required")
    verify(opts)
