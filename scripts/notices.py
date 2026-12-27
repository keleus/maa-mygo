"""Collect the locked target dependency inventory and the notices Cargo shipped."""
import json
from pathlib import Path
import subprocess

host = next(line.split()[1] for line in subprocess.check_output(
    ["rustc", "-vV"], text=True).splitlines() if line.startswith("host:"))
data = json.loads(subprocess.check_output([
    "cargo", "metadata", "--offline", "--locked", "--format-version", "1",
    "--filter-platform", host
]))
print("MaaMac / Rust packages for", host)
print("Includes build-time dependencies. See also the licenses folder for icon notices.")
print("MaaCore and game resources are downloaded separately from MaaAssistantArknights.")
print()
notices = {}
for package in sorted(data["packages"], key=lambda p: (p["name"], p["version"])):
    if package["name"] == "maa-mac":
        continue
    key = package["name"] + " " + package["version"]
    print(key, "|", package["license"] or "see package license", "|",
          package.get("repository") or "https://crates.io/crates/" + package["name"])
    root = Path(package["manifest_path"]).parent
    for path in sorted(root.iterdir()):
        if not path.is_file() or not path.name.lower().startswith(
            ("license", "licence", "copying", "notice", "copyright")
        ):
            continue
        text = path.read_text(encoding="utf-8", errors="replace").strip()
        if text:
            notices.setdefault(text, []).append(key)
for body, packages in notices.items():
    print("\n" + "-" * 72)
    print(", ".join(packages) + "\n")
    print(body)
