"""Fixtures for bench-core-lite. All generated files live in isolated_test()."""
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import math
from pathlib import Path
import re
import subprocess
import uuid
from zipfile import ZipFile

import cv2
import numpy as np

import lite_battle
from lite_resize import resize_batch
from test_support import completion_adb, isolated_test

# Character, status and clock checks on actual game screenshots. Keep duplicate
# labels to exercise all three staff rows. Ignore unrelated UI decorations.
KEY_TEXT = {
    "staff": ["进驻信息", "香草", "杰西卡", "夜烟", "赤金", "41:06:21"]
             + ["心情", "23/24", "17:29:57"] * 3,
    "overview": ["进驻总览", "控制中枢", "会客室", "制造站", "贸易站", "进驻上限"],
    "base-a": ["控制中枢", "贸易站", "制造站", "发电站", "宿舍", "办公室", "训练室", "休息中"],
    "base-b": ["控制中枢", "贸易站", "制造站", "发电站", "办公室", "训练室", "订单交付", "可收获"],
    "factory": ["制造站B101", "赤金", "生产份数", "总剩余时间", "43:42:04", "收取", "18:22:26"],
    "stage": ["1-7", "暴君", "代理指挥", "开始行动", "2/135"],
    "maa-battle": ["2/47"],
    "or-a": ["20/35"], "or-b": ["21/35"], "ep-a": ["9/9"], "ep-b": ["1/29"],
    "or-c": ["13/24"], "or-d": ["43/47"], "or-e": ["34/37"], "or-f": ["15/21"], "or-g": ["41/42"],
    "ep-c": ["13/19"], "ep-d": ["5/26"], "ep-e": ["4/23"], "ep-f": ["26/29"],
}


def download_samples(env):
    def fetch(row):
        name, url, sha256 = row
        if not re.fullmatch(r"[a-z0-9-]+", name):
            raise ValueError(f"invalid sample name: {name}")
        # Use a file so curl can truncate partial data when it retries.
        path = Path(env["MAA_MAC_HOME"]) / (name + ".download")
        subprocess.run(
            ["curl", "-q", "-fsSL", "--proto", "=https", "--http1.1", "--max-filesize", "4194304",
             "--max-time", "35", "--retry", "2", "--retry-all-errors", "-o", path, url],
            env=env, check=True)
        data = path.read_bytes()
        if hashlib.sha256(data).hexdigest() != sha256:
            raise ValueError(f"SHA-256 mismatch for {name}")
        im = cv2.imdecode(np.frombuffer(data, np.uint8), cv2.IMREAD_COLOR)
        if im is None:
            raise ValueError(f"cannot decode {name}")
        if name.startswith("1-7-"):
            im = cv2.resize(im, (960, 720), interpolation=cv2.INTER_AREA)
            im = cv2.copyMakeBorder(im, 0, 0, 160, 160, cv2.BORDER_CONSTANT)
        elif name == "stage":
            # Only the actual game viewport in the annotated MAA guide.
            im = cv2.resize(im[7:367, 8:648], (1280, 720), interpolation=cv2.INTER_CUBIC)
        elif not name.startswith(("skill-", "dir-")):
            im = cv2.resize(im, (1280, 720), interpolation=cv2.INTER_AREA)
        return name, im

    rows = json.loads(Path(__file__).with_name("core-lite-samples.json").read_text())
    if len({row[0] for row in rows}) != len(rows):
        raise ValueError("duplicate fixture name")
    with ThreadPoolExecutor(max_workers=4) as pool:
        samples = dict(pool.map(fetch, rows))
    if missing := KEY_TEXT.keys() - samples.keys():
        raise ValueError(f"missing OCR samples: {sorted(missing)}")
    return samples


