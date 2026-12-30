"""Exercise the tag and draft checks offline. No remote or real gh credentials."""
import hashlib
from pathlib import Path
import shutil
import subprocess

from test_support import isolated_test

source = Path(__file__).resolve().parents[1]
with isolated_test(runtime=False) as (root, env):
    scripts = root / "scripts"
    scripts.mkdir()
    shutil.copy(source / "scripts/release-ci.sh", scripts)
    (scripts / "release-cert.sha256").write_text("abc\n")
    (root / "mygo.json").write_text('{"version":"1.2.4"}')
    client = root / "internal/client"
    client.mkdir(parents=True)
    (client / "install.go").write_text('const releaseCertificate = "abc"\n')
    (client / "release.go").write_text('Version = "1.2.4"\n')
    image = root / "dist/MaaMyGO-v1.2.4-macos-aarch64.dmg"
    image.parent.mkdir()
    image.write_bytes(b"fixture")
    digest = hashlib.sha256(image.read_bytes()).hexdigest()
    image.with_suffix(".dmg.sha256").write_text(f"{digest}  {image.name}\n")

    gh = scripts / "gh"
    gh.write_text(r'''#!/bin/bash
set -eu
case "$1 $2" in
    'api repos/keleus/maa-mygo/commits/v1.2.4') echo "${REMOTE:-$(git rev-parse HEAD)}" ;;
    'api repos/keleus/maa-mygo/releases/latest') echo "${LATEST:-v1.2.3}" ;;
    'release create') [[ "$*" == *" --verify-tag --draft "* ]]; cp "${!#}" draft ;;
    'release view') test -s draft; echo 42 ;;
    'api repos/keleus/maa-mygo/releases/42')
        printf '{"draft":true,"tag_name":"v1.2.4","assets":[{"state":"uploaded","name":"MaaMyGO-v1.2.4-macos-aarch64.dmg","digest":"sha256:%s"}]}\n' "${UPLOAD:-$SIGNED_DIGEST}" ;;
    'release edit') [[ "$*" == *" --draft=false --latest" ]]; touch published ;;
    *) exit 2 ;;
esac
''')
    gh.chmod(0o700)
    env = dict(PATH=f"{scripts}:{env['PATH']}", HOME=env["HOME"], MAA_MAC_HOME=str(root),
               GITHUB_EVENT_NAME="push", GITHUB_REPOSITORY="keleus/maa-mygo",
               GITHUB_REF="refs/tags/v1.2.4", SIGNED_DIGEST=digest, GIT_CONFIG_NOSYSTEM="1")

    def git(*args):
        subprocess.run(["git", *args], cwd=root, env=env, check=True)

    git("init", "-q", "-b", "main")
    git("config", "user.name", "Test")
    git("config", "user.email", "test@example.invalid")
    git("commit", "-qm", "previous", "--allow-empty")
    git("tag", "v1.2.3")
    git("commit", "-qm", "fixture change", "--allow-empty")
    git("update-ref", "refs/remotes/origin/main", "HEAD")
    git("tag", "-a", "v1.2.4", "-m", "release notes")

    def run(action="publish", *, ok=False, **overrides):
        (root / "published").unlink(missing_ok=True)
        (root / "draft").unlink(missing_ok=True)
        result = subprocess.run([scripts / "release-ci.sh", action], env={**env, **overrides},
                                cwd=root, capture_output=True, text=True)
        assert (result.returncode == 0) == ok, (overrides, result.stdout, result.stderr)
        assert (root / "published").exists() == (ok and action == "publish")

    manual = dict(GITHUB_EVENT_NAME="workflow_dispatch", GITHUB_REF="refs/heads/main")
    run("check", ok=True, **manual)
    run(**manual)
    run(GITHUB_REF="refs/tags/v1.2.4-beta")
    run(GITHUB_REF="refs/tags/v1.2.5")
    run(GITHUB_REPOSITORY="other/fork")
    run(REMOTE="different-commit")
    run(LATEST="v1.2.4")
    run(LATEST="v1.2.10")
    run(SIGNED_DIGEST="tampered")
    run(UPLOAD="wrong")
    assert (root / "draft").exists()
    run(ok=True)
    assert (root / "draft").read_text().startswith("release notes")
    git("tag", "-f", "v1.2.4")
    run(ok=True)
    assert (root / "draft").read_text().startswith("- fixture change")
    git("update-ref", "refs/remotes/origin/main", "HEAD~")
    run()
    print("Release tag, notes, digest and draft checks passed")
