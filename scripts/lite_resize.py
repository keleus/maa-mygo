"""Use MaaCore's OpenCV in a child process, separate from the Python cv2 wheel."""
import ctypes as c
import os
from pathlib import Path
import subprocess
import sys

import numpy as np


# (source height, source width, output side, OpenCV interpolation)
SHAPES = {"skill": (64, 64, 72, 2), "bars": (720, 1280, 640, 3)}


def resize_batch(resource, env, kind, images):
    height, width, side, _ = SHAPES[kind]
    if not images or any(im is None or im.shape != (height, width, 3) or im.dtype != np.uint8 for im in images):
        raise ValueError(f"invalid {kind} input dimensions or type")
    home = Path(env["MAA_MAC_HOME"])
    result = subprocess.run(
        [sys.executable, "-B", Path(__file__).resolve(), resource.parent, kind],
        cwd=home, env=env, timeout=60, check=True,
        input=b"".join(im.tobytes() for im in images), stdout=subprocess.PIPE)
    resized = np.frombuffer(result.stdout, np.uint8).reshape(len(images), side, side, 3)
    return resized[:, 4:68, 4:68] if kind == "skill" else resized


def worker(runtime, kind):
    home = Path(os.environ["MAA_MAC_HOME"])
    if (os.environ.get("MAA_MAC_TEST") != "1" or not (home / ".maamac-test").is_file()
            or runtime.resolve().parent != home / "runtime" or Path.cwd() != home):
        raise RuntimeError("requires a private MaaCore runtime")
    library, = runtime.glob("libopencv_world*.dylib")
    opencv = c.CDLL(str(library))

    def method(name, result, *args):
        fn = getattr(opencv, name)
        fn.restype = result
        fn.argtypes = args
        return fn

    ptr, num = c.c_void_p, c.c_int
    create = method("cvCreateMatHeader", ptr, num, num, num)
    bind = method("cvSetData", None, ptr, ptr, num)
    resize = method("cvResize", None, ptr, ptr, num)
    release = method("cvReleaseMat", None, c.POINTER(ptr))

    height, width, side, interpolation = SHAPES[kind]
    frames = np.frombuffer(sys.stdin.buffer.read(), np.uint8).reshape(-1, height, width, 3)
    output = np.empty((side, side, 3), dtype=np.uint8)
    # CV_8UC3 = 16. The headers borrow the NumPy buffers during each call.
    src, dst = ptr(create(height, width, 16)), ptr(create(side, side, 16))
    try:
        bind(dst, output.ctypes.data, output.strides[0])
        for frame in frames:
            bind(src, frame.ctypes.data, frame.strides[0])
            resize(src, dst, interpolation)
            sys.stdout.buffer.write(output)
    finally:
        release(c.byref(src))
        release(c.byref(dst))


if __name__ == "__main__":
    worker(Path(sys.argv[1]), sys.argv[2])