def verify_client(binary, home, env, active):
    """Load the clone and validate three tasks in an existing app, without running them."""
    adb, commands = completion_adb(home)
    facilities = ["Mfg", "Trade", "Power", "Control", "Reception", "Office", "Dorm"]
    tasks = [
        ("Infrast", dict(mode=0, facility=facilities, drones="_NotUse", smart_rest=True)),
        ("Infrast", dict(mode=10000, facility=facilities, drones="_NotUse",
                        filename="builtin://153_layout_3_times_a_day.json", plan_index=1)),
        ("Fight", dict(stage="1-7", times=1, medicine=0, stone=0, series=0)),
    ]
    profile = dict(id=str(uuid.uuid4()), name="lite-recognition", timers=[],
                   device=dict(client="Official", touch="adb", address="fixture", adb=str(adb)),
                   tasks=[dict(id=str(uuid.uuid4()), kind=k, enabled=True, name=k, params=v) for k, v in tasks])
    with (home / "settings.json").open("x") as out:
        json.dump({"profiles": [profile]}, out)
    for args, expected in [(["--probe-runtime", json.dumps(active)], "核心加载验证通过"),
                           (["--verify", profile["name"]], "队列验证通过")]:
        p = subprocess.run([binary, *args], env=env, cwd=home, capture_output=True, text=True, timeout=90)
        if p.returncode or expected not in p.stdout or commands.read_bytes():
            raise RuntimeError(f"isolated client verification failed: {p.stdout} {p.stderr}")
        if args[0] == "--verify" and re.findall(r"已验证 · (\w+)", p.stdout) != [k for k, _ in tasks]:
            raise RuntimeError(f"incomplete client queue verification: {p.stdout}")
    print("Client verified Infrast × 2 + Fight (1-7) · 0 device commands", flush=True)


def built_in_cases(resource, client):
    cases = json.loads((resource / "ocr_compat/cases.json").read_bytes())["cases"]
    cases = [c for c in cases if {"all", client}.intersection(c["clients"])]
    if not any(client in c["clients"] for c in cases):
        raise ValueError(f"no built-in {client} OCR case")
    return cases


def write_request(home, resource, client, cases):
    request = dict(resource_dir=str(resource), global_client=client, cases=cases)
    (home / "ocr-request.json").write_text(json.dumps(request))


def read_results(home, cases):
    events = json.loads((home / "ocr-results.json").read_bytes())
    results = [e["details"] for e in events if e["what"] == "OcrEvalItem"]
    if [r["id"] for r in results] != [c["id"] for c in cases]:
        raise ValueError("missing or out-of-order OCR callbacks")
    return results


def verify_regions(binary, source, active, packs, original):
    """Compare a complete installation with one local add-on at a time."""
    errors = {}
    for client, archive in packs.items():
        with isolated_test(source=source) as (home, env):
            resource = home / "runtime" / active["core"] / "resource"
            if not original:
                # Only open packs freshly made from the same private snapshot.
                if (resource / "global").exists():
                    raise ValueError("unexpected region in stripped core")
                with ZipFile(archive) as pack:
                    pack.extractall(home)
                    for item in pack.infolist():
                        if item.is_dir():
                            continue
                        path = item.filename
                        if (home / path).read_bytes() != (archive.parent / path).read_bytes():
                            raise ValueError(f"regional file mismatch: {path}")
                if [p.name for p in (resource / "global").iterdir()] != [client]:
                    raise ValueError("unexpected region restored")
            _, commands = completion_adb(home)
            cases = built_in_cases(resource, client)
            write_request(home, resource, client, cases)
            proc = subprocess.run([binary, "-test.run", "^TestCoreLiteRegion$", "-test.v"], cwd=home,
                                  env={**env, "MAA_MAC_CORE_TEST": "lite-region", "MAA_LITE_REGION": client},
                                  timeout=90, capture_output=True, text=True)
            if proc.returncode or commands.read_bytes():
                raise RuntimeError(f"{client} load failed: {proc.stdout} {proc.stderr}")
            print(client, end=" · ")
            errors[client] = score_ocr(cases, read_results(home, cases))
    return errors


