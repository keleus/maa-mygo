#!/bin/bash
# Build and verify locally, or pass annotated release notes to the Ubuntu workflow.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $# -eq 0 || ( $# -eq 2 && $1 == --publish && -s $2 ) ]] || {
    echo "Usage: $0 [--publish /path/to/notes.md]" >&2
    exit 2
}
test "$(uname -sm)" = "Darwin arm64"
export MACOSX_DEPLOYMENT_TARGET=14.0
repo=keleus/maa-mygo
version=$(python3 -B -c 'import json; print(json.load(open("mygo.json"))["version"])')
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
tag="v$version"
file="MaaMyGO-$tag-macos-aarch64.dmg"
commit=$(git rev-parse HEAD)
check_source() {
    test -z "$(git status --porcelain)" || { echo 'Use a clean release worktree.' >&2; exit 1; }
    test "$(git rev-parse HEAD)" = "$commit"
}
check_source
if [[ $# == 2 ]]; then
    test "$(gh repo view --json nameWithOwner --jq .nameWithOwner)" = "$repo"
    test "$(gh api "repos/$repo/commits/main" --jq .sha)" = "$commit"
    remote_tag=$(git ls-remote origin "refs/tags/$tag")
    test -z "$remote_tag" || { echo "Remote tag $tag already exists." >&2; exit 1; }
    if git show-ref --verify --quiet "refs/tags/$tag"; then
        echo "Local tag $tag already exists." >&2
        exit 1
    fi
    # One publisher only. CI validates the version before signing.
    test "$(awk '$1 == "Version" && $2 == "=" {print $3}' internal/client/release.go)" = "\"$version\""
    git tag -a "$tag" "$commit" --cleanup=verbatim -F "$2"
    git push origin "refs/tags/$tag"
    echo "Pushed $tag. Follow the release at https://github.com/$repo/actions/workflows/mygo.yml"
    exit 0
fi
scripts/package.sh --prepare
test "$(lipo -archs dist/MaaMyGO.app/Contents/MacOS/MaaMyGO)" = arm64
scripts/sign-release.sh --local
scripts/dmg.sh
(cd dist && shasum -a 256 -c "$file.sha256")
python3 -B scripts/test-mygo.py
check_source
