#!/usr/bin/env python3
"""Verify that a packaged macOS client .app bundle stays isolated from MaaCore and user data.

Usage:
    python3 -B scripts/check-client-bundle.py <path-to.app>

Cross-platform (Linux/macOS), stdlib-only. Exits 0 if valid, 1 on isolation
or structural violations, and 2 on invalid CLI arguments.
"""
from __future__ import annotations

from collections import deque
from dataclasses import dataclass
import json
import os
from pathlib import Path
import plistlib
import re
import stat
import sys
import zipfile


MAX_SYMLINK_HOPS = 32
MAX_VERIFIED_BUILD_BYTES = 1024 * 1024
MAX_ZIP_ENTRIES_INSPECTED = 20000

_SHARED_LIB_EXT = r"\.(?:dylib|dll|so(?:\.[0-9]+)*)$"
MAACORE_LIB_PATTERNS = tuple(
    re.compile(pattern, re.IGNORECASE)
    for pattern in (
        rf"^(?:lib)?maacore(?:[._-].*)?{_SHARED_LIB_EXT}",
        rf"^(?:lib)?maaframework(?:[._-].*)?{_SHARED_LIB_EXT}",
        rf"^(?:lib)?maa_?(?:agent|toolkit|control)(?:[._-].*)?{_SHARED_LIB_EXT}",
        rf"^(?:lib)?asst(?:core|caller)?(?:[._-].*)?{_SHARED_LIB_EXT}",
        rf"^(?:lib)?fastdeploy(?:[._-].*)?{_SHARED_LIB_EXT}",
        rf"^(?:lib)?onnxruntime(?:[._-].*)?{_SHARED_LIB_EXT}",
        rf"^(?:lib)?opencv_[a-z0-9_]+(?:[._-].*)?{_SHARED_LIB_EXT}",
        rf"^(?:lib)?paddle_?(?:inference|lite)(?:[._-].*)?{_SHARED_LIB_EXT}",
    )
)

MAACORE_FRAMEWORK_DIRS = frozenset(
    {
        "maacore.framework",
        "maaframework.framework",
        "onnxruntime.framework",
        "fastdeploy.framework",
    }
)

_ARCHIVE_EXT = r"\.(?:zip|tar(?:\.(?:gz|xz|zst|bz2))?|tgz|txz|tbz2|7z|zst)$"
CORE_ARCHIVE_PATTERNS = tuple(
    re.compile(pattern, re.IGNORECASE)
    for pattern in (
        rf"^maa[-_.].*(?:runtime|core|resource|ota|macos|darwin|universal|arm64|aarch64|x86_64|delta|patch).*{_ARCHIVE_EXT}",
        rf"^(?:maacore|maaresource|maa_?runtime|maa_?ota)(?:[._-].*)?{_ARCHIVE_EXT}",
    )
)

FORBIDDEN_EXACT_FILES = frozenset(
    {
        ".maa-managed",
        ".maamac-test",
        ".ui-test",
        "asst.bak.log",
        "asst.log",
        "asst_config.json",
        "depot.json",
        "depotsync.json",
        "gui.new.json",
        "history.log",
        "history.previous.log",
        "identity.sha1",
        "installation.json",
        "instance.lock",
        "item_index.json",
        "operbox.json",
        "operboxdata.json",
        "recruitresult.json",
        "recruittagsdetected.json",
        "settings.bak.json",
        "settings.json",
        "settings.json.bak",
        "shifts.json",
        "stageactivity.json",
        "stageactivityv2.json",
        "stagedrops.json",
        "task-selection.json",
        "videorecognition.json",
    }
)

MALL_STATE_PATTERN = re.compile(
    r"^mall-(?:official|bilibili|yostaren|yostarjp|yostarkr|txwy)\.json$",
    re.IGNORECASE,
)
PROFILE_EXPORT_PATTERN = re.compile(
    r"^profile-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}.*\.json$",
    re.IGNORECASE,
)
UUID_DIR_PATTERN = re.compile(
    r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$",
    re.IGNORECASE,
)
SEMVER_DIR_PATTERN = re.compile(r"^v?[0-9]+\.[0-9]+(?:[._-].*)?$", re.IGNORECASE)
DATE_VERSION_DIR_PATTERN = re.compile(
    r"^(?:[0-9]{4}[-_][0-9]{2}[-_][0-9]{2}|[0-9]{8,})(?:[ T._-].*)?$"
)

