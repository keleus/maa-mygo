"""Offline Vision check with generated clocks and cloned MaaCore icons. Requires Pillow."""
import json
import os
from pathlib import Path
import shutil
import subprocess

from PIL import Image, ImageDraw, ImageFont
from test_support import isolated_test

repo = Path(__file__).resolve().parents[1]
with isolated_test() as (folder, env):
    runtime = json.loads((folder / "installation.json").read_text())["active"]
    icons = folder / "runtime" / runtime["core"] / "resource/template/InfrastPic"
    for sub in ("Facilities", "Smiley"):
        shutil.copytree(icons / sub, folder / "icons" / sub)
    font = ImageFont.truetype("/System/Library/Fonts/Menlo.ttc", 17)
    for key, rows in [("top", [192, 332, 472]), ("bottom", [457, 596])]:
        frame = Image.new("RGB", (1280, 720), (35, 35, 35))
        draw = ImageDraw.Draw(frame)
        for i, y in enumerate(rows):
            draw.text((1145, y), f"0{i}:23:45", font=font, anchor="mm", fill=(250, 250, 250))
        frame.save(folder / (key + ".png"))
    # Keep the toolchain available in the private macOS home.
    env["CARGO_HOME"] = os.getenv("CARGO_HOME", str(Path.home() / ".cargo"))
    env["RUSTUP_HOME"] = os.getenv("RUSTUP_HOME", str(Path.home() / ".rustup"))
    subprocess.run(["cargo", "test", "--locked", "scan_isolated_fixture", "--", "--ignored"],
                   env=env, cwd=repo, check=True, timeout=300)
