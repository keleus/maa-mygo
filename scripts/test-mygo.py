#!/usr/bin/env python3
"""Run the client's headless tests, optionally with a Rust binary and a cloned core."""
import argparse
from copy import deepcopy
import json
import os
from pathlib import Path
import select
import subprocess
import sys
import time

from mygo_support import ROOT, client_binary
from test_support import completion_adb, isolated_test

A = "b0bfe87f-f5d9-4c53-91b8-b21733ece301"
B = "bb644366-e36b-4afc-aa34-eaa960f32d36"
SECRET = "sentinel-no-push-to-worker"


def go_environment():
    # The temporary HOME must not hide the developer's existing toolchain or
    # cause a fresh dependency download on each isolated command.
    env = {**os.environ, "CGO_ENABLED": "0"}
    data = subprocess.check_output(["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"],
                                   cwd=ROOT, env=env)
    return {**json.loads(data), "CGO_ENABLED": "0", "GOENV": "off"}


def unit():
    go = go_environment()
    for cmd in [["go", "vet", "-tags=mygo_nowebview", "./..."],
                ["go", "test", "-count=1", "-tags=mygo_nowebview", "./..."]]:
        with isolated_test(runtime=False) as (_, env):
            subprocess.run(cmd, cwd=ROOT, env={**env, **go}, check=True)
    subprocess.run([sys.executable, "-B", ROOT / "scripts/test-client-bundle.py"], check=True)


def call(folder, env, binary, *args, reject=False):
    r = subprocess.run([binary, *args], env=env, cwd=folder, timeout=60,
                       stdin=subprocess.DEVNULL, text=True, capture_output=True)
    assert SECRET not in r.stdout + r.stderr
    assert (r.returncode != 0) == reject, (args[0], r.stderr[-500:])
    return r


def round_trip(binary, rust):
    with isolated_test() as (folder, env):
        manifest = folder / "installation.json"
        original = manifest.read_bytes()
        active = json.loads(original)["active"]
        library = folder / "runtime" / active["core"] / "libMaaCore.dylib"
        info = library.stat()
        adb, commands = completion_adb(folder)
        path = folder / "settings.json"
        call(folder, env, rust, "--init")
        settings = json.loads(path.read_bytes())
        p = settings["profiles"][0]
        p["device"].update(adb=str(adb), address="fixture", touch="adb")
        p["push"] = {"bark": {"enabled": True, "target": SECRET}}
        p["tasks"] = [
            {"kind": "Fight", "name": "同名", "id": A, "enabled": True,
             "params": {"stage": "1-7", "times": 2, "backup_stages": ["CE-6"],
                        "unknown": [{"n": 9007199254740993}]}},
            {"kind": "Fight", "name": "同名", "id": B, "enabled": False,
             "params": {"stage": "CE-6", "times": 9}},
        ]
        clock = {"enabled": False, "time": "07:00", "days": [True] * 7}
        p["timers"] = [clock, dict(clock, task_ids=[]), dict(clock, task_ids=[A])]
        path.write_text(json.dumps(settings, ensure_ascii=False))
        call(folder, env, rust, "--init")
        expected = deepcopy(json.loads(path.read_bytes()))
        tasks = expected["profiles"][0]["tasks"]
        tasks[0]["params"]["times"] = 3
        tasks.reverse()
        assert "核心加载验证通过" in call(folder, env, binary, "--probe-runtime", json.dumps(active)).stdout
        check = call(folder, env, binary, "--verify-task", B)
        assert check.stdout.count("已验证 · Fight") == 1
        call(folder, env, binary, "--verify-task", "no-such-uuid", reject=True)
        subprocess.run(["go", "test", "-count=1", "-tags=maacore_integration,mygo_nowebview",
                        "-run", "^TestClientRoundTrip$", "./internal/ui"], cwd=ROOT, check=True,
                       env={**env, **go_environment(), "MAA_MAC_BIN": str(binary)})
        call(folder, env, rust, "--init")
        assert json.loads(path.read_bytes()) == expected, "v1 read-back lost settings"
        assert not commands.read_bytes(), "verification contacted an ADB device"
        assert original == manifest.read_bytes(), "client rewrote selected layers"
        current = library.stat()
        assert (current.st_ino, current.st_size, current.st_mtime_ns) == (
            info.st_ino, info.st_size, info.st_mtime_ns), "core file replaced"
        print(f"{rust.name} → MyGo UI → isolated worker → {rust.name} passed · {active['core']}", flush=True)