FORBIDDEN_ALWAYS_DIRS = frozenset(
    {
        "application support",
        "arknights-tile-pos",
        "core-data",
        "custom_infrast",
        "dailyreport",
        "maa-core",
        "maa-resource",
        "maa_core",
        "maa_resource",
        "maacore",
        "maamacsigning",
        "maaresource",
    }
)

FORBIDDEN_NON_FRAMEWORK_DIRS = frozenset(
    {
        "user-data",
        "user_data",
        "userdata",
    }
)

RESOURCE_LAYER_FILES = frozenset(
    {
        "item_index.json",
        "operators.json",
        "recruitment.json",
        "stages.json",
        "tasks.json",
        "version.json",
    }
)

RESOURCE_LAYER_SUBDIRS = frozenset(
    {
        "arknights-tile-pos",
        "cache",
        "copilot",
        "global",
        "gui",
        "infrast",
        "model",
        "ocr",
        "tasks",
        "template",
    }
)


@dataclass(frozen=True)
class Violation:
    category: str
    rel_path: str
    message: str

    def format(self) -> str:
        return f"[{self.category}] {self.rel_path}: {self.message}"


def _rel_str(parts: tuple[str, ...]) -> str:
    return "/".join(parts) if parts else "."


def _in_framework(parts: tuple[str, ...]) -> bool:
    return any(part.lower().endswith(".framework") for part in parts[:-1])


def _is_standard_bundle_resources_dir(parts: tuple[str, ...]) -> bool:
    if not parts:
        return False
    if len(parts) == 2 and parts[0] == "Contents" and parts[1] == "Resources":
        return True
    if parts[-1] == "Resources" and _in_framework(parts):
        return True
    return False


def _matches_maacore_lib(filename: str) -> bool:
    return any(pattern.match(filename) for pattern in MAACORE_LIB_PATTERNS)


def _matches_core_archive_name(filename: str) -> bool:
    return any(pattern.match(filename) for pattern in CORE_ARCHIVE_PATTERNS)


def _check_verified_macos_build(disk_path: Path, rel_path: str) -> list[Violation]:
    violations: list[Violation] = []
    try:
        st = os.stat(disk_path)
    except OSError as exc:
        return [Violation("metadata", rel_path, f"cannot stat verified-macos-build.json: {exc}")]

    if not stat.S_ISREG(st.st_mode):
        return [Violation("metadata", rel_path, "verified-macos-build.json must be a regular file")]
    if st.st_size > MAX_VERIFIED_BUILD_BYTES:
        return [
            Violation(
                "metadata",
                rel_path,
                f"verified-macos-build.json is too large ({st.st_size} bytes); expected metadata only",
            )
        ]

    try:
        raw = disk_path.read_text(encoding="utf-8")
        data = json.loads(raw)
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        return [Violation("metadata", rel_path, f"verified-macos-build.json is not valid JSON metadata: {exc}")]

    if not isinstance(data, dict):
        violations.append(
            Violation("metadata", rel_path, "verified-macos-build.json must contain a JSON object")
        )
        return violations

    if "profiles" in data or ("active" in data and "previous" in data):
        violations.append(
            Violation(
                "user-data",
                rel_path,
                "verified-macos-build.json appears to contain user settings or installation state",
            )
        )
    return violations


