"""Build private 1280x720 BGR and PNG inputs for both ABIs."""
from concurrent.futures import ThreadPoolExecutor
import base64
import hashlib
import json
from pathlib import Path
import random
import re
import subprocess
import zlib

import cv2
import numpy as np

BASE = {"base-a", "base-b", "staff", "overview", "factory"}
LABELS = Path(__file__).with_name("samples.json")


def fetch(env, path, url, digest, limit):
    subprocess.run(["curl", "-q", "-fsSL", "--proto", "=https", "--http1.1",
                    "--max-filesize", str(limit), "--max-time", "180", "--retry", "2",
                    "--retry-all-errors", "-o", path, url], env=env, check=True)
    if hashlib.sha256(path.read_bytes()).hexdigest() != digest:
        raise ValueError(f"SHA-256 mismatch: {path.name}")


def public_frames(env, folder, names=None):
    rows = json.loads(LABELS.read_text())
    if len({r["name"] for r in rows}) != len(rows):
        raise ValueError("duplicate sample")
    if names is not None:
        rows = [row for row in rows if row["name"] in names]
        if len(rows) != len(names):
            raise ValueError("unknown recognition sample")

    def download(row):
        name = row["name"]
        if not re.fullmatch(r"[a-z0-9-]+", name):
            raise ValueError(name)
        dest = folder / (name + ".download")
        fetch(env, dest, row["url"], row["sha256"], 4 << 20)
        img = cv2.imread(str(dest), cv2.IMREAD_COLOR)
        if img is None:
            raise ValueError(f"cannot decode {name}")
        if name.startswith("1-7-"):
            img = cv2.resize(img, (960, 720), interpolation=cv2.INTER_AREA)
            img = cv2.copyMakeBorder(img, 0, 0, 160, 160, cv2.BORDER_CONSTANT)
        elif name.startswith(("skill-", "dir-")):
            side = 64 if name.startswith("skill-") else 96
            if img.shape[:2] != (side, side):
                raise ValueError(f"unexpected crop size for {name}: {img.shape}")
            canvas = np.zeros((720, 1280, 3), np.uint8)
            r = side // 2
            canvas[360-r:360+r, 640-r:640+r] = img
            img = canvas
        elif name == "stage":
            img = cv2.resize(img[7:367, 8:648], (1280, 720), interpolation=cv2.INTER_CUBIC)
        else:
            img = cv2.resize(img, (1280, 720), interpolation=cv2.INTER_AREA)
        return row, img

    with ThreadPoolExecutor(max_workers=4) as pool:
        yield from pool.map(download, rows)


def clocks(n, labels):
    # Match rest.scanBeds: enlarge each 120x34 crop fourfold, then keep the
    # centre of each 480x136 strip at the corresponding row's midpoint.
    image = np.zeros((720, 1280, 3), np.uint8)
    boxes = []
    for i, label in enumerate(labels):
        patch = np.zeros((34, 120, 3), np.uint8)
        if label:
            cv2.putText(patch, label, (4, 24), cv2.FONT_HERSHEY_DUPLEX, .66, (242, 242, 242), 1, cv2.LINE_AA)
        y = (2*i + 1) * 360 // n - 68
        image[y:y+136, 400:880] = cv2.resize(patch, (480, 136), interpolation=cv2.INTER_LINEAR)
        boxes.append([400, y, 480, 136])
    return image, boxes


