"""Build only in the updater's staging area. No release credentials or publication."""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parent
# The Go updater authenticated this snapshot and started Python in isolated mode.
sys.path.insert(0, str(ROOT / "builder"))
from coreml import build, check, compiler, models, preflight

OFFLINE = "MAA_MAC_TEST" in os.environ
LABEL = {"skill": "技能", "direction": "朝向", "bars": "血条", "det": "文字检测", "rec": "文字识别"}


def report(line):
    print("MYGO " + line, flush=True)


def inspect_placement(runtime):
    paths = sorted((runtime / "resource/mygo-coreml").glob("*.mlmodelc"))
    data = subprocess.check_output(["/usr/bin/xcrun", "swift", ROOT / "Placement.swift", "--json", *paths],
                                   text=True, timeout=180)
    plan = json.loads(data)
    if plan is None:
        report("计算计划需要 macOS 14.4，将按实际 Core ML 回放验证")
        return None
    if set(plan) != set(LABEL) or not all(plan.values()):
        raise ValueError("Core ML returned an incomplete compute plan")
    for k, name in LABEL.items():
        counts = plan[k]
        report(f"{name}计算计划 · 首选神经网络引擎 {counts.get('ANE', 0)} 层，GPU {counts.get('GPU', 0)} 层，CPU {counts.get('CPU', 0)} 层")
    if not any(plan[k].get("ANE", 0) for k in ("skill", "direction", "bars")):
        raise ValueError("战斗模型均未计划使用神经网络引擎，已跳过切换")
    return plan


def clone(src, dest):
    # APFS copy-on-write. Never modify or link the installed runtime.
    if subprocess.run(["/bin/cp", "-cR", src, dest], stderr=subprocess.DEVNULL).returncode:
        if dest.exists():
            shutil.rmtree(dest)
        shutil.copytree(src, dest, symlinks=True)


def source_tree(source, commit, cache):
    if not re.fullmatch("[0-9a-f]{40}", commit):
        raise ValueError("invalid upstream revision")
    source.mkdir()

    def git(*args):
        subprocess.run(["/usr/bin/git", "-c", "core.hooksPath=/dev/null", *args],
                       cwd=source, check=True, timeout=360, stdin=subprocess.DEVNULL)

    # Only immutable Git objects are reusable. Never import .git/config or hooks.
    git("init", "-q")
    git("remote", "add", "origin", "https://github.com/MaaAssistantArknights/MaaAssistantArknights.git")
    git("sparse-checkout", "init", "--cone")
    git("sparse-checkout", "set", "src/MaaCore", "include", "3rdparty", "tools", "cmake", "resource/onnx", "resource/PaddleOCR")
    objects = source / ".git/objects/pack"
    # Earlier sparse checkouts did not include the OCR weights.
    saved = cache / ("ocr-" + commit)
    if saved.is_symlink():
        raise ValueError("unexpected source cache link")
    if saved.is_dir():
        git("config", "remote.origin.promisor", "true")
        git("config", "remote.origin.partialclonefilter", "blob:none")
        for path in saved.iterdir():
            if (not re.fullmatch(r"pack-[a-f0-9]{40}\.(pack|idx|promisor|rev)", path.name)
                    or not path.is_file() or path.is_symlink()):
                raise ValueError("unexpected Git object pack")
            shutil.copyfile(path, objects / path.name)
        (source / ".git/shallow").write_text(commit + "\n")
        report("复用当前 Alpha 的源码缓存")
    elif OFFLINE:
        raise ValueError("missing offline source fixture")
    else:
        git("fetch", "--quiet", "--no-tags", "--depth=1", "--filter=blob:none", "origin", commit)
    git("checkout", "-q", "--detach", commit)
    if not saved.exists():
        with tempfile.TemporaryDirectory(dir=cache) as d:
            clone(objects, Path(d) / "pack")
            (Path(d) / "pack").rename(saved)
        for old in cache.iterdir():
            if old != saved and re.fullmatch("(ocr-)?[0-9a-f]{40}", old.name) and old.is_dir() and not old.is_symlink():
                shutil.rmtree(old)


def prepare_runtime(job, source, runtime):
    official = Path(job["official"])
    if not re.fullmatch(r"[vA-Za-z0-9.-]+\+mygo\.coreml\.local\.[0-9a-f]{24}", job["version"]):
        raise ValueError("invalid local version")
    expected = preflight.verify(source, SimpleNamespace(commit=job["commit"]))
    build.verify_preflight(official, expected)
    clone(official, runtime)
    if any(f.is_symlink() for f in runtime.rglob("*")):
        raise ValueError("unexpected link in installed runtime")
    (runtime / ".maa-managed").unlink(missing_ok=True)
    paths = models.weights(runtime)
    originals = {}
    for spec in models.SPECS:
        key = spec[0]
        item = job["weights"][key]
        if expected[key] != item["sha256"]:
            # Test against the actual overlay, but keep the immutable base
            # unchanged when publishing so removing that overlay still works.
            backup = ROOT / (key + ".orig")
            paths[key].rename(backup)
            originals[paths[key]] = backup
            shutil.copyfile(item["path"], paths[key])
            if preflight.check_model(paths[key], spec) != item["sha256"]:
                raise ValueError("resource changed during conversion")
    return originals