def _check_zip_contents(disk_path: Path, rel_path: str) -> list[Violation]:
    violations: list[Violation] = []
    try:
        with zipfile.ZipFile(disk_path, "r") as zf:
            names = zf.namelist()
    except (zipfile.BadZipFile, OSError):
        return violations

    for entry in names[:MAX_ZIP_ENTRIES_INSPECTED]:
        normalized = entry.replace("\\", "/").strip("/")
        if not normalized:
            continue
        parts = tuple(p for p in normalized.split("/") if p and p != ".")
        if not parts:
            continue
        lower_parts = tuple(p.lower() for p in parts)
        leaf = parts[-1]
        leaf_lower = lower_parts[-1]

        if _matches_maacore_lib(leaf):
            violations.append(
                Violation(
                    "core-archive",
                    rel_path,
                    f"archive contains MaaCore dynamic library entry {entry!r}",
                )
            )
            return violations
        if leaf_lower in ("installation.json", "settings.json", ".maa-managed", "item_index.json", "stageactivityv2.json", "stageactivity.json"):
            violations.append(
                Violation(
                    "core-archive",
                    rel_path,
                    f"archive contains forbidden entry {entry!r}",
                )
            )
            return violations
        if leaf_lower.endswith(".onnx"):
            violations.append(
                Violation(
                    "core-archive",
                    rel_path,
                    f"archive contains OCR/ML model entry {entry!r}",
                )
            )
            return violations
        if any(p in FORBIDDEN_ALWAYS_DIRS for p in lower_parts):
            violations.append(
                Violation(
                    "core-archive",
                    rel_path,
                    f"archive contains MaaCore/user-data directory entry {entry!r}",
                )
            )
            return violations
        if "resource" in lower_parts[:-1]:
            idx = lower_parts.index("resource")
            sub = lower_parts[idx + 1 :]
            if sub and (sub[0] in RESOURCE_LAYER_SUBDIRS or sub[-1] in RESOURCE_LAYER_FILES):
                violations.append(
                    Violation(
                        "core-archive",
                        rel_path,
                        f"archive contains MaaResource layer entry {entry!r}",
                    )
                )
                return violations
    return violations


def _check_path_rules(parts: tuple[str, ...], is_dir: bool) -> list[Violation]:
    """Check bundle-relative path rules independent of whether the entry is a symlink or real entry."""
    if not parts:
        return []
    rel = _rel_str(parts)
    lower_parts = tuple(p.lower() for p in parts)
    leaf = parts[-1]
    leaf_lower = lower_parts[-1]
    in_fw = _in_framework(parts)
    violations: list[Violation] = []

    if is_dir:
        if leaf_lower in MAACORE_FRAMEWORK_DIRS:
            violations.append(
                Violation("maacore-library", rel, f"forbidden MaaCore framework directory {leaf!r}")
            )
        if leaf_lower in FORBIDDEN_ALWAYS_DIRS:
            category = "user-data" if leaf_lower in {
                "application support",
                "core-data",
                "custom_infrast",
                "dailyreport",
                "maamacsigning",
            } else "core-resource"
            violations.append(
                Violation(category, rel, f"forbidden directory {leaf!r} inside client bundle")
            )
        if not in_fw and leaf_lower in FORBIDDEN_NON_FRAMEWORK_DIRS:
            violations.append(
                Violation("user-data", rel, f"forbidden user data directory {leaf!r}")
            )
        if len(lower_parts) >= 2 and lower_parts[-2] == "model" and leaf_lower == "ocr":
            violations.append(
                Violation("core-resource", rel, "forbidden MaaCore OCR model directory")
            )
        if len(lower_parts) >= 2 and lower_parts[-2] == "resource" and leaf_lower in RESOURCE_LAYER_SUBDIRS:
            violations.append(
                Violation("core-resource", rel, f"forbidden MaaResource directory {rel!r}")
            )
        if len(lower_parts) >= 2 and lower_parts[-2] == "runtime" and SEMVER_DIR_PATTERN.match(leaf):
            violations.append(
                Violation("core-resource", rel, f"forbidden versioned MaaCore runtime layer {rel!r}")
            )
        if (
            len(lower_parts) >= 2
            and lower_parts[-2] in ("resources", "ota")
            and not _is_standard_bundle_resources_dir(parts[:-1])
            and (DATE_VERSION_DIR_PATTERN.match(leaf) or SEMVER_DIR_PATTERN.match(leaf))
        ):
            violations.append(
                Violation("core-resource", rel, f"forbidden versioned Maa resource/OTA layer {rel!r}")
            )
        if not in_fw and len(lower_parts) >= 2 and lower_parts[-2] == "results" and UUID_DIR_PATTERN.match(leaf):
            violations.append(
                Violation("user-data", rel, f"forbidden per-profile user results directory {rel!r}")
            )
        if not in_fw and len(lower_parts) >= 2 and lower_parts[-2] == "copilot" and leaf_lower == "local":
            violations.append(
                Violation("user-data", rel, f"forbidden local copilot cache directory {rel!r}")
            )
        return violations

    # File (or symlink leaf) checks
    if _matches_maacore_lib(leaf):
        violations.append(
            Violation("maacore-library", rel, f"forbidden MaaCore/runtime dynamic library {leaf!r}")
        )
    if _matches_core_archive_name(leaf):
        violations.append(
            Violation("core-archive", rel, f"forbidden MaaCore/MaaResource archive {leaf!r}")
        )
    if leaf_lower in FORBIDDEN_EXACT_FILES:
        if leaf_lower == "installation.json":
            category = "installation-manifest"
        elif leaf_lower in {".maa-managed", "item_index.json", "stageactivity.json", "stageactivityv2.json", "asst_config.json"}:
            category = "core-resource"
        else:
            category = "user-data"
        violations.append(
            Violation(category, rel, f"forbidden file {leaf!r} inside client bundle")
        )
    if MALL_STATE_PATTERN.match(leaf) or PROFILE_EXPORT_PATTERN.match(leaf):
        violations.append(
            Violation("user-data", rel, f"forbidden MaaMac user state/export file {leaf!r}")
        )
    if leaf_lower.endswith(".onnx"):
        violations.append(
            Violation("core-resource", rel, f"forbidden ONNX model file {leaf!r}")
        )
    if "resource" in lower_parts[:-1] and leaf_lower in RESOURCE_LAYER_FILES:
        violations.append(
            Violation("core-resource", rel, f"forbidden MaaResource file {rel!r}")
        )
    if (
        len(lower_parts) >= 2
        and lower_parts[-2] == "ota"
        and leaf_lower == "version.json"
    ):
        violations.append(
            Violation("core-resource", rel, f"forbidden OTA manifest file {rel!r}")
        )
    if not in_fw and len(lower_parts) >= 2:
        parent = lower_parts[-2]
        if parent == "copilot" and leaf_lower.endswith(".json"):
            violations.append(
                Violation("user-data", rel, f"forbidden copilot cache file {rel!r}")
            )
        elif parent == "results" and leaf_lower.endswith(".json"):
            violations.append(
                Violation("user-data", rel, f"forbidden user results file {rel!r}")
            )
        elif parent == "logs" and leaf_lower.endswith(".log"):
            violations.append(
                Violation("user-data", rel, f"forbidden runtime/user log file {rel!r}")
            )

    return violations


