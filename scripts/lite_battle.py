"""Offline battle decisions, following MaaCore 1b82605302's Vision/Battle code."""
import os
from pathlib import Path
from statistics import median
import time

import numpy as np
import onnxruntime as ort

from lite_resize import resize_batch


# Hand-marked icon/character centres on the normalized frames. A 1-7 screenshot
# is 4:3, so fit it into 960x720 with 160px side bars and keep square icons.
# Each 1-7 row enumerates the deployed operators, then those with a yellow icon.
# A label is a visible ready icon, not a prediction about skill cooldown.
SKILL_CENTRES = {
    "A": (411, 132), "B": (485, 209), "C": (370, 417), "D": (398, 275),
    "E": (406, 209), "F": (387, 347), "G": (459, 416), "H": (486, 131),
}
STAGE = {
    "06": ("E", ""), "08": ("EBF", ""), "11": ("ABCEFG", ""),
    "12": ("ABCDEFG", "AB"), "13": ("ABCDEFG", "AB"),
    "15": ("ABCDEFG", "ABC"), "16": ("ABCDEFGH", "ABC"),
    "18": ("ABCDEFGH", "AC"), "19": ("ABCDEFGH", "ACD"),
}
OTHER_SKILLS = {
    "or-a": [(427, 397, True)], "or-b": [(401, 218, True)],
    "ep-a": [(467, 125, True), (550, 215, True), (547, 296, True),
             (352, 379, True), (810, 215, False), (810, 296, False)],
    "ep-b": [(640, 329, True)],
    "or-c": [(534, 398, True)], "or-d": [(589, 354, False)],
    "or-e": [(815, 216, True), (898, 216, False)],
    "or-f": [(727, 255, True), (630, 87, False), (809, 87, False), (810, 181, False)],
    "or-g": [(373, 178, True), (286, 88, False), (359, 259, False)],
    "ep-c": [(841, 221, True)],
    "ep-d": [(506, 370, True), (439, 132, False), (681, 272, False)],
    "ep-e": [(484, 187, True), (876, 103, False), (555, 319, False)],
    "ep-f": [(396, 172, False), (465, 238, False), (564, 123, False), (552, 337, False)],
}
# 0 right, 1 down, 2 left, 3 up. In the bottom row of 1-7, Ansel and
# 12F face away from the viewer. Omit the frame obscured by the explosion.
BOTTOM_UP = [(370, 489, 3), (459, 489, 3)]
DIRECTIONS = {
    "1-7-06": [(407, 283, 0)],
    "1-7-08": [(407, 283, 0), (388, 421, 0)],
    "1-7-12": [(485, 283, 0), (388, 421, 0), *BOTTOM_UP],
    "1-7-15": [(407, 283, 0), (485, 283, 0), (388, 421, 0), *BOTTOM_UP],
    "1-7-19": [(407, 283, 0), (485, 283, 0), (388, 421, 0), *BOTTOM_UP],
    "or-a": [(427, 507, 2)], "or-b": [(401, 324, 0)],
    "ep-a": [(466, 231, 1), (549, 316, 0), (547, 400, 0),
             (352, 478, 0), (811, 401, 2)],
    "or-c": [(534, 505, 0)], "or-d": [(424, 133, 0)],
    "or-e": [(815, 322, 2)], "or-f": [(727, 362, 2), (630, 199, 1), (810, 197, 2)],
    "or-g": [(287, 191, 0), (373, 286, 0)],
    "ep-d": [(439, 246, 2), (681, 380, 2), (506, 474, 2)],
    "ep-e": [(875, 213, 1)], "ep-f": [(396, 274, 0), (466, 344, 0)],
}
# Approximate centres of the visible friendly HP bars. A separate radius
# check against these annotations avoids treating every baseline box as truth.
HP = {
    "A": (411, 239), "B": (484, 313), "C": (370, 523), "D": (398, 380),
    "E": (408, 313), "F": (387, 453), "G": (459, 523), "H": (486, 239),
}
BARS = {
    **{"1-7-" + suffix: [HP[x] for x in deployed] for suffix, (deployed, _) in STAGE.items()},
    "or-a": [(427, 544)], "or-b": [(401, 363)], "ep-b": [(640, 474)],
    "ep-a": [(466, 269), (550, 361), (547, 439), (353, 524), (810, 360), (810, 436)],
    "maa-battle": [(905, 367), (1000, 508), (1030, 589)],
    "or-c": [(534, 545)], "or-d": [(424, 176), (589, 498)],
    "or-e": [(815, 361), (898, 361)],
    "or-f": [(727, 398), (630, 232), (810, 232), (810, 327)],
    "or-g": [(286, 234), (373, 234), (373, 323), (359, 397)],
    "ep-c": [(841, 368)], "ep-d": [(506, 515), (439, 276), (681, 418)],
    "ep-e": [(484, 335), (875, 249), (555, 467)],
    "ep-f": [(396, 314), (465, 386), (564, 268), (552, 479)],
    "base-a": [], "base-b": [], "staff": [], "overview": [], "formation": [], "stage": [],
}


