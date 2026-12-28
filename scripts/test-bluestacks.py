"""Exercise the real MaaCore and launch flow using a private background app and fake ADB."""
import json
import os
from pathlib import Path
import plistlib
import shlex
import subprocess
import time
import uuid

from test_support import frame, isolated_test

repo = Path(__file__).resolve().parents[1]
binary = Path(os.getenv("MAA_MAC_BIN", repo / "target/debug/maa-mac")).resolve(strict=True)
game = "com.hypergryph.arknights"


def fixture(folder, env, case):
    instances = Path(env["HOME"]) / "Library/Application Support/BlueStacks_polar/instances"
    instances.mkdir(parents=True)
    (instances / "Baklava64_u1.conf").write_text(
        'bst.instance.Baklava64_u1.status.adb_port="6610"\n'
        'bst.instance.Baklava64_u1.enable_adb_access="1"\n')
    app = folder / "BlueStacks Desktop.app"
    contents = app / "Contents"
    (contents / "MacOS").mkdir(parents=True)
    (contents / "Info.plist").write_bytes(plistlib.dumps({
        "CFBundleIdentifier": "local.maamac.fixture.x" + uuid.uuid4().hex,
        "CFBundleName": "MaaMac Background Fixture", "CFBundlePackageType": "APPL",
        "CFBundleExecutable": "launch", "CFBundleVersion": "1",
        "LSBackgroundOnly": True, "LSUIElement": True,
    }))
    launcher = contents / "MacOS/launch"
    launcher.write_text("#!/bin/bash\nset -eu\ncd " + shlex.quote(str(folder)) +
                        '\ntest -f .maamac-test\nprintf "%s\\n" "$@" >> calls\ntouch running\n')
    launcher.chmod(0o700)
    adb = folder / "adb"
    env["FIXTURE_CASE"] = case
    adb.write_text(r"""#!/bin/bash
set -eu
cd "$MAA_MAC_HOME"
test -f .maamac-test
echo "$*" >> events
case "$*" in
    devices)
        echo 'List of devices attached'
        if [[ $FIXTURE_CASE == unauthorized ]]; then
            printf '127.0.0.1:6610\tunauthorized\n'
        elif [[ -f attached ]]; then
            printf '127.0.0.1:6610\tdevice\n'
        fi
        exit 0;;
    'connect 127.0.0.1:6610')
        if [[ -f running ]]; then touch attached; echo "connected to 127.0.0.1:6610"
        else echo 'Connection refused'; fi
        exit 0;;
esac
[[ $1 == -s && $2 == 127.0.0.1:6610 ]] || exit 2
shift 2
pkg=com.hypergryph.arknights
activity=$pkg/com.u8.sdk.U8UnityContext
case "$*" in
    'shell getprop sys.boot_completed')
        if [[ $FIXTURE_CASE == cancel ]]; then touch stalled; exec /bin/sleep 30; fi
        if [[ -f booted ]]; then echo 1; else touch booted; echo 0; fi;;
    'shell pm path android'|'shell pm path com.bluestacks.polaris'|"shell pm path $pkg")
        echo 'package:/apk';;
    'shell dumpsys window '*)
        if [[ -f focused ]]; then echo "mCurrentFocus=Window{abc u0 $activity}"
        else echo 'mCurrentFocus=Window{abc u0 com.android.launcher/foo}'; fi;;
    'shell cmd package resolve-activity '*"-p $pkg") echo "$activity";;
    'shell am start '*"-n $activity") touch focused; echo 'Starting ...';;
    "shell dumpsys activity activities $pkg "*)
        mode=freeform
        if [[ -f fullscreen ]]; then mode=fullscreen
        else echo 'Embedded{Caption of Task=7}, frame=[Rect(269, 113 - 1651, 161)]'; fi
        echo "* Task{abc #7 type=standard A=10118:$pkg U=0 visible=true mode=$mode sz=1}"
        if [[ -f menu ]]; then echo 'Additional view container of Task=7, frame=[Rect(1479, 161 - 1680, 473)]'; fi
        if [[ -f changed ]]; then activity=com.android.launcher/foo; fi
        echo "mCurrentFocus=Window{abc u0 $activity}"
        echo "mFocusedApp=ActivityRecord{def u0 $activity t7}";;
    'shell input tap 1579 137') touch menu;;
    'shell uiautomator dump --windows /dev/stdout '*)
        test -f menu
        if [[ $FIXTURE_CASE == switched ]]; then touch changed; fi
        echo '<node index="0" resource-id="com.android.systemui:id/window_state_fullscreen_row" package="com.android.systemui" enabled="true" clickable="true" bounds="[1491,173][1668,245]"/';;
    'shell input tap 1579 209') test -f menu; rm menu; touch fullscreen;;
    'shell echo '*) echo 11111111;;
    *'getprop ro.build.version.release'*) echo 16;;
    *'wm size'*) printf '1280\n720\n';;
    *'screencap -p'*) cat fixture.png;;
    *) exit 1;;
esac
""")
    adb.chmod(0o700)
    (folder / "fixture.png").write_bytes(frame())
    profile = {"id": str(uuid.uuid4()), "name": "test", "timers": [], "tasks": [],
               "device": {"touch": "adb", "client": "Official", "address": "127.0.0.1:6610",
                          "adb": str(adb), "launch": str(app), "wait_seconds": 600,
                          "launch_hidden": case in ("cold", "fallback"),
                          "bluestacks_fullscreen": case != "off"}}
    if case != "cold":
        (folder / "running").touch()
    if case != "fallback":
        (folder / "focused").touch()
    if case == "fallback":
        (folder / "fullscreen").touch()
    return profile