def _resolve_bundle_symlink(
    app_root: Path, app_root_real: str, rel_parts: tuple[str, ...]
) -> tuple[tuple[str, ...] | None, str | None]:
    """Resolve a symlink hop-by-hop, ensuring every step stays strictly within app_root."""
    seen: set[tuple[str, ...]] = set()
    hops = 0
    current: list[str] = []
    queue: deque[str] = deque(rel_parts)

    while queue:
        part = queue.popleft()
        if part in ("", "."):
            continue
        if part == "..":
            if not current:
                return None, "symlink escapes app bundle root"
            current.pop()
            continue

        candidate = tuple(current + [part])
        disk_path = app_root.joinpath(*candidate)
        if os.path.islink(disk_path):
            hops += 1
            if hops > MAX_SYMLINK_HOPS or candidate in seen:
                return None, "symlink cycle or excessive symlink indirection"
            seen.add(candidate)
            try:
                raw_target = os.readlink(disk_path)
            except OSError as exc:
                return None, f"cannot read symlink target: {exc}"
            if not raw_target:
                return None, "empty symlink target"
            if (
                os.path.isabs(raw_target)
                or raw_target.startswith(("/", "\\"))
                or re.match(r"^[A-Za-z]:", raw_target)
            ):
                return None, f"absolute symlink target {raw_target!r} is forbidden"
            if "\\" in raw_target:
                return None, f"non-POSIX backslash symlink target {raw_target!r} is forbidden"
            target_parts = raw_target.split("/")
            for tp in reversed(target_parts):
                queue.appendleft(tp)
        else:
            current.append(part)

    resolved_parts = tuple(current)
    resolved_disk = app_root.joinpath(*resolved_parts)
    if not os.path.lexists(resolved_disk):
        return None, "dangling/broken symlink target"

    resolved_real = os.path.realpath(resolved_disk)
    try:
        common = os.path.commonpath([app_root_real, resolved_real])
    except ValueError:
        return None, "resolved symlink target escapes app bundle"
    if common != app_root_real:
        return None, "resolved symlink target escapes app bundle"

    if len(resolved_parts) <= len(rel_parts) and rel_parts[: len(resolved_parts)] == resolved_parts:
        return None, "symlink points to itself or an ancestor directory"

    return resolved_parts, None


