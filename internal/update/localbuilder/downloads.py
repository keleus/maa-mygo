"""Fetch pinned build inputs. Only complete, verified files enter the build."""
from concurrent.futures import ThreadPoolExecutor
import hashlib
import os
from pathlib import Path
import subprocess
import time


def digest(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def dependency(url, path, pin):
    partial = path.with_name(path.name + ".part")
    for file in (path, partial):
        if file.is_symlink() or (file.exists() and (not file.is_file() or file.stat().st_nlink != 1)):
            raise ValueError(f"无效的依赖缓存文件 · {file.name}")
    if path.exists():
        if digest(path) != pin["sha256"]:
            raise ValueError(f"依赖校验失败 · {path.name}")
        return
    if "MAA_MAC_TEST" in os.environ:
        raise ValueError(f"离线测试缺少依赖 · {path.name}")
    if partial.exists() and digest(partial) == pin["sha256"]:
        partial.replace(path)
        return

    # curl's own --retry may truncate a partial response. Start a new request
    # from the last byte written, including after cancellation of a prior build.
    name = path.name.split("-")[0] if path.suffix == ".whl" else path.name
    for attempt in range(8):
        size = partial.stat().st_size if partial.exists() else 0
        action = f"从 {size / (1 << 20):.1f} MiB 续传" if size else "下载"
        print(f"MYGO {action} {name}…", flush=True)
        result = subprocess.run(["/usr/bin/curl", "-q", "-fsSL", "--http1.1", "--proto", "=https",
                                 "--connect-timeout", "15", "--max-time", "900", "--speed-limit", "1024",
                                 "--speed-time", "30", "--max-filesize", str(128 << 20),
                                 "-C", "-", "-o", partial, "-w", "%{http_code}", url], stdout=subprocess.PIPE)
        if result.returncode == 0:
            if digest(partial) == pin["sha256"]:
                partial.replace(path)
                return
            partial.unlink()
            if not size:
                raise ValueError(f"依赖校验失败 · {path.name}")
        elif size and (result.returncode == 33 or result.stdout == b"416"):
            # The server does not support ranges. Retry a clean download.
            partial.unlink()
        else:
            transient = (result.returncode in (5, 6, 7, 18, 28, 35, 52, 55, 56)
                         or result.stdout in (b"408", b"429") or result.stdout.startswith(b"5"))
            if not transient or attempt == 7:
                result.check_returncode()
        time.sleep(min(2 ** attempt, 8))
    raise ValueError(f"依赖下载未完成 · {path.name}")


def prepare_wheels(root, cache):
    # The wheel URLs match the pinned Apple Silicon Python environment.
    # The independent hashes come from the authenticated builder snapshot.
    requirements = root / "builder/coreml/requirements.txt"
    pins = {}
    for line in requirements.read_text().splitlines():
        package, sha = line.split(" --hash=sha256:")
        name, version = package.split("==")
        pins[name.replace("-", "_"), version] = sha
    jobs = []
    for relative in (root / "wheels.txt").read_text().splitlines():
        file = Path(relative).name
        name, version, _ = file.split("-", 2)
        jobs.append(("https://files.pythonhosted.org/packages/" + relative, cache / file,
                     {"sha256": pins.pop((name, version))}))
    if pins:
        raise ValueError("模型转换工具清单不完整")
    with ThreadPoolExecutor(max_workers=3) as pool:
        results = [pool.submit(dependency, *job) for job in jobs]
        for result in results:
            result.result()
