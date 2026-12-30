"""Accuracy gates and timing summaries. Labels and CPU agreement are separate."""
from collections import Counter
from math import ceil, isfinite
from statistics import median

from fixtures import BASE


def iou(a, b):
    x, y, w, h = a[:4]
    u, v, s, t = b[:4]
    if min(w, h, s, t) <= 0:
        return 0
    area = max(0, min(x+w, u+s) - max(x, u)) * max(0, min(y+h, v+t) - max(y, v))
    return area / (w*h + s*t - area)


def pairs(left, right, score, minimum):
    """Maximum cardinality matching, preferring the closest available box."""
    choices = [sorted((j for j, b in enumerate(right) if score(a, b) >= minimum),
                      key=lambda j: -score(a, right[j])) for a in left]
    owner = {}

    def match(i, seen):
        for j in choices[i]:
            if j in seen:
                continue
            seen.add(j)
            if j not in owner or match(owner[j], seen):
                owner[j] = i
                return True
        return False

    for i in range(len(left)):
        match(i, set())
    return [(left[i], right[j]) for j, i in owner.items()]


def proximity(box, point):
    x, y, w, h = box[:4]
    dx, dy = abs(x + w//2 - point[0]), abs(y + h//2 - point[1])
    return 0 if dx > 24 or dy > 16 else 1 / (1 + dx + dy)


def battle(rows, results, reference):
    stable = True
    for key, size in (("skill", 3), ("direction", 4)):
        correct = total = changes = false_ready = 0
        drift = 0
        for row in rows:
            for x, y, expected in row.get(key, []):
                name = f"{row['name']}@{x},{y}"
                actual = results[key][name]
                base = reference[key][name]
                if len(actual) != size or any(not 0 <= p <= 1 for p in actual) or abs(sum(actual) - 1) > .001:
                    raise ValueError(f"invalid probabilities {name}")
                index = actual.index(max(actual))
                changes += index != base.index(max(base))
                drift = max(drift, max(abs(a-b) for a, b in zip(actual, base, strict=True)))
                if expected is not None:
                    value = index == 2 if key == "skill" else index
                    correct += value == expected
                    false_ready += key == "skill" and value and not expected
                    total += 1
        suffix = f", false ready {false_ready}" if key == "skill" else ""
        if not results.get(key):
            continue
        labels = f"labelled {correct}/{total}{suffix}" if total else f"{len(results[key])} probes"
        print(f"  {key} {labels}, class changes {changes}, max ΔP {drift:.6f}")
        stable &= changes == 0

    good = total = extra = added = lost = matched = 0
    worst = 1
    for row in rows:
        if "bars" not in row:
            continue
        name = row["name"]
        found, original = results["bars"][name], reference["bars"][name]
        if row["bars"] is not None:
            marked = pairs(found, row["bars"], proximity, .001)
            good += len(marked)
            total += len(row["bars"])
            extra += len(found) - len(marked)
        same = pairs(original, found, iou, .5)
        added += len(found) - len(same)
        lost += len(original) - len(same)
        matched += len(same)
        for a, b in same:
            worst = min(worst, iou(a, b))
    labels = f"labelled {good}/{total}, extra {extra}" if total else f"{len(results['bars'])} frames"
    overlap = f", min IoU {worst:.3f}" if matched else ""
    print(f"  bars {labels}, CPU pairs {matched} +{added}/-{lost}{overlap}")
    return stable and not added and not lost


def ocr(rows, results, reference):
    good, total, misses = Counter(), Counter(), {}
    diff_frames = []
    drift = 0
    count = 0
    for row in rows:
        if "ocr" not in row:
            continue
        name = row["name"]
        expected = row["ocr"]
        group = "base" if name in BASE else "battle" if "url" in row else "controls"
        lines = results["ocr"][name]
        original = reference["ocr"][name]
        words = Counter("".join(w["text"].split()) for w in lines if w["score"] >= .75)
        absent = Counter(expected) - words
        if absent:
            misses[name] = list(absent.elements())
        good[group] += len(expected) - absent.total()
        total[group] += len(expected)
        count += len(lines)
        if [(w["text"], w["rect"]) for w in lines] != [(w["text"], w["rect"]) for w in original]:
            diff_frames.append(name)
        else:
            drift = max(drift, max((abs(a["score"]-b["score"]) for a, b in zip(lines, original)), default=0))
        if name in results.get("png", {}) and results["png"][name] != lines:
            raise ValueError(f"PNG and BGR diverged: {name}")
        if "rows" in row:
            for key in ("ocr", "rows"):
                observed = results[key][name]
                ordered = sorted(observed, key=lambda w: w["rect"][1] + w["rect"][3] / 2)
                clocks = ["".join(w["text"].split()) for w in ordered if w["score"] >= .7]
                if clocks != expected or len(ordered) != len(expected) or any(
                    int((w["rect"][1] + w["rect"][3]/2) * len(expected) / 720) != i
                    for i, w in enumerate(ordered)
                ):
                    raise ValueError(f"{name}/{key} clock mismatch: {observed}")
    print("  OCR " + ", ".join(f"{k} {good[k]}/{v}" for k, v in total.items()) +
          f", {count} lines, changed text/box frames {len(diff_frames)}, max Δscore on unchanged frames {drift:.6f}")
    if diff_frames or misses:
        print(f"  differences {diff_frames}, missed labels {misses}")
    return not diff_frames and not misses


def describe(data):
    ordered = sorted(data)
    return f"{median(ordered):.2f}/{ordered[ceil(len(ordered)*.95)-1]:.2f}"


def summarize(rows, run, official, cpu):
    print(f"\n{run['mode']}  {run['version']}  load {run['init_ms']:.1f} ms "
          f"(dlopen {run['lib_ms']:.1f} ms), first calls in ms {run['cold']}")
    if run["hits"]:
        print(f"  Core ML calls {run['hits']}, failures {run['failures']}, reviews {run['reviews']}")
    print("  hot median/p95 ms")
    timings = run["times"]
    for group, names in (("base", BASE), ("battle OCR", {r["name"] for r in rows if "url" in r} - BASE),
                         ("Chinese control", {"client-cn"}), ("3 clocks", {"clocks-3"}),
                         ("2 clocks", {"clocks-2"})):
        subset = [t for name, vals in timings["ocr"].items() if name in names for t in vals]
        if subset:
            print(f"    {group} {describe(subset)}")
    for key in ("rows", "png"):
        for name, vals in timings.get(key, {}).items():
            print(f"    {key} {name} {describe(vals)}")
    for key in ("skill", "direction", "bars"):
        if key in timings:
            print(f"    {key} {describe(t for samples in timings[key].values() for t in samples)}")
    stable = ocr(rows, run["results"], official["results"])
    if "bars" in run["results"]:
        stable &= battle(rows, run["results"], cpu["results"])
    return stable


def skill_diff(run, reference):
    changes = ready = 0
    drift = 0
    for actual, base in zip(run["scores"], reference["scores"], strict=True):
        if len(actual) != 3 or not all(isfinite(p) and 0 <= p <= 1 for p in actual) or abs(sum(actual)-1) > .001:
            raise ValueError("invalid skill probabilities")
        a, b = actual.index(max(actual)), base.index(max(base))
        changes += a != b
        ready += (a == 2) != (b == 2)
        drift = max(drift, max(abs(x-y) for x, y in zip(actual, base, strict=True)))
    print(f"  {len(run['scores'])} skill probes, {run['reviews']['skill']} reviews, {changes} class changes, "
          f"{ready} ready changes, max ΔP {drift:.6f}, hot median/p95 {describe(run['ms'][1:])} ms, "
          f"total including first call {sum(run['ms'])/1000:.2f} s")
    return not changes
