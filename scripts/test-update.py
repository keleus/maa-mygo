"""Verify the packaged client without running, replacing or opening an app."""
import os
from pathlib import Path
import subprocess

from test_support import isolated_test

repo = Path(__file__).resolve().parents[1]
with isolated_test(runtime=False) as (_, env):
    env["CARGO_HOME"] = os.getenv("CARGO_HOME", str(Path.home() / ".cargo"))
    env["RUSTUP_HOME"] = os.getenv("RUSTUP_HOME", str(Path.home() / ".rustup"))
    subprocess.run(["cargo", "test", "--release", "--locked", "update::",
                    "--", "--include-ignored"], cwd=repo, env=env, check=True)