def fixtures(home, resource, public):
    # Supply positive and out-of-ROI negatives to the real template matcher.
    frames = home / "frames"
    frames.mkdir()
    probes = []
    for task, template, x, y in [
        ("InfrastEnteredFlag", "InfrastOverview", 100, 150),
        ("InfrastDorm", "Dorm", 600, 360),
        ("BattleOfficiallyBegin", "BattleOfficiallyBegin", 1180, 30),
        ("BattleKillsFlag", "BattleKillsFlag", 480, 8),
    ]:
        icon = cv2.imread(str(next((resource / "template").rglob(template + ".png"))))
        h, w = icon.shape[:2]
        for hit, left, top in [(True, x, y), (False, 40, 580)]:
            frame = np.full((720, 1280, 3), (45, 39, 36), np.uint8)
            frame[top:top+h, left:left+w] = icon
            name = f"{task}-{hit}"
            if not cv2.imwrite(str(frames / (name + ".png")), frame):
                raise OSError(name)
            probes.append(dict(frame=name, task=task, hit=hit))

    cases = built_in_cases(resource, "Official")
    for n in (2, 3):
        clocks = ["01:23:45", "00:45:10", "05:12:30"][:n]
        frame = np.full((720, 1280, 3), 35, np.uint8)
        for i, clock in enumerate(clocks):
            cv2.putText(frame, clock, (460, int((i + .5) * 720 / n) + 25),
                        cv2.FONT_HERSHEY_DUPLEX, 2.4, (245, 245, 245), 4, cv2.LINE_AA)
        path = frames / f"clocks-{n}.png"
        if not cv2.imwrite(str(path), frame):
            raise OSError(path)
        cases.append(dict(id=path.stem, image=str(path), min_score=.7, expected_texts=clocks))

    if public:
        for name, image in public.items():
            if image.shape[:2] != (720, 1280):
                continue
            path = frames / (name + ".png")
            if not cv2.imwrite(str(path), image):
                raise OSError(path)
            if name in KEY_TEXT:
                cases.append(dict(id=name, image=str(path), min_score=.75, expected_texts=KEY_TEXT[name]))
        for name, tasks in {
            "base-a": ["InfrastDormMini"],
            "base-b": ["InfrastTradeMini", "InfrastPowerMini", "InfrastMfgMini", "InfrastDormMini"],
            "staff": ["InfrastStationedInfo", "InfrastEnterOperList"],
            "stage": ["StartButton1"],
            "formation": ["StartButton2"],
            "maa-battle": ["BattleOfficiallyBegin", "BattleKillsFlag"],
            "or-a": ["BattleOfficiallyBegin", "BattleKillsFlag"],
        }.items():
            probes.extend(dict(frame=name, task=task, hit=True) for task in tasks)
        probes.extend([dict(frame="base-a", task="BattleOfficiallyBegin", hit=False),
                       dict(frame="or-b", task="InfrastStationedInfo", hit=False)])

    write_request(home, resource, "Official", cases)
    return cases, probes


def native_skills(home, resource, env):
    """Check the original 64x64 crops and decisions from native SingleStep."""
    model = lite_battle.session(resource / "onnx/skill_ready_cls.onnx")
    records, images = [], []
    for name in ("or-ready", "or-empty", "ep-ready"):
        out = home / ("native-" + name)
        photos = list(out.glob("*/*.png"))
        if not photos or len({p.parent.name for p in photos}) != 1:
            raise ValueError(f"missing or inconsistent native classifier output for {name}")
        photo = photos[0]
        label = photo.parent.name
        match = re.search(r"_(\d+)_(\d+)\(c[\d.]+\)\(n[\d.]+\)\(y([\d.]+)\)", photo.name)
        if not match:
            raise ValueError(f"unexpected native crop name: {photo.name}")
        x, y, score = match.groups()
        taps = (out / "taps").read_text().splitlines()
        if (label == "y") != bool(taps) or (taps and taps[0] != f"-s fixture shell input tap {x} {y}"):
            raise ValueError(f"unexpected simulated decision for {name}: {label}, {taps}")
        images.append(cv2.imread(str(photo)))
        records.append((name, label, score, len(taps)))
    crops = resize_batch(resource, env, "skill", images)
    labels = []
    for (name, label, score, count), crop in zip(records, crops, strict=True):
        logits = lite_battle.forward(model, lite_battle.skill_input(crop))[0]
        prob = np.exp(logits - logits.max())
        prob /= prob.sum()
        if label != "cny"[prob.argmax()] or abs(float(prob[2]) - float(score)) > .01:
            raise ValueError(f"native and offline classifier disagree on {name}: {label}, {score}, {prob}")
        labels.append(label)
        print(f"SingleStep {name} · {label} · P(ready) {score} · {count} intercepted tap requests")
    return labels


def run_probes(binary, home, env, probes, replay):
    _, commands = completion_adb(home)
    (home / "probes.json").write_text(json.dumps(probes))
    proc = subprocess.run([binary, "-test.run", "^TestCoreLiteRecognition$", "-test.v"],
                          cwd=home, env={**env, "MAA_MAC_CORE_TEST": "lite",
                                         "MAA_LITE_REPLAY": "1" if replay else "0"},
                          timeout=150, capture_output=True, text=True)
    log = commands.read_text()
    if re.search(r"\b(input|am|monkey|reboot|install|uninstall|push)\b", log):
        raise RuntimeError(f"unexpected simulated device action: {log}")
    if proc.returncode != 0 or log.count("screencap -p") < len(probes):
        raise RuntimeError(f"{proc.stdout}\n{proc.stderr}\n{log[-600:]}")
    for timing in re.findall(r"EvalOCR .+ median \d+ ms", proc.stdout):
        print(timing)
    decisions = json.loads((home / "decisions.json").read_bytes())
    return decisions, log.count("screencap -p")