def lock_pair(owner, contender):
    with isolated_test() as (folder, env):
        adb, _ = completion_adb(folder)
        call(folder, env, owner, "--init")
        path = folder / "settings.json"
        doc = json.loads(path.read_bytes())
        doc["profiles"][0]["device"].update(adb=str(adb), address="fixture", touch="adb")
        path.write_text(json.dumps(doc))
        original = path.read_bytes()
        with subprocess.Popen([owner, "--control"], env=env, cwd=folder, stdin=subprocess.PIPE,
                              stdout=subprocess.PIPE, stderr=subprocess.PIPE) as proc:
            try:
                response = b""
                deadline = time.monotonic() + 30
                while b'"ready":true' not in response:
                    left = deadline - time.monotonic()
                    if left <= 0 or not select.select([proc.stdout], [], [], left)[0]:
                        raise TimeoutError("no simulated control handshake")
                    chunk = os.read(proc.stdout.fileno(), 8192)
                    if not chunk:
                        raise RuntimeError("control session exited without a handshake")
                    response += chunk
                assert "已有实例" in call(folder, env, contender, "--init", reject=True).stderr
                assert path.read_bytes() == original
                proc.communicate(b'{"op":"quit"}\n', timeout=10)
                assert proc.returncode == 0
            finally:
                if proc.poll() is None:
                    proc.kill()
                    proc.wait()
        call(folder, env, contender, "--init")
        print(f"Exclusive lock passed · {owner.name} → {contender.name}", flush=True)


def integration():
    binary = client_binary()
    rust = Path(os.getenv("MAA_MAC_RUST_BIN", ROOT / "target/release/maa-mac")).resolve()
    if not binary.is_file() or not os.access(binary, os.X_OK):
        raise SystemExit(f"Missing executable {binary}")
    env = {**os.environ, "MAA_MAC_BIN": str(binary)}
    subprocess.run([sys.executable, "-B", ROOT / "scripts/test-isolation.py"], env=env, check=True)
    if rust.is_file() and not binary.samefile(rust):
        env["MAA_MAC_RUST_BIN"] = str(rust)
        subprocess.run([sys.executable, "-B", ROOT / "scripts/test-mygo-compat.py"], env=env, check=True)
        round_trip(binary, rust)
        lock_pair(binary, rust)
        lock_pair(rust, binary)
    else:
        round_trip(binary, binary)
        lock_pair(binary, binary)
    for name in ("verify-core.py", "test-control.py", "test-completion.py", "test-copilot.py", "test-daily.py"):
        subprocess.run([sys.executable, "-B", ROOT / "scripts" / name], env=env, check=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--integration", action="store_true", help="run Mac-only integration tests after unit checks")
    parser.add_argument("--ui", action="store_true", help="only run headless desktop tests")
    parser.add_argument("--bench", action="store_true", help="measure local editing, idle service and frame allocations")
    args = parser.parse_args()
    if args.bench:
        with isolated_test(runtime=False) as (_, env):
            subprocess.run(["go", "test", "-tags=mygo_nowebview", "-run=^$", "-count=5",
                            "-bench=^Benchmark(LoadDraft|IdleStatus|IdleTick|WorkerFrame|FrameFromBGR)$",
                            "-benchmem", "-benchtime=300ms", "./internal/ui", "./internal/workbench",
                            "./internal/maacore", "./internal/rest"], cwd=ROOT, check=True,
                           env={**env, **go_environment()})
        sys.exit(0)
    if args.ui:
        with isolated_test(runtime=False) as (_, env):
            subprocess.run(["go", "test", "-tags=mygo_nowebview", "-count=1", "./internal/ui", "./internal/workbench"], cwd=ROOT, env={**env, **go_environment()}, check=True)
        sys.exit(0)
    unit()
    if args.integration:
        integration()
