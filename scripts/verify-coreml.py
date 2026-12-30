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
from coreml_replay import replay
from test_support import go_test, isolated_test

REPO = "keleus/maa-core-delta"
TAG = re.compile(r"coreml-r([1-9][0-9]*)-(v[0-9]+\.[0-9]+\.[0-9]+(?:-(?:beta|rc)\.[0-9]+)?|alpha-[0-9]+-[0-9]+)")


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


def stage(folder, home, env, digest, tag=None, seed=None, client=None):
    manifest = folder / "manifest.json"
    if manifest.stat().st_size > 256 << 10:
        raise ValueError("manifest too large")
    meta = json.loads(manifest.read_bytes())
    release = meta["target"]["release"]
    match = TAG.fullmatch(release)
    name = f"MaaCore-{release}-macos-arm64.zip"
    r3 = release.startswith("coreml-r3-alpha-")
    kind, revision = ("macos-arm64-ort-coreml", 3) if r3 else ("macos-arm64-coreml", 1)
    if (not match or tag and release != tag or meta["kind"] != kind or meta["format"] != revision
            or meta["core"] != f"{meta['official_version']}+mygo.coreml.{match[1]}"
            or meta["target"]["upstream"]["tag"] != match[2] or meta["full"]["name"] != name
            or meta["full"]["digest"] != digest or not re.fullmatch("sha256:[0-9a-f]{64}", digest)):
        raise ValueError("unexpected runtime manifest or digest")
    archive = folder / name
    if archive.is_symlink() or not 0 < archive.stat().st_size == meta["full"]["size"] < 1 << 30:
        raise ValueError("invalid ZIP")
    env.update(MYGO_ARCHIVE_DIGEST=digest, MYGO_ARCHIVE_VERSION=meta["core"])
    if r3 and not seed:
        raise ValueError("r3 requires --seed with a matching official Alpha")
    if seed:
        if not r3:
            raise ValueError("installation replay requires a five-model Alpha package")
        rt = json.loads((seed / "installation.json").read_bytes())["active"]
        if (rt["core"] != meta["official_version"] or rt.get("ci_commit") != meta["target"]["commit"]
                or not re.fullmatch(r"v[0-9][A-Za-z0-9.-]+", rt["core"])):
            raise ValueError("expected the matching official Alpha as seed")
        rt.setdefault("ci_artifact", meta["target"]["upstream"]["artifact"])
        rt.update(resource="", ota="")
        (home / "runtime").mkdir()
        subprocess.run(["/bin/cp", "-cRL", seed / "runtime" / rt["core"], home / "runtime" / rt["core"]],
                       env=env, check=True)
        (home / "installation.json").write_text(json.dumps({"active": rt}))
        folder = home / "release"
        folder.mkdir()
        shutil.copyfile(archive, folder / name)
        shutil.copyfile(manifest, folder / "manifest.json")
        env.update(MAA_MAC_CORE_TEST="install-coreml", CGO_ENABLED="0")
        if client:
            shutil.copy2(client, home / "maa-mygo")
        else:
            subprocess.run(["go", "build", "-tags=mygo_nowebview", "-o", home / "maa-mygo", "./cmd/maa-mygo"],
                           cwd=Path(__file__).resolve().parents[1], env=env, check=True)
        print(go_test("update", "TestInstallCoreMLRuntime", env), flush=True)
    else:
        shutil.copyfile(archive, home / "candidate.zip")
        env.update(MAA_MAC_CORE_TEST="stage-coreml")
        go_test("update", "TestStageCoreMLRuntime", env)
    print(f"Verified {meta['core']} with the Go installer, {digest}", flush=True)
    for lib in (home / "runtime" / meta["core"]).glob("*.dylib"):
        # Upstream universal dylibs can have an unsigned Intel slice.
        # r3 keeps those bytes and executes only the signed arm64 slice.
        subprocess.run(["codesign", "--verify", "--strict", "--arch", "arm64", lib], env=env, check=True)
        if "arm64" not in subprocess.check_output(["lipo", "-archs", lib], env=env, text=True).split():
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
    print("OCR passed for all six regional clients", flush=True)


def verify(args):
    cache = json.loads(subprocess.check_output(["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"]))
    with isolated_test(runtime=False) as (snapshot, env):
        env.update(cache)
        if args.tag:
            digest = fetch_release(args.tag, snapshot, env)
        else:
            digest = "sha256:" + args.sha256.removeprefix("sha256:")
        version = stage(args.local or snapshot, snapshot, env, digest, args.tag, args.seed, args.client)
        if version.endswith("+mygo.coreml.3"):
            if args.stress:
                raise ValueError("use verify-ort-adapter.py --artifact ... --samples for the r3 stress replay")
            cache.update(MYGO_BENCH_ORT="1", MYGO_BENCH_ORT_R3="1")
        regions(snapshot, version, cache, args.webgpu)
        replay(snapshot, env, cache, samples=args.samples, stress=args.stress, webgpu=args.webgpu)


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    source = cli.add_mutually_exclusive_group(required=True)
    source.add_argument("--tag", help="explicit coreml-rN-... prerelease from keleus/maa-core-delta")
    source.add_argument("--local", type=Path, help="trusted directory containing manifest.json and its ZIP")
    cli.add_argument("--sha256", help="independently verified ZIP SHA-256, required with --local")
    cli.add_argument("--seed", type=Path, help="matching official Alpha for r3 install and rollback")
    cli.add_argument("--client", type=Path, help="use a verified client executable as the install probe with --seed")
    cli.add_argument("--webgpu", action="store_true", help="also enable MaaCore WebGPU OCR for client replay")
    cli.add_argument("--samples", action="store_true", help="download seven checksummed public samples for rule replay")
    cli.add_argument("--stress", action="store_true", help="include rule replay and compare 35 perturbed samples to ONNX")
    opts = cli.parse_args()
    if bool(opts.local) != bool(opts.sha256):
        cli.error("use --sha256 only with --local and supply both")
    if opts.client and not opts.seed:
        cli.error("--client requires --seed")
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        cli.error("an Apple Silicon Mac is required")
    verify(opts)
