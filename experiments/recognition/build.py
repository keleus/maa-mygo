"""Build an arm64 test-only core from the exact revision of the CPU baseline."""
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import shutil
import subprocess
import sys

from fixtures import fetch

HERE = Path(__file__).resolve().parent
VERSION = "v6.24.0-beta.1-5-g1b82605302"
REV = "1b82605302a9c041ea080f3e3093623d59b06de6"
SOURCES = {
    "upstream.tar.gz": (
        "https://codeload.github.com/MaaAssistantArknights/MaaAssistantArknights/tar.gz/" + REV,
        "17c45707f5b4a5fdd7bb008e7e7669a3a90e6eb5dbb4cc0626b0b170aa21f57d"),
    "utils.tar.gz": (
        "https://codeload.github.com/MaaXYZ/MaaUtils/tar.gz/f093a19d07db89f2a03bf0ec50c2061a49758783",
        "fbdfd3e96a669bd6445979001c49dab27f07a8f3072192f9873b69e0c2c4d849"),
    "deps.tar.xz": (
        "https://github.com/MaaAssistantArknights/MaaDeps/releases/download/v2.15.2/MaaDeps-arm64-osx.tar.xz",
        "5e1cfa9801a707b6e9c96c1459207c6202d7058150fac591d55d5a6aef1cd1bc"),
}


def build(home, env, fp16, mac_only=False):
    if not (home / ".maamac-test").is_file() or env["MAA_MAC_HOME"] != str(home):
        raise ValueError("build must run inside isolated_test")
    env = dict(env, TMPDIR=str(home), CLANG_MODULE_CACHE_PATH=str(home / "modules"),
               SWIFT_MODULECACHE_PATH=str(home / "swift-modules"))
    env.pop("MYGO_BENCH_FP16", None)
    env["MYGO_BENCH_MAC_ONLY"] = str(int(mac_only))
    if fp16:
        env["MYGO_BENCH_FP16"] = "1"

    def run(*cmd, cwd=home, **kw):
        subprocess.run(cmd, cwd=cwd, env=env, check=True, **kw)

    def download(name):
        url, checksum = SOURCES[name]
        fetch(env, home / name, url, checksum, 350 << 20)

    print(f"Fetching and verifying MaaCore {REV[:10]}, MaaUtils and MaaDeps 2.15.2", flush=True)
    with ThreadPoolExecutor(max_workers=3) as pool:
        list(pool.map(download, SOURCES))
    source = home / "source"
    source.mkdir()
    parts = ("src/MaaCore", "include", "3rdparty", "src/MaaUtils", "CMakeLists.txt", "cmake",
             "CMakePresets.json", "tools/maadeps-download.py")
    run("/usr/bin/tar", "-xf", "upstream.tar.gz", "--strip-components=1", "-C", source,
        *(f"MaaAssistantArknights-{REV}/{p}" for p in parts))
    utils = source / "src/MaaUtils"
    run("/usr/bin/tar", "-xf", "utils.tar.gz", "--strip-components=1", "-C", utils)
    (utils / "MaaDeps").mkdir(exist_ok=True)
    run("/usr/bin/tar", "-xf", "deps.tar.xz", "-C", utils / "MaaDeps")

    core = source / "src/MaaCore"
    run("/usr/bin/patch", "-p1", "-i", HERE / "core.patch", cwd=core)
    for name in ("BattleProbe.cpp", "FrameOcr.cpp", "MacModels.h", "MacModels.mm", "MacOcr.h", "MacBars.h"):
        shutil.copyfile(HERE / name, core / name)
    print("Building isolated Apple Silicon MaaCore", flush=True)
    with (home / "build.log").open("w+") as log:
        try:
            run("cmake", "-S", source, "-B", "build", "-G", "Ninja", "-DCMAKE_BUILD_TYPE=Release",
                f"-DMAA_HASH_VERSION={VERSION}-mygo-perf", "-DWITH_MAC_SCK=ON", "-DWITH_EXTRA_CALLERS=ON",
                "-DCMAKE_OSX_ARCHITECTURES=arm64", "-DCMAKE_OSX_DEPLOYMENT_TARGET=14.0",
                stdout=log, stderr=subprocess.STDOUT)
            run("nice", "-n", "7", "cmake", "--build", "build", "--target", "MaaCore", "--parallel", "5",
                stdout=log, stderr=subprocess.STDOUT)
        except subprocess.CalledProcessError:
            log.seek(0)
            print(log.read()[-4000:], file=sys.stderr)
            raise
    run(sys.executable, "-B", HERE / "compile_models.py")
    run("xcrun", "swift", HERE.parents[1] / "internal/update/localbuilder/Placement.swift",
        *sorted((home / "apple").glob("*.mlmodelc")))
    return home / "build/bin"


def stage_macos(snapshot, home, core, env):
    """Assemble and verify only the candidate arm64 runtime in a fresh clone."""
    if (not (home / ".maamac-test").is_file() or env["MAA_MAC_HOME"] != str(home)
            or core.resolve().parent != home / "runtime" or home == snapshot):
        raise ValueError("refusing to stage outside an isolated worker")
    libraries = sorted(core.rglob("*.dylib"))
    if {lib.name for lib in libraries} != {
        "libMaaCore.dylib", "libMaaUtils.dylib", "libfastdeploy_ppocr.dylib",
        "libonnxruntime.1.29.0.dylib", "libopencv_world4.4.12.0.dylib", "libwebgpu_dawn.dylib",
    } or len(libraries) != 6:
        raise ValueError("unexpected runtime library set")

    def archs(path):
        return subprocess.check_output(["/usr/bin/lipo", "-archs", path], env=env, text=True).split()

    for lib in libraries:
        if lib.is_symlink() or lib.resolve().parent != core:
            raise ValueError(f"unexpected library location {lib}")
        if archs(lib) != ["arm64"]:
            staged = lib.with_suffix(".arm64")
            subprocess.run(["/usr/bin/lipo", lib, "-thin", "arm64", "-output", staged], env=env, check=True)
            staged.replace(lib)
        if archs(lib) != ["arm64"]:
            raise ValueError(f"incorrect architecture in {lib}")
        subprocess.run(["/usr/bin/codesign", "--verify", "--strict", lib], env=env, check=True)
    target = home / "apple"
    target.mkdir()
    for name in ("skill", "direction", "bars"):
        filename = ("skillNN" if name == "skill" else name) + ".mlmodelc"
        shutil.copytree(snapshot / "apple" / filename, target / (name + ".mlmodelc"))
    env["MYGO_ML_DIR"] = str(target)
