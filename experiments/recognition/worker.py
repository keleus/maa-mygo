"""One isolated process per backend. Do not import cv2 or Python ORT here."""
import ctypes as c
import json
import math
import os
from pathlib import Path
import sys
import time
import zlib

CALLBACK = c.CFUNCTYPE(None, c.c_int32, c.c_char_p, c.c_void_p)
MODELS = ("skill", "direction", "bars", "det", "rec")
FULL = [0, 0, 1280, 720]


def elapsed(start):
    return round((time.perf_counter() - start) * 1000, 4)


class Core:
    def __init__(self, mode):
        home = Path(os.environ["MAA_MAC_HOME"]).resolve()
        if home != Path.cwd() or os.environ.get("MAA_MAC_TEST") != "1" or not (home / ".maamac-test").is_file():
            raise RuntimeError("requires isolated_test")
        active = json.loads((home / "installation.json").read_text())["active"]
        self.root = home / "runtime" / active["core"]
        start = time.perf_counter()
        lib = c.CDLL(str(self.root / "libMaaCore.dylib"))
        self.lib_ms = elapsed(start)
        ptr, text, size, flag, integer = c.c_void_p, c.c_char_p, c.c_uint64, c.c_uint8, c.c_int32

        def bind(name, result, *args):
            f = getattr(lib, name)
            f.restype, f.argtypes = result, list(args)
            return f

        self.destroy = bind("AsstDestroy", None, ptr)
        self.experimental = mode not in ("official", "official-webgpu")
        if self.experimental:
            self.frame = bind("MaaMyGOFrameOcrV1", flag, ptr, ptr, size, text, CALLBACK, ptr)
            self.probe = bind("MaaMyGOBattleProbeV1", flag, ptr, ptr, size, integer, integer, integer, CALLBACK, ptr)
            self.count = bind("MaaMyGOModelCountV1", size, integer, integer)
        else:
            self.legacy = bind("AsstEvalOcr", flag, text, CALLBACK, ptr)
        self.version = bind("AsstGetVersion", text)().decode()
        self.events = []
        self.callback = CALLBACK(lambda code, data, cookie: self.events.append((code, data)))
        userdir = home / "core-data"
        userdir.mkdir()
        if not bind("AsstSetUserDir", flag, text)(os.fsencode(userdir)):
            raise RuntimeError("user directory rejected")
        option = bind("AsstSetStaticOption", flag, integer, text)
        if mode in ("webgpu", "hybrid", "missing-hybrid", "mac-only", "official-webgpu") and not option(2, b"webgpu:0"):
            raise RuntimeError("WebGPU not available")
        load = bind("AsstLoadResource", flag, text)
        for folder, key in (("runtime", "core"), ("resources", "resource"), ("ota", "ota")):
            if active.get(key) and not load(os.fsencode(home / folder / active[key])):
                raise RuntimeError(f"could not load {key}")
        self.handle = bind("AsstCreate", ptr)()
        if not self.handle:
            raise RuntimeError("failed to create MaaCore")
        self.init_ms = elapsed(start)
        self.backends = set()

    def counters(self, counter=0):
        if not self.experimental:
            return {}
        return {key: self.count(i, counter) for i, key in enumerate(MODELS)}

    def ocr(self, image, fmt, rois=None):
        self.events.clear()
        rows = rois or [FULL]
        start = time.perf_counter()
        if fmt == "path":
            request = {"resource_dir": str(self.root), "global_client": "Official",
                       "cases": [{"id": str(i), "image": str(image), "roi": roi, "without_det": bool(rois)}
                                 for i, roi in enumerate(rows)]}
            if not self.legacy(json.dumps(request).encode(), self.callback, None):
                raise RuntimeError("AsstEvalOcr failed")
        else:
            for roi in rows:
                request = {"format": fmt, "roi": roi, "without_det": bool(rois)}
                if not self.frame(self.handle, image, len(image), json.dumps(request).encode(), self.callback, None):
                    raise RuntimeError(f"frame OCR failed: {request}")
        duration = elapsed(start)
        events = [json.loads(data) for code, data in self.events if code == 20003]
        items = [e["details"] for e in events if e["what"] == "OcrEvalItem"]
        if len(items) != len(rows) or any(not e["ok"] or e.get("fell_back_to_cpu") for e in items):
            raise RuntimeError(f"invalid OCR response: {items}")
        self.backends.update(e["active_backend"] for e in items)
        words = [w for e in items for w in e["results"]]
        if any(not math.isfinite(w["score"]) for w in words):
            raise ValueError("non-finite OCR score")
        return duration, words

    def battle(self, raw, kind, x=0, y=0):
        self.events.clear()
        if not self.probe(self.handle, raw, len(raw), kind, x, y, self.callback, None):
            raise RuntimeError(f"battle probe failed at {kind}, {x}, {y}")
        (code, data), = self.events
        if code != kind:
            raise RuntimeError("wrong battle callback")
        result = json.loads(data)
        return result["us"] / 1000, result["values"]

    def close(self):
        self.destroy(self.handle)
        self.handle = None


