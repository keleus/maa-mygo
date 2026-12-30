"""Offline regression tests for the local builder's Git and replay inputs."""
import hashlib
import importlib.util
import os
from pathlib import Path
import shutil
import subprocess
import sys
from types import SimpleNamespace
import unittest
from unittest.mock import patch

sys.dont_write_bytecode = True
from test_support import isolated_test

SCRIPT = Path(__file__).resolve().parents[1] / "internal/update/localbuilder/run.py"
UPSTREAM = "https://github.com/MaaAssistantArknights/MaaAssistantArknights.git"


def load_builder():
    spec = importlib.util.spec_from_file_location("local_builder", SCRIPT)
    builder = importlib.util.module_from_spec(spec)
    # The pinned converter is downloaded at runtime. Exercise Git without it.
    models = SimpleNamespace(weights=lambda root: {"rec": root / "resource/PaddleOCR/rec/inference.onnx"},
                             digest=lambda path: hashlib.sha256(path.read_bytes()).hexdigest())
    coreml = SimpleNamespace(models=models, check=SimpleNamespace(), compiler=None,
                             build=SimpleNamespace(validate_source=lambda source, target: None))
    with patch.dict(sys.modules, coreml=coreml), patch.object(sys, "path", sys.path.copy()):
        spec.loader.exec_module(builder)
    return builder


class LocalSource(unittest.TestCase):
    def setUp(self):
        self.home, env = self.enterContext(isolated_test(runtime=False))
        self.remote = self.home / "remote"
        env.update(GIT_ALLOW_PROTOCOL="file", GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL="/dev/null",
                   GIT_CONFIG_COUNT="1", GIT_CONFIG_KEY_0=f"url.{self.remote.as_uri()}.insteadOf",
                   GIT_CONFIG_VALUE_0=UPSTREAM)
        self.enterContext(patch.dict(os.environ, env))
        self.builder = load_builder()
        self.builder.ROOT = self.home
        self.builder.OFFLINE = False
        self.cache = self.home / "cache"
        self.cache.mkdir()

    def test_sparse_checkout_and_offline_reuse(self):
        b = self.builder
        self.remote.mkdir()
        b.git(self.remote, "init", "-q")
        b.git(self.remote, "config", "uploadpack.allowFilter", "true")
        official = self.home / "official"
        model = b.models.weights(official)["rec"]
        for root in (official, self.remote):
            path = b.models.weights(root)["rec"]
            path.parent.mkdir(parents=True)
            path.write_bytes(b"original model")
        for name in ("src/MaaCore/core.cpp", "tools/unrelated", "resource/PaddleOCR/rec/unused"):
            path = self.remote / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(name)
        b.git(self.remote, "add", ".")
        b.git(self.remote, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "base")
        commit = b.git(self.remote, "rev-parse", "HEAD")
        first = self.home / "first"
        b.source_tree(first, commit, self.cache, official)
        self.assertTrue((first / "src/MaaCore/core.cpp").is_file())
        self.assertFalse((first / "tools/unrelated").exists())
        self.assertFalse((first / "resource/PaddleOCR/rec/unused").exists())
        blob = b.git(first, "hash-object", str(model))
        packs = self.cache / ("code-" + commit)
        for index in packs.glob("*.idx"):
            self.assertNotIn(blob, b.git(first, "verify-pack", "-v", str(index)))
        shutil.rmtree(self.remote)
        b.OFFLINE = True
        second = self.home / "second"
        b.source_tree(second, commit, self.cache, official)
        self.assertEqual(b.models.weights(second)["rec"].read_bytes(), model.read_bytes())
        model.write_bytes(b"wrong model")
        with self.assertRaisesRegex(ValueError, "模型与源码版本不一致"):
            b.source_tree(self.home / "wrong", commit, self.cache, official)

    def test_retry_transient_failures_only(self):
        b = self.builder
        tls = subprocess.CalledProcessError(128, "git", stderr=b"fatal: TLS connect error")
        invalid = subprocess.CalledProcessError(128, "git", stderr=b"fatal: bad revision")
        with patch.object(b.time, "sleep"), patch.object(b, "git") as git:
            git.side_effect = [tls, "ok"]
            self.assertEqual(b.git_download(self.home, ["checkout"], "检出"), "ok")
            self.assertIn("http.version=HTTP/1.1", git.call_args.args)
            for offline, error, attempts in ((False, tls, 3), (False, invalid, 1), (True, tls, 1)):
                git.reset_mock()
                git.side_effect = error
                b.OFFLINE = offline
                with self.assertRaisesRegex(RuntimeError, "获取失败"):
                    b.git_download(self.home, ["fetch"], "获取")
                self.assertEqual(git.call_count, attempts)

    def test_resumable_dependency(self):
        spec = importlib.util.spec_from_file_location("downloads", SCRIPT.with_name("downloads.py"))
        downloads = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(downloads)
        dest = self.cache / "test.whl"
        part = self.cache / "test.whl.part"
        pin = {"sha256": hashlib.sha256(b"abcdef").hexdigest()}

        def fetch(args, **kwargs):
            self.assertIn("-C", args)
            self.assertFalse(dest.exists())
            if not part.exists():
                part.write_bytes(b"abc")
                return subprocess.CompletedProcess(args, 18, b"200")
            self.assertEqual(part.read_bytes(), b"abc")
            part.write_bytes(b"abcdef")
            return subprocess.CompletedProcess(args, 0, b"206")

        with patch.object(downloads.subprocess, "run", side_effect=fetch) as curl, patch.object(downloads.time, "sleep"):
            with self.assertRaisesRegex(ValueError, "离线测试"):
                downloads.dependency("unused", dest, pin)
            curl.assert_not_called()
            with patch.object(downloads, "os", SimpleNamespace(environ={})):
                downloads.dependency("unused", dest, pin)
            self.assertFalse(part.exists())
            self.assertEqual(dest.read_bytes(), b"abcdef")
            downloads.dependency("unused", dest, pin)
            dest.write_bytes(b"corrupt")
            with self.assertRaisesRegex(ValueError, "校验失败"):
                downloads.dependency("unused", dest, pin)
            self.assertEqual(curl.call_count, 2)

    def test_partial_replay_download(self):
        b = self.builder
        def interrupted(folder):
            (folder / "good.png").write_bytes(b"ok")
            (folder / "bad.png").write_bytes(b"partial")
            raise TimeoutError
        b.check.samples = interrupted
        b.check.CASES = [dict(name=name, sha256=hashlib.sha256(b"ok").hexdigest()) for name in ("good", "bad")]
        with self.assertRaises(TimeoutError):
            b.prepare_fixtures(self.cache)
        self.assertEqual((self.cache / "good.png").read_bytes(), b"ok")
        self.assertFalse((self.cache / "bad.png").exists())


if __name__ == "__main__":
    unittest.main()
