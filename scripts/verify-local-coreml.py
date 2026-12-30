# /// script
# requires-python = ">=3.11"
# dependencies = ["numpy==2.2.6", "opencv-python-headless==4.12.0.88"]
# ///
"""Build twice offline from a trusted Alpha cache and optionally replay public samples."""
import argparse
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys

sys.dont_write_bytecode = True
from coreml_replay import replay
from test_support import go_test, isolated_test

ROOT = Path(__file__).resolve().parents[1]


def check_copy(root):
    # uv creates a minor-version alias pointing to the absolute install path.
    # The test requests an exact Python patch, so it does not need that alias.
    alias = root / "python/cpython-3.13-macos-aarch64-none"
    if alias.parent.is_dir() and not alias.parent.is_symlink() and alias.is_symlink():
        alias.unlink()
    for item in root.rglob("*"):
        if item.is_symlink() and not item.resolve().is_relative_to(root):
            raise ValueError(f"fixture link leaves the isolated copy: {item.name}")


def verify(seed, variant, samples, cold, change):
    rt = json.loads((seed / "installation.json").read_bytes())["active"]
    version = rt["core"].split("+mygo.coreml.local.")[0]
    if (not rt.get("ci_run") or not re.fullmatch("[0-9a-f]{40}", rt.get("ci_commit", ""))
            or not re.fullmatch(r"v[0-9][A-Za-z0-9.-]+", version)):
        raise ValueError("expected an Alpha installation with an exact CI commit")
    source = seed / "runtime" / version
    tools = seed / "coreml-cache"
    go = json.loads(subprocess.check_output(["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"]))
    with isolated_test(runtime=False) as (home, env):
        env.update(go, MAA_MAC_CORE_TEST="local-coreml", CGO_ENABLED="0", GOTMPDIR=str(home))
        (home / "runtime").mkdir()
        for src, dest in ((source, home / "runtime" / version), (tools, home / "coreml-cache")):
            if src.is_symlink() or not src.is_dir():
                raise ValueError("missing or invalid test source")
            subprocess.run(["/bin/cp", "-cR", src, dest], env=env, check=True)
            check_copy(dest)
        # Swift module caches record absolute paths and cannot be relocated.
        shutil.rmtree(home / "coreml-cache/swift", ignore_errors=True)
        env["MYGO_TEST_CHANGE"] = change
        if cold:
            for name in ("models", "objects"):
                cached = home / "coreml-cache" / name
                if cached.exists():
                    shutil.rmtree(cached)
            env["MYGO_TEST_COLD_BUILD"] = "1"
        if variant:
            shutil.copyfile(variant, home / "variant.onnx")
        rt.update(core=version, resource="", ota="")
        (home / "installation.json").write_text(json.dumps({"active": rt, "previous": None}))
        subprocess.run(["go", "build", "-tags=mygo_nowebview", "-o", home / "maa-mygo", "./cmd/maa-mygo"],
                       cwd=ROOT, env=env, check=True)
        print(go_test("update", "TestCompileLocalCoreML", env, timeout=600), flush=True)
        if samples:
            subprocess.run([home / "maa-mygo", "--rollback"], cwd=home, env=env, check=True)
            active = json.loads((home / "installation.json").read_bytes())["active"]
            if (not active["core"].startswith(version + "+mygo.coreml.local.")
                    or active["resource"] != "2099-12-31 00:00:00"):
                raise ValueError("rollback did not restore the optimized runtime and updated weights")
            replay(home, env, {**go, "CGO_ENABLED": "0"}, samples=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--seed", required=True, type=Path, help="trusted profile containing an official Alpha and its local build cache")
    variants = parser.add_mutually_exclusive_group()
    variants.add_argument("--change", choices=["skill", "direction", "bars", "det", "rec"], default="skill",
                          help="change one model's metadata and verify independent conversion and rollback")
    variants.add_argument("--skill", type=Path, help="optional compatible replacement for skill_ready_cls.onnx")
    parser.add_argument("--samples", action="store_true", help="download seven checksummed samples to test the active overlay")
    parser.add_argument("--cold", action="store_true", help="start without compiled models, objects or Swift modules in the private copy")
    args = parser.parse_args()
    verify(args.seed.resolve(), args.skill, args.samples, args.cold, args.change)