def replay(core, rows, rounds, mode):
    """Keep decoding/I/O outside the timed loop, except the path ABI itself."""
    folder = Path("frames")
    fmt = "bgr" if core.experimental else "path"
    images = {r["name"]: (folder / (r["name"] + ".bgr")).read_bytes() for r in rows}
    paths = {name: (folder / (name + ".png")).absolute() for name in images}
    cold = {}
    times = {}
    outputs = {}

    def record(key, label, pair):
        duration, value = pair
        if not math.isfinite(duration) or duration < 0:
            raise ValueError("invalid measurement")
        times.setdefault(key, {}).setdefault(label, []).append(duration)
        previous = outputs.setdefault(key, {}).setdefault(label, value)
        if previous != value:
            raise RuntimeError(f"nondeterministic {key} output for {label}")

    # A three-clock page exercises both detector and recognizer on first use.
    first = "clocks-3"
    cold["ocr"] = core.ocr(images[first] if core.experimental else paths[first], fmt)[0]
    if core.experimental:
        for kind, key in enumerate(MODELS[:3]):
            item = next(r for r in rows if key in r)
            xy = item[key][0][:2] if kind < 2 else []
            cold[key] = core.battle(images[item["name"]], kind, *xy)[0]

    for index in range(rounds):
        for row in (rows if index % 2 == 0 else reversed(rows)):
            name = row["name"]
            raw = images[name]
            if "ocr" in row:
                data = raw if core.experimental else paths[name]
                record("ocr", name, core.ocr(data, fmt))
                if "rows" in row:
                    record("rows", name, core.ocr(data, fmt, row["rows"]))
                if mode == "cpu" and name in ("client-cn", "clocks-3"):
                    record("png", name, core.ocr(paths[name].read_bytes(), "png"))
            if core.experimental:
                for kind, key in enumerate(MODELS[:2]):
                    for x, y, _ in row.get(key, []):
                        record(key, f"{name}@{x},{y}", core.battle(raw, kind, x, y))
                if "bars" in row:
                    record("bars", name, core.battle(raw, 2))

    return {"mode": mode, "version": core.version, "init_ms": core.init_ms, "lib_ms": core.lib_ms,
            "cold": cold, "times": times, "results": outputs, "backends": sorted(core.backends),
            "hits": core.counters(), "failures": core.counters(1), "reviews": core.counters(2)}


def stress_pass(core):
    folder = Path(os.environ["MYGO_BENCH_STRESS_INPUT"])
    if not (folder / ".maamac-test").is_file():
        raise RuntimeError("expected an isolated stress fixture")
    frame = (c.c_uint8 * (1280 * 720 * 3))()
    scores = []
    durations = []
    with (folder / "skills.bgr").open("rb") as source:
        while patch := source.read(64 * 64 * 3):
            if len(patch) != 64 * 64 * 3:
                raise ValueError("partial skill crop")
            for y in range(64):
                c.memmove(c.addressof(frame) + ((328+y)*1280 + 608)*3, patch[y*192:(y+1)*192], 192)
            ms, values = core.battle(frame, 0, 640, 360)
            scores.append(values)
            durations.append(ms)
    scenes = folder / "scenes"
    result = {"direction": {}, "bars": {}}
    for i, row in enumerate(json.loads((scenes / "rows.json").read_text())):
        raw = zlib.decompress((scenes / str(i)).read_bytes())
        name = row["name"]
        for x, y, _ in row.get("direction", []):
            result["direction"][f"{name}@{x},{y}"] = core.battle(raw, 1, x, y)[1]
        if "bars" in row:
            result["bars"][name] = core.battle(raw, 2)[1]
    return {"scores": scores, "ms": durations, "hits": core.counters(), "scenes": result,
            "failures": core.counters(1), "reviews": core.counters(2)}


if __name__ == "__main__":
    mode, count = sys.argv[1:]
    core = Core(mode)
    try:
        if count == "stress":
            report = stress_pass(core)
        else:
            records = json.loads(Path("frames/rows.json").read_text())
            report = replay(core, records, int(count), mode)
    finally:
        core.close()
    Path("result.json").write_text(json.dumps(report, allow_nan=False))