def run_core(binary, home, env, resource, public):
    cases, probes = fixtures(home, resource, public)
    decisions, captures = run_probes(binary, home, env, probes, bool(public))
    results = read_results(home, cases)
    misses = [p["frame"] + "/" + p["task"] for p, match in zip(probes, decisions, strict=True)
              if (match != "LiteMiss") != p["hit"]]
    print(f"Custom {len(probes) - len(misses)}/{len(probes)} · {captures} simulated captures across all tasks")
    if misses:
        print("  unexpected matches or misses:", ", ".join(misses))
    if any(p["frame"] not in public and (match != "LiteMiss") != p["hit"]
           for p, match in zip(probes, decisions)):
        raise RuntimeError("failed synthetic Custom controls")
    if public:
        decisions.extend(native_skills(home, resource, env))
    return score_ocr(cases, results), decisions


def diagnose_dorm(binary, snapshot, active, public):
    """A separate scale sensitivity check. Never patch a measured variant."""
    targets = {"base-a", "base-b"}
    frames = [n for n, image in public.items() if image.shape[:2] == (720, 1280)]
    for scale in (1, 1.08):
        with isolated_test(source=snapshot) as (home, env):
            resource = home / "runtime" / active["core"] / "resource"
            path, = (resource / "template").rglob("DormMini.png")
            if scale != 1:
                image = cv2.imread(str(path))
                image = cv2.resize(image, None, fx=scale, fy=scale, interpolation=cv2.INTER_LINEAR)
                if not cv2.imwrite(str(path), image):
                    raise OSError(path)
            _, probes = fixtures(home, resource, public)
            write_request(home, resource, "Official", built_in_cases(resource, "Official"))
            checks = [p for p in probes if p["task"] == "InfrastDorm"]
            checks.extend(dict(frame=n, task="InfrastDormMini") for n in frames)
            decisions, _ = run_probes(binary, home, env, checks, False)
            if decisions[:2] != ["LiteInfrastDorm", "LiteMiss"]:
                raise RuntimeError("failed full-size dorm controls")
            hits = {n for n, d in zip(frames, decisions[2:], strict=True) if d != "LiteMiss"}
            print(f"DormMini ×{scale} · hits {len(hits & targets)}/{len(targets)} · "
                  f"other matches {len(hits - targets)}/{len(frames) - len(targets)} · {sorted(hits)}", flush=True)


def normalized(text):
    return "".join(text.split())


def score_ocr(cases, results):
    metrics = {}
    errors = {}
    for c, r in zip(cases, results, strict=True):
        if not r["ok"] or r["active_backend"] != "cpu" or r["fell_back_to_cpu"]:
            raise RuntimeError(f"unexpected OCR runtime: {r}")
        expected = [normalized(text) for text in c["expected_texts"]]
        lines = r["results"]
        if any(not math.isfinite(t["score"]) for t in lines):
            raise ValueError("non-finite OCR score")
        actual = [normalized(t["text"]) for t in lines if t["score"] >= c["min_score"]]
        if c["id"] in KEY_TEXT:
            group = "base" if c["id"] in ("staff", "overview", "base-a", "base-b", "factory") else "battle"
            missing = Counter(expected) - Counter(actual)
            if missing:
                errors[c["id"]] = dict(missing)
                print(c["id"], "missing", dict(missing))
        else:
            # Match MaaWpfGui's OcrCompatTestService: ordered, exact line count,
            # whitespace ignored and an individual minimum score per result.
            passed = len(lines) == len(expected) and actual == expected
            group = "clocks" if c["id"].startswith("clocks-") else "built-in"
            if not passed:
                errors[c["id"]] = actual
                print(c["id"], "expected", expected, "got", actual)
        good, total = metrics.get(group, (0, 0))
        if group in ("base", "battle"):
            metrics[group] = (good + len(expected) - missing.total(), total + len(expected))
        else:
            metrics[group] = (good + int(passed), total + 1)
    print("OCR", " · ".join(f"{k} {n}/{total}" for k, (n, total) in metrics.items()), flush=True)
    return errors