def _validate_structure(app_root: Path, app_root_real: str) -> list[Violation]:
    violations: list[Violation] = []
    if app_root.name == "" or not app_root.name.lower().endswith(".app"):
        violations.append(
            Violation("structure", ".", f"bundle path {str(app_root)!r} must end with .app")
        )

    contents = app_root / "Contents"
    if os.path.islink(contents):
        violations.append(Violation("symlink", "Contents", "Contents must not be a symlink"))
        return violations
    if not contents.is_dir():
        violations.append(Violation("structure", "Contents", "missing Contents directory"))
        return violations

    info_plist = contents / "Info.plist"
    if os.path.islink(info_plist):
        violations.append(
            Violation("symlink", "Contents/Info.plist", "Info.plist must not be a symlink")
        )
        return violations
    if not info_plist.is_file():
        violations.append(
            Violation("structure", "Contents/Info.plist", "missing Contents/Info.plist")
        )
        return violations

    try:
        plist = plistlib.loads(info_plist.read_bytes())
    except Exception as exc:
        violations.append(
            Violation("structure", "Contents/Info.plist", f"invalid plist: {exc}")
        )
        return violations

    if not isinstance(plist, dict):
        violations.append(
            Violation("structure", "Contents/Info.plist", "Info.plist root must be a dictionary")
        )
        return violations

    bundle_id = plist.get("CFBundleIdentifier")
    if not isinstance(bundle_id, str) or not bundle_id.strip():
        violations.append(
            Violation(
                "structure",
                "Contents/Info.plist",
                "Info.plist missing non-empty CFBundleIdentifier",
            )
        )

    executable = plist.get("CFBundleExecutable")
    if (
        not isinstance(executable, str)
        or not executable.strip()
        or "/" in executable
        or "\\" in executable
        or executable in (".", "..")
    ):
        violations.append(
            Violation(
                "structure",
                "Contents/Info.plist",
                f"invalid CFBundleExecutable {executable!r}",
            )
        )
        return violations

    exec_rel = ("Contents", "MacOS", executable)
    exec_path = app_root.joinpath(*exec_rel)
    if os.path.islink(exec_path):
        resolved, err = _resolve_bundle_symlink(app_root, app_root_real, exec_rel)
        if err is not None or resolved is None:
            violations.append(
                Violation("symlink", _rel_str(exec_rel), f"invalid CFBundleExecutable symlink: {err}")
            )
        elif not app_root.joinpath(*resolved).is_file():
            violations.append(
                Violation(
                    "structure",
                    _rel_str(exec_rel),
                    "CFBundleExecutable symlink does not resolve to a regular file",
                )
            )
    elif not exec_path.is_file():
        violations.append(
            Violation(
                "structure",
                _rel_str(exec_rel),
                f"CFBundleExecutable {executable!r} not found in Contents/MacOS",
            )
        )

    return violations