def stage_models(runtime, cache, header):
    # Only promote freshly converted models after their replay succeeds. Old
    # weights remain reusable if a long-running build gets preempted.
    staged = ROOT / "models"
    staged.mkdir()
    changed = []
    for name, key in models.cache_ids(runtime).items():
        entry = cache / name
        if entry.is_symlink() or (entry / "identity.json").is_symlink():
            raise ValueError("unexpected cached model link")
        try:
            data = json.loads((entry / "identity.json").read_bytes())
            if data["key"] == key:
                bundle = entry / (name + ".mlmodelc")
                if bundle.is_symlink() or models.hashes(bundle) != data["files"]:
                    raise ValueError("invalid compiled model")
                clone(entry, staged / name)
                continue
        except FileNotFoundError:
            pass
        except (KeyError, TypeError, ValueError):
            report(f"{LABEL[name]}缓存校验失败，将重新转换")
        changed.append(name)
    # The pinned converter handles each cache miss separately. Show the plan
    # before conversion starts, including cold or invalidated caches.
    plan = []
    if changed:
        plan.append("转换" + "、".join(LABEL[k] for k in changed) + "模型")
    reused = [label for k, label in LABEL.items() if k not in changed]
    if reused:
        plan.append("复用" + "、".join(reused) + "模型")
    report("4/7 · " + "，".join(plan))
    return models.prepare(runtime, staged, header), changed


def replay(runtime, cache):
    # Keep only the digest-checked PNGs. A cancelled curl cannot poison retries.
    fixtures = ROOT / "fixtures"
    fixtures.mkdir()
    for case in check.CASES:
        file = case["name"] + ".png"
        path = cache / file
        if path.is_file() and not path.is_symlink() and models.digest(path) == case["sha256"]:
            shutil.copyfile(path, fixtures / file)
        elif OFFLINE:
            raise ValueError("missing offline replay fixture")
    counts = check.verify(runtime, fixtures)
    for case in check.CASES:
        file = case["name"] + ".png"
        (fixtures / file).replace(cache / file)
    return counts


def main():
    job = json.loads((ROOT / "job.json").read_text())
    cache = Path(job["cache"])
    source = ROOT / "upstream"
    runtime = ROOT / job["version"]
    downloads = cache / "downloads"
    if OFFLINE:
        for name in ("utils.tar.gz", "deps.tar.xz", compiler.ARCHIVE + ".tar.gz"):
            if not (downloads / name).is_file():
                raise ValueError("missing offline dependency: " + name)
    report("3/7 · 检查官方源码、依赖与 ONNX 输入输出…")
    source_tree(source, job["commit"], cache / "source")
    originals = prepare_runtime(job, source, runtime)
    build.prepare_source(source, downloads)
    core = source / "src/MaaCore"
    subprocess.run(["/usr/bin/patch", "-f", "-F", "0", "-p1", "-i", ROOT / "ocr.patch"],
                   cwd=core, stdin=subprocess.DEVNULL, check=True)
    with (core / "MacOcr.h").open("xb") as dest:
        dest.write((ROOT / "MacOcr.h").read_bytes())
    report("4/7 · 转换变更的 Core ML 模型，核对神经网络计算计划…")
    identities, changed = stage_models(runtime, cache / "models", source / "src/MaaCore/MacModelHashes.h")
    if any(identities[k]["onnx"] != v["sha256"] for k, v in job["weights"].items()):
        raise ValueError("converted weights do not match the selected layers")
    plan = inspect_placement(runtime)
    report("5/7 · 增量编译 MaaCore 和 MaaUtils…")
    work = ROOT / "work"
    work.mkdir()
    stats = compiler.compile_core(source, work / "build", runtime.name, cache / "objects", build.PINS,
                                  parallel=max(1, min(6, (os.cpu_count() or 4) - 2)), downloads=downloads)
    build.install_libraries(work / "build", runtime)
    report("6/7 · 离线回放战斗、基建文字、宿舍时钟与模型回退…")
    checks = replay(runtime, cache / "fixtures")
    for name in changed:
        entry = cache / "models" / name
        if entry.exists():
            entry.rename(ROOT / ("old-" + name))
        (ROOT / "models" / name).rename(entry)
    for path, backup in originals.items():
        backup.replace(path)
    result = dict(version=runtime.name, commit=job["commit"], checks=checks, compiler=stats,
                  weights={k: v["onnx"] for k, v in identities.items()}, placement=plan)
    (ROOT / "verified.json").write_text(json.dumps(result))
    report("回放通过 · Core ML 调用次数 " + "、".join(
        f"{name} {n}" for name, n in zip(LABEL.values(), checks["native"]["hits"], strict=True)))


if __name__ == "__main__":
    main()
