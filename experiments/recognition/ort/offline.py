"""Worker with only ctypes and the official MaaCore in a disposable process."""
import ctypes as c
import json
import os
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from worker import CALLBACK, Core, MODELS


def main():
    core = Core("official")
    try:
        probe = c.CDLL(str(Path("probe.dylib").resolve()))
        core.probe = probe.MaaMyGOBattleProbeV1
        core.probe.argtypes = [c.c_void_p, c.c_void_p, c.c_uint64, c.c_int32, c.c_int32, c.c_int32,
                               CALLBACK, c.c_void_p]
        core.probe.restype = c.c_uint8
        counts = None
        if sys.argv[1] != "stock":
            adapter = c.CDLL(str(core.root / "libonnxruntime.1.29.0.dylib"))
            r3 = os.environ.get("MYGO_BENCH_ORT_R3") == "1"
            counts = adapter.MaaMyGOOrtCountV3 if r3 else adapter.ReplayCount
            if r3 and sys.argv[1] == "adapter" and adapter.MaaMyGOOrtPrepareV3() != 31:
                raise RuntimeError("r3 initial model check did not pass")
            counts.argtypes, counts.restype = [c.c_int, c.c_int], c.c_uint64
        cn = core.root / "resource/ocr_compat/client_cn.png"
        if sys.argv[1] in ("modified", "disabled"):
            results = {key: core.ocr(cn, "path", regions)[1] for key, regions in
                       [("page", None), ("line", [[73, 45, 152, 54]])]}
            hits = [counts(k, 0) for k in (3, 4)]
            if [bool(n) for n in hits] != [sys.argv[1] == "modified", False]:
                raise ValueError(f"unexpected detector/recognizer hits: {hits}")
            Path("result.json").write_text(json.dumps(dict(results=results, hits=hits), allow_nan=False))
            return
        rows = json.loads(Path("frames/rows.json").read_text())
        results = {k: {} for k in MODELS[:3]}
        times = {k: [] for k in MODELS[:3]}
        for i in range(4):
            for row in rows:
                name = row["name"]
                raw = (Path("frames") / (name + ".bgr")).read_bytes()
                for kind, key in enumerate(MODELS[:3]):
                    if key not in row:
                        continue
                    for xy in ([[]] if kind == 2 else [item[:2] for item in row[key]]):
                        ms, value = core.battle(raw, kind, *xy)
                        label = name if not xy else f"{name}@{xy[0]},{xy[1]}"
                        if results[key].setdefault(label, value) != value:
                            raise ValueError(f"unstable {key} for {label}")
                        if i:
                            times[key].append(ms)
        for key, regions in [("page", None), ("line", [[73, 45, 152, 54]])]:
            times[key] = []
            for i in range(4):
                ms, words = core.ocr(cn, "path", regions)
                if not words or results.setdefault(key, words) != words:
                    raise ValueError(f"empty or unstable {key}")
                if i:
                    times[key].append(ms)
        results["ocr"] = {}
        for row in rows:
            if "ocr" in row:
                name = row["name"]
                results["ocr"][name] = core.ocr((Path("frames") / (name + ".png")).resolve(), "path")[1]
        counters = {k: [counts(i, j) for j in range(4)] for i, k in enumerate(MODELS)} if counts else {}
        Path("result.json").write_text(json.dumps(dict(results=results, counts=counters, times=times), allow_nan=False))
    finally:
        core.close()


if __name__ == "__main__":
    main()