def cancel_during_boot(profile, folder, env):
    runtime = json.loads((folder / "installation.json").read_text())["active"]
    request = {"mode": "LaunchGame", "profile": profile, "runtime": runtime}
    proc = subprocess.Popen([binary, "--worker"], cwd=folder, env=env, text=True,
                            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    try:
        proc.stdin.write(json.dumps(request) + "\n")
        proc.stdin.flush()
        deadline = time.monotonic() + 30
        while not (folder / "stalled").exists():
            assert proc.poll() is None and time.monotonic() < deadline
            time.sleep(0.05)
        out, err = proc.communicate("stop\n", timeout=4)
        assert proc.returncode != 0 and "已停止" in err, (out, err)
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait()


def check(case):
    with isolated_test() as (folder, env):
        profile = fixture(folder, env, case)
        if case in ("verify", "connect", "off"):
            profile["tasks"] = [{"kind": "StartUp", "enabled": True,
                                 "params": {"start_game_enabled": True}}]
        settings = folder / "settings.json"
        original = json.dumps({"profiles": [profile], "auto_resource": False, "auto_core": False})
        settings.write_text(original)
        if case == "cancel":
            cancel_during_boot(profile, folder, env)
        else:
            mode = {"verify": "--verify", "connect": "--connect"}.get(case, "--launch-game")
            result = subprocess.run([binary, mode, "test"], cwd=folder, env=env, text=True,
                                    capture_output=True, timeout=45)
            error = {"switched": "无法确认前台方舟窗口", "unauthorized": "尚未授权"}.get(case)
            if error:
                assert result.returncode != 0 and error in result.stderr, result
            else:
                assert result.returncode == 0, result
                if mode == "--launch-game":
                    assert "未执行任务队列" in result.stdout and "已加入" not in result.stdout
        assert settings.read_text() == original
        events = (folder / "events").read_text() if (folder / "events").exists() else ""
        assert ("am start" in events) == (case == "fallback"), events
        assert ("resolve-activity" in events) == (case == "fallback"), events
        assert events.count("input tap") == {"cold": 2, "switched": 1}.get(case, 0), events
        if case == "cold":
            assert (folder / "fullscreen").exists()
            assert (folder / "calls").read_text().splitlines() == [
                "--player", "--guest", "--present=embed", "--chrome=mac",
                "--vm=Baklava64_u1", "--launch-package=" + game]
            assert events.count("getprop sys.boot_completed") >= 2
        else:
            assert not (folder / "calls").exists()
        if case == "verify":
            assert not events
        if case in ("connect", "off"):
            assert "dumpsys activity activities" not in events
        if case in ("connect", "cancel", "unauthorized"):
            assert "pm path " + game not in events
    assert not folder.exists()
    print("BlueStacks fixture passed ·", case, flush=True)


for scenario in ("cold", "fallback", "switched", "off", "cancel", "unauthorized", "connect", "verify"):
    check(scenario)