def tensor(image):
    # OnnxHelper::image_to_tensor: RGB, CHW, float32.
    return np.ascontiguousarray(image[:, :, ::-1].transpose(2, 0, 1)[None],
                                dtype=np.float32) * np.float32(1 / 255)


def skill_input(image):
    x = tensor(image)
    mean = np.array([.485, .456, .406], np.float32).reshape(1, 3, 1, 1)
    std = np.array([.229, .224, .225], np.float32).reshape(1, 3, 1, 1)
    return (x - mean) / std


def overlap(a, b):
    x, y, w, h = a[:4]
    u, v, s, t = b[:4]
    return max(0, min(x + w, u + s) - max(x, u)) * max(0, min(y + h, v + t) - max(y, v))


def boxes(output):
    # BattlefieldDetector and VisionHelper::NMS. The latter suppresses by
    # intersection / candidate area (not IoU), after integer conversion.
    if output.shape != (1, 5, 8400):
        raise ValueError(f"unexpected operators_det output {output.shape}")
    raw = output[0].T
    candidates = raw[raw[:, 4] >= np.float32(.3)]
    kept = []
    for x, y, w, h, score in sorted(candidates, key=lambda row: -row[4]):
        x, y, w, h = (int(float(a) / scale) for a, scale in
                      zip((x, y, w, h), (.5, 640 / 720, .5, 640 / 720)))
        box = (x - w // 2, y - h // 2, w, h, float(score))
        if not any(overlap(other, box) > .7 * w * h for other in kept):
            kept.append(box)
    return kept


def session(path):
    options = ort.SessionOptions()
    # OnnxSessions::reset_session_options (CPU).
    cpus = os.cpu_count() or 1
    options.intra_op_num_threads = 1 if cpus <= 2 else 2 if cpus <= 4 else 3 if cpus <= 12 else 4
    return ort.InferenceSession(str(path), sess_options=options, providers=["CPUExecutionProvider"])


def forward(model, data):
    output = model.run(None, {model.get_inputs()[0].name: data})[0]
    if not np.isfinite(output).all():
        raise ValueError("non-finite ONNX output")
    return output


def crops(frames, skill):
    if skill:
        for name, ready in (("skill-y", True), ("skill-effect", None), ("skill-n", False)):
            yield name, frames[name], ready
        points = dict(OTHER_SKILLS)
        for suffix, (deployed, active) in STAGE.items():
            points["1-7-" + suffix] = [(*SKILL_CENTRES[k], k in active) for k in deployed]
    else:
        yield "dir-down", frames["dir-down"], 1
        yield "dir-left", frames["dir-left"], 2
        points = DIRECTIONS
    radius = 32 if skill else 48
    for name, labels in points.items():
        for x, y, label in labels:
            crop = frames[name][y-radius:y+radius, x-radius:x+radius]
            if crop.shape[:2] != (2 * radius, 2 * radius):
                raise ValueError(f"invalid crop {name} at {x},{y}")
            yield f"{name}@{x},{y}", crop, label


def recognize(resource: Path, frames, env):
    results = {}
    for key, file in (("skill", "skill_ready_cls"), ("direction", "deploy_direction_cls"),
                      ("bars", "operators_det")):
        model = session(resource / "onnx" / (file + ".onnx"))
        samples = ([(n, frames[n], labels) for n, labels in BARS.items()] if key == "bars"
                   else list(crops(frames, key == "skill")))
        names, images, labels = zip(*samples)
        if key != "direction":
            images = resize_batch(resource, env, key, images)
        preprocess = skill_input if key == "skill" else tensor
        forward(model, preprocess(images[0]))
        elapsed, rows = [], {}
        for name, image, expected in zip(names, images, labels, strict=True):
            data = preprocess(image)
            start = time.perf_counter()
            output = forward(model, data)
            elapsed.append((time.perf_counter() - start) * 1000)
            if key == "bars":
                rows[name] = boxes(output)
            else:
                logits = output[0]
                p = np.exp(logits - logits.max())
                p /= p.sum()
                label = int(p.argmax())
                rows[name] = (label == 2 if key == "skill" else label,
                              expected, float(p[2] if key == "skill" else p[label]), label)
        results[key] = rows
        results[key + "_ms"] = median(elapsed)
    return results


def pair(a, b):
    """One-to-one IoU matches for the *same* scene under two precisions."""
    matches = []
    remaining = list(b)
    for ref in a:
        def iou(box):
            area = overlap(ref, box)
            return area / (ref[2] * ref[3] + box[2] * box[3] - area)
        if remaining:
            best = max(remaining, key=iou)
            if iou(best) >= .5:
                matches.append((iou(best), abs(ref[4] - best[4])))
                remaining.remove(best)
    return matches


def compare(results, baseline):
    equivalent = True
    for key in ("skill", "direction"):
        rows = results[key]
        marked = [v for v in rows.values() if v[1] is not None]
        good = sum(pred == label for pred, label, _, _ in marked)
        flips = [name for name, row in rows.items() if row[0] != baseline[key][name][0]]
        delta = max(abs(row[2] - baseline[key][name][2]) for name, row in rows.items())
        equivalent &= not flips
        print(f"{key} {good}/{len(marked)} · changes {len(flips)}/{len(rows)} · "
              f"max score Δ {delta:.4f} · {results[key + '_ms']:.2f} ms")
        if key == "skill":
            pos = sum(row[1] is True for row in marked)
            missed = sum(not row[0] and row[1] is True for row in marked)
            false = sum(row[0] and row[1] is False for row in marked)
            print(f"  missed {missed}/{pos} · false ready {false}/{len(marked) - pos} · "
                  f"skill-y P(ready) {rows['skill-y'][2]:.4f}")
        else:
            for label, direction in enumerate(("right", "down", "left", "up")):
                predictions = [row[0] for row in marked if row[1] == label]
                print(f"  {direction} {predictions.count(label)}/{len(predictions)}")
        if flips:
            print("  changed decisions:", ", ".join(flips))

    hits = extras = totals = new = lost = 0
    pairs = []
    for name, expected in BARS.items():
        found, original = results["bars"][name], baseline["bars"][name]
        centres = list(expected)
        totals += len(centres)
        for x, y, w, h, _ in found:
            point = min(centres, key=lambda p: abs(x+w//2-p[0]) + abs(y+h//2-p[1]), default=None)
            if point and abs(x + w//2 - point[0]) <= 24 and abs(y + h//2 - point[1]) <= 16:
                hits += 1
                centres.remove(point)
            else:
                extras += 1
        matched = pair(original, found)
        pairs.extend(matched)
        new += len(found) - len(matched)
        lost += len(original) - len(matched)
        if len(matched) != len(found) or len(matched) != len(original):
            print(f"  {name}: {len(original)} → {len(found)}, {len(matched)} paired")
    print(f"bars {hits}/{totals} · extra {extras} · vs baseline +{new}/-{lost} · "
          f"{results['bars_ms']:.2f} ms")
    if pairs:
        print(f"  {len(pairs)} paired · minimum IoU {min(x[0] for x in pairs):.3f} · "
              f"max score Δ {max(x[1] for x in pairs):.4f}")
    return equivalent and not new and not lost
