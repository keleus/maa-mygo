#!/bin/bash
# Build and verify locally. Publishing requires explicit release notes.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $# -eq 0 || ( $# -eq 2 && $1 == --publish && -s $2 ) ]] || {
    echo "Usage: $0 [--publish /path/to/notes.md]" >&2
    exit 2
}
test "$(uname -sm)" = "Darwin arm64"
if ! command -v cargo >/dev/null; then source "$HOME/.cargo/env"; fi
export MACOSX_DEPLOYMENT_TARGET=14.0
repo=keleus/maa-mac
version=$(sed -n 's/^version = "\([^"]*\)".*/\1/p' Cargo.toml | head -1)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
tag="v$version"
file="MaaMac-$tag-macos-aarch64.dmg"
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
fi
test "$("${DMGBUILD:-dmgbuild}" --version)" = "dmgbuild 2.0.0"
scripts/package.sh --prepare
test "$(lipo -archs dist/MaaMac.app/Contents/MacOS/maa-mac)" = arm64
scripts/sign-release.sh --local
scripts/dmg.sh
(cd dist && shasum -a 256 -c "$file.sha256")
python3 -B scripts/test-update.py
check_source
if [[ $# == 0 ]]; then exit 0; fi
digest="sha256:$(shasum -a 256 "dist/$file" | cut -d' ' -f1)"
git tag -a "$tag" "$commit" -m "MaaMac $tag"
git push origin "refs/tags/$tag"
gh release create "$tag" "dist/$file" --repo "$repo" --verify-tag --draft \
    --title "MaaMac $tag" --notes-file "$2"
id=$(gh release view "$tag" --repo "$repo" --json databaseId --jq .databaseId)
test "$(gh api "repos/$repo/releases/$id" --jq '.assets | if length == 1 then .[0].digest else "" end')" = "$digest"
gh release edit "$tag" --repo "$repo" --draft=false --latest