def check_bundle(app_path: Path) -> tuple[list[Violation], int]:
    """Validate a .app bundle directory. Returns (violations, checked_entries)."""
    if not os.path.lexists(app_path):
        return [Violation("structure", ".", f"bundle path does not exist: {app_path}")], 0
    if os.path.islink(app_path):
        return [Violation("symlink", ".", "app bundle root must not be a symlink")], 0
    if not app_path.is_dir():
        return [Violation("structure", ".", f"bundle path is not a directory: {app_path}")], 0

    app_root_real = os.path.realpath(app_path)
    violations: list[Violation] = []
    violations.extend(_validate_structure(app_path, app_root_real))

    walk_errors: list[Violation] = []

    def on_walk_error(exc: OSError) -> None:
        rel = os.path.relpath(exc.filename, app_path) if exc.filename else "."
        walk_errors.append(Violation("structure", rel, f"cannot inspect directory: {exc}"))

    checked_entries = 0
    for dirpath, dirnames, filenames in os.walk(
        app_path, topdown=True, onerror=on_walk_error, followlinks=False
    ):
        dirnames.sort()
        filenames.sort()
        rel_dir = os.path.relpath(dirpath, app_path)
        parent_parts: tuple[str, ...] = () if rel_dir == "." else tuple(Path(rel_dir).parts)

        for name in dirnames:
            checked_entries += 1
            parts = parent_parts + (name,)
            disk_path = Path(dirpath) / name
            if os.path.islink(disk_path):
                violations.extend(_check_path_rules(parts, is_dir=True))
                violations.extend(_check_path_rules(parts, is_dir=False))
                resolved, err = _resolve_bundle_symlink(app_path, app_root_real, parts)
                if err is not None:
                    violations.append(Violation("symlink", _rel_str(parts), err))
                elif resolved is not None:
                    resolved_disk = app_path.joinpath(*resolved)
                    violations.extend(
                        _check_path_rules(resolved, is_dir=resolved_disk.is_dir())
                    )
            else:
                violations.extend(_check_path_rules(parts, is_dir=True))

        for name in filenames:
            checked_entries += 1
            parts = parent_parts + (name,)
            rel = _rel_str(parts)
            disk_path = Path(dirpath) / name
            try:
                lst = os.lstat(disk_path)
            except OSError as exc:
                violations.append(Violation("structure", rel, f"cannot lstat entry: {exc}"))
                continue

            if stat.S_ISLNK(lst.st_mode):
                violations.extend(_check_path_rules(parts, is_dir=False))
                violations.extend(_check_path_rules(parts, is_dir=True))
                resolved, err = _resolve_bundle_symlink(app_path, app_root_real, parts)
                if err is not None:
                    violations.append(Violation("symlink", rel, err))
                elif resolved is not None:
                    resolved_disk = app_path.joinpath(*resolved)
                    violations.extend(
                        _check_path_rules(resolved, is_dir=resolved_disk.is_dir())
                    )
                    if parts[-1].lower() == "verified-macos-build.json":
                        violations.extend(_check_verified_macos_build(resolved_disk, rel))
                continue

            if not stat.S_ISREG(lst.st_mode):
                violations.append(
                    Violation("structure", rel, "unexpected special file inside app bundle")
                )
                continue

            violations.extend(_check_path_rules(parts, is_dir=False))

            if name.lower() == "verified-macos-build.json":
                violations.extend(_check_verified_macos_build(disk_path, rel))
            elif name.lower().endswith(".zip") and not _matches_core_archive_name(name):
                violations.extend(_check_zip_contents(disk_path, rel))

    violations.extend(walk_errors)

    # Deduplicate while preserving order for clean error reporting.
    seen_keys: set[tuple[str, str, str]] = set()
    unique: list[Violation] = []
    for v in violations:
        key = (v.category, v.rel_path, v.message)
        if key not in seen_keys:
            seen_keys.add(key)
            unique.append(v)

    return unique, checked_entries


def main(argv: list[str]) -> int:
    if len(argv) != 2 or argv[1] in ("-h", "--help"):
        stream = sys.stdout if (len(argv) == 2 and argv[1] in ("-h", "--help")) else sys.stderr
        print("Usage: python3 -B scripts/check-client-bundle.py <path-to.app>", file=stream)
        return 0 if stream is sys.stdout else 2

    app_path = Path(argv[1])
    violations, checked = check_bundle(app_path)
    if violations:
        print(
            f"FAIL: {app_path} failed client bundle isolation check ({len(violations)} issue(s)):",
            file=sys.stderr,
        )
        for v in violations:
            print(f"  - {v.format()}", file=sys.stderr)
        return 1

    print(f"OK: {app_path} passed client bundle isolation check ({checked} entries checked)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