def stress_clocks(home):
    """Let Go do the actual compositing, interpolation, OCR and fallback."""
    rng = random.Random(1024)
    frames = []

    def save(patches, labels):
        data = np.stack(patches).tobytes()
        frames.append({"pixels": base64.b64encode(data).decode(), "labels": labels})

    fonts = [cv2.FONT_HERSHEY_DUPLEX, cv2.FONT_HERSHEY_SIMPLEX, cv2.FONT_HERSHEY_COMPLEX, cv2.FONT_HERSHEY_PLAIN]
    for i in range(192):
        labels, patches = [], []
        for j in range(2 + i % 2):
            label = f"{rng.randrange(24):02}:{rng.randrange(60):02}:{rng.randrange(60):02}"
            if i % 9 == 0 and j == 0:
                label = ""
            if i % 12 in (4, 10) and j == 1:
                label = "00:00:00" if i % 12 == 4 else "00:00:05"
            labels.append(label)
            bg = rng.randint(0, 115)
            fg = rng.randint(bg + 10, 255)
            font = fonts[i % 4]
            size = rng.uniform(.8, 1.1) if font == cv2.FONT_HERSHEY_PLAIN else rng.uniform(.34, .78)
            patch = np.full((34, 120, 3), bg, np.uint8)
            if label:
                w, h = cv2.getTextSize(label, font, size, 1)[0]
                pos = ((120 - w) // 2 + rng.randrange(-2, 3), 17 + h // 2 + rng.randrange(-8, 8))
                cv2.putText(patch, label, pos, font, size, (fg,) * 3, 1, cv2.LINE_AA)
            if i % 3 == 2:
                patch = cv2.GaussianBlur(patch, (5, 5), 1.1)
            if i % 4 == 3:
                small = cv2.resize(patch, (rng.randrange(72, 76), 21), interpolation=cv2.INTER_AREA)
                patch = cv2.resize(small, (120, 34))
            if i % 5 == 0:
                encoded = cv2.imencode(".jpg", patch, [cv2.IMWRITE_JPEG_QUALITY, 35])[1]
                patch = cv2.imdecode(encoded, cv2.IMREAD_COLOR)
            if i % 6 == 1 and label:
                x = rng.randrange(28, 92)
                patch[:, x:x+2] = bg
            patches.append(patch)
        save(patches, labels)
    staff = np.fromfile(home / "staff.bgr", dtype=np.uint8).reshape(720, 1280, 3)
    for shift in (-3, 0, 3):
        save([staff[y-17+shift:y+17+shift, 1085:1205, ::-1] for y in (192, 332, 472)], ["17:29:57"] * 3)
    (home / "stress.json").write_text(json.dumps(frames))


def stress_skills(snapshot, rows):
    """Perturb real crops. Compare with CPU on the same pixels, never relabel."""
    def variants(image, x, y):
        def crop(dx=0, dy=0):
            return image[y-32+dy:y+32+dy, x-32+dx:x+32+dx]

        patch = crop()
        for dx, dy in [(0, 0), (1, 0), (-1, 0), (0, 1), (0, -1), (2, 1), (-2, -1),
                       (2, -1), (-2, 1), (3, 0), (0, 3), (4, 4), (-4, -4)]:
            yield crop(dx, dy)
        for sigma in (.6, .9, 1.3, 1.8):
            yield cv2.GaussianBlur(patch, (7, 7), sigma)
        for quality in (30, 50, 80):
            yield cv2.imdecode(cv2.imencode(".jpg", patch, [cv2.IMWRITE_JPEG_QUALITY, quality])[1], 1)
        for scale, bias in [(.72, 30), (.6, 40), (.9, 0), (1, -20), (1, 20),
                            (1.4, 0), (1.2, -24), (.45, 45), (.33, 0), (.5, 100)]:
            yield np.clip(patch.astype(np.float32) * scale + bias, 0, 255).astype(np.uint8)
        for dx in (-2, 0, 2):
            centered = crop(dx).astype(np.float32) - 90
            for scale in np.arange(.30, 1.21, .03):
                yield np.clip(centered * scale + 90, 0, 255).astype(np.uint8)

    target = snapshot / "skills.bgr"
    with target.open("wb") as out:
        for row in rows:
            if "skill" not in row:
                continue
            src = snapshot / "frames" / (row["name"] + ".bgr")
            image = np.fromfile(src, np.uint8).reshape(720, 1280, 3)
            for x, y, _ in row["skill"]:
                for patch in variants(image, x, y):
                    if patch.shape != (64, 64, 3):
                        raise ValueError(f"invalid skill crop in {row['name']}")
                    out.write(patch.tobytes())
    return target


def stress_scenes(snapshot, rows):
    """A second set of perturbations for full-frame boxes and directions."""
    def variants(image):
        for q in (55, 75, 90):
            encoded = cv2.imencode(".jpg", image, [cv2.IMWRITE_JPEG_QUALITY, q])[1]
            yield f"jpeg-{q}", cv2.imdecode(encoded, cv2.IMREAD_COLOR)
        for size in ((960, 540), (854, 480), (640, 360)):
            small = cv2.resize(image, size, interpolation=cv2.INTER_AREA)
            yield f"width-{size[0]}", cv2.resize(small, (1280, 720))
        for sigma in (.75, 1.4):
            yield f"blur-{sigma}", cv2.GaussianBlur(image, (7, 7), sigma)
        for contrast, offset in ((.75, 15), (.60, 40), (1.15, -8)):
            yield f"contrast-{contrast}", cv2.convertScaleAbs(image, alpha=contrast, beta=offset)

    folder = snapshot / "scenes"
    folder.mkdir()
    cases = []
    for row in rows:
        if "bars" not in row and "direction" not in row:
            continue
        path = snapshot / "frames" / (row["name"] + ".bgr")
        image = np.fromfile(path, np.uint8).reshape(720, 1280, 3)
        for label, variant in variants(image):
            (folder / str(len(cases))).write_bytes(zlib.compress(variant.tobytes(), 1))
            case = {"name": row["name"] + "-" + label}
            if "direction" in row:
                case["direction"] = [[x, y, None] for x, y, _ in row["direction"]]
            if "bars" in row:
                case["bars"] = None
            cases.append(case)
    (folder / "rows.json").write_text(json.dumps(cases))
    return cases


def prepare(home, env, samples):
    folder = home / "frames"
    folder.mkdir()
    rows = []

    def save(row, image):
        if image.shape != (720, 1280, 3):
            raise ValueError((row["name"], image.shape))
        path = folder / row["name"]
        path.with_suffix(".bgr").write_bytes(image.tobytes())
        if "ocr" in row and not cv2.imwrite(str(path.with_suffix(".png")), image):
            raise OSError(path)
        rows.append(row)

    active = json.loads((home / "installation.json").read_text())["active"]
    resource = home / "runtime" / active["core"] / "resource"
    cn = cv2.imread(str(resource / "ocr_compat/client_cn.png"))
    if cn is None:
        raise ValueError("missing built-in Chinese OCR sample")
    cn = cv2.resize(cn, (1280, 720), interpolation=cv2.INTER_AREA)
    save({"name": "client-cn", "ocr": ["开始行动", "代理指挥", "理智135/135"]}, cn)
    for n in (3, 2):
        labels = ["01:23:45", "00:45:10", "05:12:30"][:n]
        image, boxes = clocks(n, labels)
        save({"name": f"clocks-{n}", "ocr": labels, "rows": boxes}, image)
    if samples:
        for row, image in public_frames(env, folder):
            save(row, image)
    else:
        # Exercise all three native analyzers in offline mode. Unlabelled
        # probes are compared with the CPU but never counted as ground truth.
        save({"name": "smoke", "skill": [[640, 360, None]],
              "direction": [[640, 360, None]], "bars": []}, cn)
    (folder / "rows.json").write_text(json.dumps(rows))
    return rows
