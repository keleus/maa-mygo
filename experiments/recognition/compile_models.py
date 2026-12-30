"""Offline Apple Silicon model build. No runtime or user settings are modified.

The Core ML EP is a converter here. Never package the Python runtime, its ORT
library or its profiling output into MaaCore. Keep the original ONNX resources
for unsupported inputs or an unavailable compiled model.
"""
from collections import Counter
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import tempfile

import numpy as np
import onnx
import onnxruntime as ort
from onnxruntime.transformers.float16 import convert_float_to_float16
from onnxruntime.transformers.onnx_model import OnnxModel

# Stop on upstream model changes. The input/output contracts and the two graph
# rewrites below are specific to these weights, including the Chinese dictionary.
DICTIONARY = "b5f2bfe2bdd9448429e3e82b51c789775d9b42f2403d082b00662eb77e401c5d"
MODELS = {
    "skill": ("onnx/skill_ready_cls", (64, 64),
              "ebe43c5ae81732e35752c4264b0cff18d85706ee2fdf92e09865cf48777dfd4e"),
    "direction": ("onnx/deploy_direction_cls", (96, 96),
                  "704fb19d4546b71864075e7824de20a55080aae2d80b055fd8d719f2b3b1aa89"),
    "bars": ("onnx/operators_det", (640, 640),
             "763fbb47c944c29b5b45676c73a682177a533b980eda84be6f6350d3cf8c22b1"),
    "det": ("PaddleOCR/det/inference", (544, 960),
            "decf4b48bc8c456ef33545f5aef53e9329ab2d137b7a1f2c81a38fc30ec2f317"),
    "rec": ("PaddleOCR/rec/inference", (48, 320),
            "f9439bc49866e39c5403dd73f6807cf1d19800a0c25ef014b4786d39c6bc34e2"),
}


def specialize(source, name, fp32):
    model = onnx.load(source)
    graph = model.graph
    if name == "direction":
        # Preserve FP32 weights and BN. MLProgram + FP16 caused unacceptable
        # drift here. The native bridge restores the final LogSoftmax.
        last = graph.node.pop()
        if last.op_type != "LogSoftmax" or last.output[0] != graph.output[0].name:
            raise ValueError("unexpected direction classifier")
        graph.output[0].name = last.input[0]
    elif not fp32:
        if name == "skill":
            # The pinned Flatten(axis=1) splits the EP graph. For batch one,
            # Reshape([1,-1]) is exactly the same operation.
            flatten, = (node for node in graph.node if node.op_type == "Flatten")
            graph.initializer.append(onnx.numpy_helper.from_array(np.array([1, -1], np.int64), "flat_shape"))
            flatten.CopyFrom(onnx.helper.make_node("Reshape", [flatten.input[0], "flat_shape"], flatten.output))
        model = convert_float_to_float16(model, keep_io_types=True)
        OnnxModel(model).topological_sort()
    onnx.checker.check_model(model)
    return model


def compile_one(resource, target, name, fp32=False, legacy_skill=False):
    relative, (height, width), digest = MODELS[name]
    source = resource / (relative + ".onnx")
    if hashlib.sha256(source.read_bytes()).hexdigest() != digest:
        raise ValueError(f"unverified source model {source}")
    shape = (1, 3, height, width)
    options = ort.SessionOptions()
    options.intra_op_num_threads = 3
    options.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_BASIC
    if legacy_skill and (name != "skill" or fp32):
        raise ValueError("only the skill classifier supports the alternate graph")
    model = specialize(source, name, fp32 or legacy_skill)
    for dim, size in zip(model.graph.input[0].type.tensor_type.shape.dim, shape, strict=True):
        if dim.dim_param:
            options.add_free_dimension_override_by_name(dim.dim_param, size)
        elif dim.dim_value != size:
            raise ValueError(f"unexpected input dimensions for {name}")

    with tempfile.TemporaryDirectory(dir=target) as tmp:
        work = Path(tmp)
        path = work / "model.onnx"
        onnx.save(model, path)
        options.enable_profiling = True
        options.profile_file_prefix = str(work / "trace")
        ep = {"ModelFormat": "NeuralNetwork" if name == "direction" or legacy_skill else "MLProgram",
              "MLComputeUnits": "CPUAndGPU" if fp32 else "CPUAndNeuralEngine", "RequireStaticInputShapes": "1",
              "ProfileComputePlan": "1", "ModelCacheDirectory": str(work / "cache")}
        # Core ML prints the preferred device for each MLProgram op to stderr.
        # This is a placement plan, not a hardware utilization counter.
        with (work / "plan").open("w+") as log:
            saved = os.dup(2)
            try:
                os.dup2(log.fileno(), 2)
                session = ort.InferenceSession(str(path), sess_options=options,
                                               providers=[("CoreMLExecutionProvider", ep)])
                session.disable_fallback()
                data = np.random.default_rng(42).random(shape, dtype=np.float32)
                result, = session.run(None, {session.get_inputs()[0].name: data})
                profile = json.loads(Path(session.end_profiling()).read_text())
                del session
            finally:
                os.dup2(saved, 2)
                os.close(saved)
            log.seek(0)
            trace = log.read()
        nodes = [e["args"].get("provider") for e in profile if e["cat"] == "Node"]
        if nodes != ["CoreMLExecutionProvider"] or not np.isfinite(result).all():
            raise RuntimeError(f"{name} requires one complete Core ML graph, got {nodes}\n{trace[-600:]}")
        plans = Counter(re.findall(r"Device Usage: <ML(\w+)ComputeDevice:", trace))
        compiled, = (work / "cache").rglob("compiled_model.mlmodelc")
        label = name + ("32" if fp32 else "NN" if legacy_skill else "")
        shutil.copytree(compiled, target / (label + ".mlmodelc"))
        print(f"{label} {shape} -> {result.shape}  {ep['ModelFormat']}  "
              f"preferred devices {dict(plans) or 'not reported'}", flush=True)


if __name__ == "__main__":
    home = Path(os.environ["MAA_MAC_HOME"]).resolve()
    if os.environ.get("MAA_MAC_TEST") != "1" or not (home / ".maamac-test").is_file():
        raise SystemExit("use scripts/bench-recognition.py in an isolated test")
    active = json.loads((home / "installation.json").read_text())["active"]
    resource = home / "runtime" / active["core"] / "resource"
    if hashlib.sha256((resource / "PaddleOCR/rec/keys.txt").read_bytes()).hexdigest() != DICTIONARY:
        raise SystemExit("unverified OCR dictionary")
    target = home / "apple"
    target.mkdir()
    for key in MODELS:
        if key in ("det", "rec"):
            compile_one(resource, target, key, fp32=True)
            if not os.environ.get("MYGO_BENCH_FP16"):
                continue
        compile_one(resource, target, key)
    if os.environ.get("MYGO_BENCH_MAC_ONLY") == "1":
        # Measure the original, unmodified weights via the NeuralNetwork
        # format for short jobs where MLProgram specialization is expensive.
        compile_one(resource, target, "skill", legacy_skill=True)
