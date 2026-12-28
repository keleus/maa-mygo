"""Compare recognition on synthetic boards using only a private fake ADB."""
import json
import subprocess
from test_support import completion_adb, isolated_test

cache = json.loads(subprocess.check_output(
    ["go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE"]))
with isolated_test() as (folder, env):
    _, commands = completion_adb(folder)
    env.update(cache, MAA_MAC_CORE_TEST="recruit")
    subprocess.run(["go", "test", "-tags=mygo_nowebview,maacore_integration",
                    "-count=1", "-run", "^TestRecruitTiming$", "-v",
                    "./internal/vision"], env=env, check=True)
    if "input " in commands.read_text():
        raise SystemExit("Unexpected input command")
