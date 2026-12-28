"""Isolated unit tests for scripts/check-client-bundle.py using synthetic .app bundles."""
from __future__ import annotations

import json
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys
import zipfile

from test_support import isolated_test

ROOT = Path(__file__).resolve().parents[1]
CHECKER = ROOT / "scripts/check-client-bundle.py"
PACKAGE_SH = ROOT / "scripts/package.sh"


def run_checker(target: Path, env: dict[str, str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, "-B", str(CHECKER), str(target)],
        env=env,
        text=True,
        capture_output=True,
        timeout=15,
    )


def build_base_app(
    parent: Path,
    name: str = "MaaMyGO.app",
    *,
    bundle_id: str = "local.maamac.desktop",
    executable: str = "MaaMyGO",
    plist_fmt: plistlib.PlistFormat = plistlib.FMT_XML,
) -> Path:
    app = parent / name
    (app / "Contents/MacOS").mkdir(parents=True)
    (app / "Contents/Resources/licenses").mkdir(parents=True)
    (app / "Contents/_CodeSignature").mkdir(parents=True)

    plist_data = {
        "CFBundleExecutable": executable,
        "CFBundleIdentifier": bundle_id,
        "CFBundleName": "MaaMac",
        "CFBundlePackageType": "APPL",
        "CFBundleShortVersionString": "0.3.6",
    }
    (app / "Contents/Info.plist").write_bytes(plistlib.dumps(plist_data, fmt=plist_fmt))
    exe = app / "Contents/MacOS" / executable
    exe.write_bytes(b"#!/bin/sh\nexit 0\n")
    exe.chmod(0o755)

    (app / "Contents/_CodeSignature/CodeResources").write_text("<plist/>", encoding="utf-8")
    (app / "Contents/embedded.provisionprofile").write_bytes(b"profile")
    (app / "Contents/Resources/MaaMac.icns").write_bytes(b"icns")
    (app / "Contents/Resources/LICENSE").write_text("GPL-3.0\n", encoding="utf-8")
    (app / "Contents/Resources/licenses/APACHE-2.0").write_text("Apache\n", encoding="utf-8")
    (app / "Contents/Resources/THIRD-PARTY.txt").write_text("notices\n", encoding="utf-8")
    (app / "Contents/Resources/tasks.txt").write_text("@Fight|作战|{}|{}\n", encoding="utf-8")
    return app


def assert_pass(app: Path, env: dict[str, str], label: str) -> None:
    res = run_checker(app, env)
    assert res.returncode == 0, f"{label} unexpectedly failed:\n{res.stdout}\n{res.stderr}"
    assert "OK:" in res.stdout, res.stdout


def assert_fail(app: Path, env: dict[str, str], expected_token: str, label: str) -> None:
    res = run_checker(app, env)
    assert res.returncode == 1, f"{label} unexpectedly passed:\n{res.stdout}\n{res.stderr}"
    assert expected_token in res.stderr, (
        f"{label}: expected {expected_token!r} in stderr, got:\n{res.stderr}"
    )


def clone_app(src: Path, dst: Path) -> Path:
    shutil.copytree(src, dst, symlinks=True)
    return dst


