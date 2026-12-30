"""Build only the adapter and specialized ONNX graphs, without an Apple SDK."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys

import onnx
import ziglang

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))
from compile_models import MODELS, specialize

ORT = "libonnxruntime.1.29.0.dylib"
HEADERS = {
    "onnxruntime_c_api.h": "acc0cf4b3f28d39339c76770d76164bb7a0637dc89f5fde764b4017b632f6743",
    "onnxruntime_ep_c_api.h": "e6c986c9e98583f8113b2c6bc3864814883b806d501cf24da4d239c45753e235",
    "onnxruntime_error_code.h": "5ce3b054e798eced8d14f5b86e98692fd33470463f96194ce0700a2d53dd8721",
}


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def build(resource, include, folder, env):
    for name, digest in HEADERS.items():
        if sha(include / name) != digest:
            raise ValueError("unexpected ONNX Runtime API header " + name)
    models = folder / "models"
    models.mkdir()
    rows = []
    for name, (relative, (h, w), digest) in MODELS.items():
        path = resource / (relative + ".onnx")
        if sha(path) != digest:
            raise ValueError(f"unverified model {name}")
        original = onnx.load(path)
        model = specialize(path, name, name != "bars")
        x, = model.graph.input
        y, = model.graph.output
        for dim, n in zip(x.type.tensor_type.shape.dim, (1, 3, h, w), strict=True):
            if dim.dim_param:
                dim.dim_value = n
            elif dim.dim_value != n:
                raise ValueError("unexpected input dimensions")
        shape = {"skill": [1, 3], "direction": [1, 4], "bars": [1, 5, 8400],
                 "det": [1, 1, 544, 960], "rec": [1, 40, 18710]}[name]
        for dim, n in zip(y.type.tensor_type.shape.dim, shape, strict=True):
            if dim.dim_param:
                dim.dim_value = n
            elif dim.dim_value != n:
                raise ValueError(f"unexpected {name} output")
        onnx.checker.check_model(model)
        onnx.save(model, models / (name + ".onnx"))
        fields = [name, digest, x.name, original.graph.output[0].name, y.name, h, w, shape, len(shape)]
        rows.append(json.dumps(fields).replace("[", "{").replace("]", "}") + ",")
    (folder / "specs.inc").write_text("\n".join(rows) + "\n")
    zig = Path(ziglang.__file__).parent / "zig"
    subprocess.run([zig, "cc", "-target", "aarch64-macos.14.0", "-O2", "-shared", "-I", include,
                    "-I", folder, "-Wl,-install_name,@rpath/" + ORT, "-Wl,-compatibility_version,1.29.0",
                    HERE / "adapter.c", "-o", folder / ORT], cwd=folder, check=True,
                   env=dict(env, ZIG_GLOBAL_CACHE_DIR=str(folder / "zig-global"),
                            ZIG_LOCAL_CACHE_DIR=str(folder / "zig-local")))
