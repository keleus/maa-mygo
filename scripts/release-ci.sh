#!/bin/bash
# Only a new, stable tag can publish. Manual runs exercise the signing path only.
set -euo pipefail
cd "$(dirname "$0")/.."
repo=keleus/maa-mygo
test "$GITHUB_REPOSITORY" = "$repo"
version=$(jq -er '.version' mygo.json)
number='(0|[1-9][0-9]*)'
[[ $version =~ ^$number\.$number\.$number$ ]] || { echo 'Invalid stable version' >&2; exit 1; }
test "$(awk '$1 == "Version" && $2 == "=" {print $3}' internal/client/release.go)" = "\"$version\""
test "$(awk '$1 == "const" && $2 == "releaseCertificate" {print $4}' internal/client/install.go)" = "\"$(cat scripts/release-cert.sha256)\""
tag="v$version"
commit=$(git rev-parse HEAD)
git merge-base --is-ancestor "$commit" refs/remotes/origin/main || {
    echo 'Release commit must be on main' >&2; exit 1;
}
if [[ $GITHUB_EVENT_NAME == workflow_dispatch && $GITHUB_REF == refs/heads/main && $1 == check ]]; then
    echo "Signing rehearsal for $tag at $commit"
    exit 0
fi
[[ $GITHUB_EVENT_NAME == push && $GITHUB_REF == "refs/tags/$tag" ]] || {
    echo "Expected a push of refs/tags/$tag" >&2; exit 1;
}
test "$(git rev-parse "refs/tags/$tag^{commit}")" = "$commit"
test "$(gh api "repos/$repo/commits/$tag" --jq .sha)" = "$commit"
latest=$(gh api "repos/$repo/releases/latest" --jq .tag_name)
[[ $latest =~ ^v$number\.$number\.$number$ && $latest != "$tag" && $(printf '%s\n' "$tag" "$latest" | sort -V | tail -1) == "$tag" ]] || {
    echo "Refusing to replace $latest with $tag" >&2; exit 1;
}
if [[ $1 == check ]]; then exit 0; fi
test "$1" = publish
file="MaaMyGO-$tag-macos-aarch64.dmg"
digest=$(sha256sum "dist/$file" | cut -d' ' -f1)
test "$digest" = "$SIGNED_DIGEST"
test "$(cat "dist/$file.sha256")" = "$digest  $file"

notes=$(mktemp)
trap 'rm -f "$notes"' EXIT
git for-each-ref --format='%(contents)' "refs/tags/$tag" > "$notes"
if [[ $(git cat-file -t "refs/tags/$tag") != tag || $(cat "$notes") == "MaaMyGO $tag" ]]; then
    git log --no-merges --format='- %s' "$latest..$tag" > "$notes"
fi
cat >> "$notes" <<NOTES

## 安装与验证

适用于 macOS 14 及以上版本的 Apple Silicon Mac。可在「更新中心」升级。应用使用项目发行证书签名，未经 Apple 公证。

[操作指南](https://github.com/$repo/blob/$tag/docs/guide.md) · [更新与回退](https://github.com/$repo/blob/$tag/docs/client-update.md)

### DMG SHA-256

\`\`\`text
$digest  $file
\`\`\`
NOTES

# Never overwrite an existing release. An interrupted upload stays a draft.
gh release create "$tag" "dist/$file" --repo "$repo" --verify-tag --draft \
    --title "MaaMyGO $tag" --notes-file "$notes"
id=$(gh release view "$tag" --repo "$repo" --json databaseId --jq .databaseId)
gh api "repos/$repo/releases/$id" | jq -e --arg tag "$tag" --arg name "$file" --arg hash "sha256:$digest" \
    '.draft and .tag_name == $tag and (.assets | length == 1) and
    (.assets[0] | .name == $name and .state == "uploaded" and .digest == $hash)' >/dev/null
test "$(gh api "repos/$repo/commits/$tag" --jq .sha)" = "$commit"
test "$(gh api "repos/$repo/releases/latest" --jq .tag_name)" = "$latest"
gh release edit "$tag" --repo "$repo" --draft=false --latest