def main() -> None:
    with isolated_test(runtime=False) as (folder, env):
        # 1. Positive: Native bundle with normal resources, certs, and verified-macos-build.json.
        client_app = build_base_app(folder, "MaaMyGO.app")
        (client_app / "Contents/Resources/certs").mkdir()
        (client_app / "Contents/Resources/certs/root.cer").write_bytes(b"cert-bytes")
        (client_app / "Contents/Resources/release-cert.sha256").write_text("0" * 64 + "\n")
        (client_app / "Contents/Resources/en.lproj").mkdir()
        (client_app / "Contents/Resources/en.lproj/Localizable.strings").write_text('"ok" = "OK";\n')
        (client_app / "Contents/Resources/runtime-badge.svg").write_text("<svg/>")
        (client_app / "Contents/Resources/resource-icon.png").write_bytes(b"png")
        (client_app / "Contents/Resources/settings-icon.svg").write_text("<svg/>")
        (client_app / "Contents/Resources/resources").mkdir()
        (client_app / "Contents/Resources/resources/logo.png").write_bytes(b"png")
        verified_meta = {
            "run": {"id": 52103854714, "head_branch": "dev-v2"},
            "artifacts": [
                {
                    "name": "MAA-macos-runtime-universal",
                    "digest": "sha256:" + "a" * 64,
                }
            ],
        }
        (client_app / "Contents/Resources/verified-macos-build.json").write_text(
            json.dumps(verified_meta), encoding="utf-8"
        )
        assert_pass(client_app, env, "client bundle")

        # 2. Positive: MyGo-style preview bundle with binary plist, non-MaaCore dylib,
        #    standard macOS framework relative symlinks, and a benign asset zip.
        mygo_app = build_base_app(
            folder,
            "MaaMacPreview.app",
            bundle_id="local.maamac.preview",
            executable="maamac-preview",
            plist_fmt=plistlib.FMT_BINARY,
        )
        fw = mygo_app / "Contents/Frameworks"
        fw.mkdir()
        (fw / "libhelper.1.dylib").write_bytes(b"mach-o-stub")
        (fw / "libhelper.dylib").symlink_to("libhelper.1.dylib")
        helper_fw = fw / "Helper.framework"
        (helper_fw / "Versions/A/Resources").mkdir(parents=True)
        (helper_fw / "Versions/A/Helper").write_bytes(b"mach-o-stub")
        (helper_fw / "Versions/A/Resources/Info.plist").write_text("<plist/>")
        (helper_fw / "Versions/Current").symlink_to("A")
        (helper_fw / "Helper").symlink_to("Versions/Current/Helper")
        (helper_fw / "Resources").symlink_to("Versions/Current/Resources")
        with zipfile.ZipFile(mygo_app / "Contents/Resources/ui-assets.zip", "w") as zf:
            zf.writestr("web/index.html", "<h1>MaaMac</h1>")
            zf.writestr("web/settings.js", "export const ok = true;")
        (mygo_app / "Contents/Resources/verified-macos-build.json").write_text(
            json.dumps(verified_meta), encoding="utf-8"
        )
        assert_pass(mygo_app, env, "mygo preview bundle")

        # 3. Negative cases: each mutates an isolated clone of client_app.
        cases_dir = folder / "cases"
        cases_dir.mkdir()
        outside = folder / "outside"
        outside.mkdir()
        (outside / "secret.txt").write_text("outside")

        def run_negative(case_name: str, expected: str, mutate) -> None:
            app = clone_app(client_app, cases_dir / f"{case_name}.app")
            mutate(app)
            assert_fail(app, env, expected, case_name)

        # 3a. MaaCore dynamic libraries & frameworks
        run_negative(
            "maacore-dylib",
            "[maacore-library]",
            lambda a: (a / "Contents/Frameworks").mkdir()
            or (a / "Contents/Frameworks/libMaaCore.dylib").write_bytes(b"dylib"),
        )
        run_negative(
            "fastdeploy-dylib",
            "[maacore-library]",
            lambda a: (a / "Contents/MacOS/libfastdeploy_ppocr.dylib").write_bytes(b"dylib"),
        )
        run_negative(
            "onnxruntime-dylib",
            "[maacore-library]",
            lambda a: (a / "Contents/Resources/libonnxruntime.1.16.3.dylib").write_bytes(b"dylib"),
        )
        run_negative(
            "opencv-dylib",
            "[maacore-library]",
            lambda a: (a / "Contents/Resources/libopencv_world.4.8.0.dylib").write_bytes(b"dylib"),
        )
        run_negative(
            "maacore-framework",
            "[maacore-library]",
            lambda a: (a / "Contents/Frameworks/MaaCore.framework").mkdir(parents=True),
        )

        # 3b. Core archives (by name and by disguised zip contents)
        run_negative(
            "core-zip-name",
            "[core-archive]",
            lambda a: (
                a / "Contents/Resources/MAA-v6.23.5-macos-runtime-universal.zip"
            ).write_bytes(b"zip"),
        )
        run_negative(
            "resource-tar-name",
            "[core-archive]",
            lambda a: (a / "Contents/Resources/MaaResource-main.tar.gz").write_bytes(b"tgz"),
        )

        def write_disguised_zip(app: Path) -> None:
            with zipfile.ZipFile(app / "Contents/Resources/assets.zip", "w") as zf:
                zf.writestr("MAA-v6.23.5/libMaaCore.dylib", b"dylib")

        run_negative("disguised-core-zip", "[core-archive]", write_disguised_zip)

        def write_disguised_resource_zip(app: Path) -> None:
            with zipfile.ZipFile(app / "Contents/Resources/bundle-data.zip", "w") as zf:
                zf.writestr("MaaResource-main/resource/item_index.json", "{}")

        run_negative("disguised-resource-zip", "[core-archive]", write_disguised_resource_zip)

        # 3c. Core / game resource layers
        run_negative(
            "maa-managed-marker",
            "[core-resource]",
            lambda a: (a / "Contents/Resources/.maa-managed").write_text(""),
        )
        run_negative(
            "runtime-version-layer",
            "[core-resource]",
            lambda a: (a / "Contents/Resources/runtime/v6.23.5").mkdir(parents=True),
        )
        run_negative(
            "resources-date-layer",
            "[core-resource]",
            lambda a: (a / "Contents/Resources/resources/2026-12-27").mkdir(parents=True),
        )
        run_negative(
            "ota-layer",
            "[core-resource]",
            lambda a: (a / "Contents/Resources/ota/20261228/gui").mkdir(parents=True)
            or (a / "Contents/Resources/ota/20261228/gui/StageActivityV2.json").write_text("{}"),
        )
        run_negative(
            "resource-stages",
            "[core-resource]",
            lambda a: (a / "Contents/Resources/resource").mkdir(parents=True)
            or (a / "Contents/Resources/resource/stages.json").write_text("{}"),
        )
        run_negative(
            "ocr-onnx-model",
            "[core-resource]",
            lambda a: (a / "Contents/Resources/model/ocr").mkdir(parents=True)
            or (a / "Contents/Resources/model/ocr/det.onnx").write_bytes(b"onnx"),
        )

        # 3d. installation.json and user data / config
        run_negative(
            "installation-json",
            "[installation-manifest]",
            lambda a: (a / "Contents/Resources/installation.json").write_text(
                json.dumps({"active": {}, "previous": None})
            ),
        )
        run_negative(
            "settings-json",
            "[user-data]",
            lambda a: (a / "Contents/Resources/settings.json").write_text('{"version": 1}'),
        )
        run_negative(
            "core-data-dir",
            "[user-data]",
            lambda a: (a / "Contents/Resources/core-data").mkdir(),
        )
        run_negative(
            "custom-infrast-dir",
            "[user-data]",
            lambda a: (a / "Contents/Resources/custom_infrast").mkdir(),
        )
        run_negative(
            "user-results-dir",
            "[user-data]",
            lambda a: (
                a / "Contents/Resources/results/12345678-1234-1234-1234-123456789abc"
            ).mkdir(parents=True),
        )
        run_negative(
            "user-data-dir",
            "[user-data]",
            lambda a: (a / "Contents/Resources/user-data").mkdir(),
        )
        run_negative(
            "history-log",
            "[user-data]",
            lambda a: (a / "Contents/Resources/history.log").write_text("log\n"),
        )

        # 3e. Symlink bypasses & external links
        run_negative(
            "symlink-escape-relative",
            "[symlink]",
            lambda a: (a / "Contents/Resources/escape.txt").symlink_to(
                "../../../../outside/secret.txt"
            ),
        )
        run_negative(
            "symlink-climb-out-and-back",
            "[symlink]",
            lambda a: (a / "Contents/Resources/reenter.plist").symlink_to(
                "../../../symlink-climb-out-and-back.app/Contents/Info.plist"
            ),
        )
        run_negative(
            "symlink-absolute",
            "[symlink]",
            lambda a: (a / "Contents/Resources/abs.txt").symlink_to(str(outside / "secret.txt")),
        )
        run_negative(
            "symlink-dangling",
            "[symlink]",
            lambda a: (a / "Contents/Resources/broken.txt").symlink_to("does-not-exist"),
        )
        run_negative(
            "symlink-cycle",
            "[symlink]",
            lambda a: (a / "Contents/Resources/a").symlink_to("b")
            or (a / "Contents/Resources/b").symlink_to("a"),
        )
        run_negative(
            "symlink-ancestor",
            "[symlink]",
            lambda a: (a / "Contents/Resources/parent-loop").symlink_to(".."),
        )
        run_negative(
            "symlink-forbidden-alias",
            "[installation-manifest]",
            lambda a: (a / "Contents/Resources/installation.json").symlink_to("LICENSE"),
        )
        root_symlink = cases_dir / "RootLink.app"
        root_symlink.symlink_to(client_app)
        assert_fail(root_symlink, env, "[symlink]", "symlink-root")

        # 3f. Malformed or disguised verified-macos-build.json
        run_negative(
            "verified-build-disguised-install",
            "[user-data]",
            lambda a: (a / "Contents/Resources/verified-macos-build.json").write_text(
                json.dumps({"active": {"core": "v6.23.5"}, "previous": None})
            ),
        )
        run_negative(
            "verified-build-invalid-json",
            "[metadata]",
            lambda a: (a / "Contents/Resources/verified-macos-build.json").write_bytes(b"\x00\x01"),
        )

        # 4. CLI usage error returns exit 2.
        bad_cli = subprocess.run(
            [sys.executable, "-B", str(CHECKER)],
            env=env,
            text=True,
            capture_output=True,
            timeout=15,
        )
        assert bad_cli.returncode == 2, (bad_cli.returncode, bad_cli.stderr)

        # 5. Verify package.sh checks stage $app before moving or touching dist/MaaMyGO.app.
        pkg_lines = PACKAGE_SH.read_text(encoding="utf-8").splitlines()
        check_idx = next(
            i for i, line in enumerate(pkg_lines) if "scripts/check-client-bundle.py" in line
        )
        prev_move_idx = next(
            i for i, line in enumerate(pkg_lines) if 'mv dist/MaaMyGO.app "$stage/old.app"' in line
        )
        final_move_idx = next(
            i for i, line in enumerate(pkg_lines) if 'mv "$app" dist/' in line
        )
        assert check_idx < prev_move_idx < final_move_idx, (
            check_idx,
            prev_move_idx,
            final_move_idx,
        )
        assert 'python3 -B scripts/check-client-bundle.py "$app"' in pkg_lines[check_idx]

        # Simulate stage failure preserving an existing dist/MaaMyGO.app in an isolated dir.
        sim_dist = folder / "sim-dist"
        sim_dist.mkdir()
        existing_app = build_base_app(sim_dist, "MaaMyGO.app")
        sentinel = existing_app / "Contents/Resources/sentinel.txt"
        sentinel.write_text("original-dist", encoding="utf-8")
        sim_stage = folder / "sim-stage"
        sim_stage.mkdir()
        bad_staged = clone_app(client_app, sim_stage / "MaaMyGO.app")
        (bad_staged / "Contents/Resources/installation.json").write_text("{}")
        sim_cmd = (
            'set -euo pipefail; '
            f'stage="{sim_stage}"; app="$stage/MaaMyGO.app"; '
            f'"{sys.executable}" -B "{CHECKER}" "$app"; '
            f'mv "{existing_app}" "$stage/old.app"; '
            f'mv "$app" "{sim_dist}/"'
        )
        sim_res = subprocess.run(
            ["/bin/bash", "-c", sim_cmd], env=env, text=True, capture_output=True, timeout=15
        )
        assert sim_res.returncode == 1, (sim_res.returncode, sim_res.stderr)
        assert sentinel.read_text(encoding="utf-8") == "original-dist"

    assert not folder.exists()
    print("All client bundle isolation tests passed")


if __name__ == "__main__":
    main()
