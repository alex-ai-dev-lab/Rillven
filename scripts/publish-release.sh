#!/usr/bin/env bash
set -euo pipefail

: "${GITHUB_REPOSITORY:?}"
: "${GITHUB_SHA:?}"
: "${RELEASE_TAG:?}"
: "${RELEASE_NAME:?}"
: "${PRERELEASE:?}"
: "${MAKE_LATEST:?}"
: "${RUNNER_TEMP:?}"
: "${GITHUB_STEP_SUMMARY:?}"

assets='release-assets'
verifier='scripts/verify-release-assets.mjs'
# 在任何发布查询前验证本地身份及全部附件，固定本轮清单。
local_manifest="$(node "$verifier" "$assets")"
[[ "$local_manifest" =~ ^[0-9a-f]{64}$ ]]

release_state() {
  # --slurp 返回分页数组；仅有效空页或无匹配记录才意味着不存在。
  gh api --paginate --slurp "repos/$GITHUB_REPOSITORY/releases?per_page=100" |
    jq -ers --arg tag "$RELEASE_TAG" '
      if length != 1 or (.[0] | type != "array" or length == 0 or
        any(.[]; type != "array" or any(.[]; (.tag_name | type) != "string" or .tag_name == "" or (.draft | type) != "boolean")))
      then error("无法确认发布列表") end |
      [.[0][][] | select(.tag_name == $tag)] |
      if length == 0 then "absent"
      elif length != 1 then error("发布标签不唯一")
      elif .[0].draft then "draft" else "published" end'
}

require_draft() {
  local current
  current="$(release_state)"
  [[ "$current" == 'draft' ]] || { echo '发布已不再是草稿' >&2; exit 1; }
}

git_object() {
  jq -ers '
    if length != 1 then error("无法确认 Git 对象") end |
    .[0].object |
    if (.type == "commit" or .type == "tag") and (.sha | length == 40 and test("^[a-f0-9]{40}$"))
    then .type + ":" + .sha else error("Git 引用目标无效") end'
}

state="$(release_state)"
# Git tag 是源码事实，已存在标签不得被重指向。
reference="$(gh api "repos/$GITHUB_REPOSITORY/git/matching-refs/tags/$RELEASE_TAG" |
  jq -cs --arg ref "refs/tags/$RELEASE_TAG" '
    if length != 1 or (.[0] | type != "array" or any(.[]; (.ref | type) != "string" or (.ref | startswith("refs/tags/") | not)))
    then error("无法确认标签列表") end |
    [.[0][] | select(.ref == $ref)] |
    if length > 1 then error("标签不唯一") else .[0] end')"
if [[ "$reference" == 'null' ]]; then
  [[ "$state" == 'absent' ]] || { echo '既有发布缺少源码标签' >&2; exit 1; }
  [[ "$RELEASE_TAG" == rillven-build-* || "$RELEASE_TAG" == rillven-source-* ]]
  reference="$(gh api --method POST "repos/$GITHUB_REPOSITORY/git/refs" -f ref="refs/tags/$RELEASE_TAG" -f sha="$GITHUB_SHA")"
fi
target="$(git_object <<< "$reference")"
depth=0
while [[ "$target" == tag:* ]]; do
  (( ++depth <= 16 )) || { echo '附注标签嵌套过深' >&2; exit 1; }
  target="$(gh api "repos/$GITHUB_REPOSITORY/git/tags/${target#tag:}" | git_object)"
done
test "$target" = "commit:$GITHUB_SHA"

verify_download() {
  local destination
  destination="$(mktemp -d "$RUNNER_TEMP/rillven-release-verify.XXXXXX")"
  gh release download "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --dir "$destination"
  node "$verifier" "$destination" "$@"
}

if [[ "$state" == 'published' ]]; then
  # 成功发布后的重跑只验证原产物，不覆盖历史附件。
  verify_download --published
  printf '已核验既有 Release：%s\n' "$RELEASE_TAG" >> "$GITHUB_STEP_SUMMARY"
  exit 0
fi

upload_flags=()
if [[ "$state" == 'absent' ]]; then
  flags=(--draft --latest=false --verify-tag)
  if [[ "$PRERELEASE" == 'true' ]]; then flags+=(--prerelease); fi
  gh release create "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" \
    --title "$RELEASE_NAME" --notes-file "$assets/RELEASE_NOTES.md" "${flags[@]}"
else
  # 仅续传仍然是草稿的发布；新建流程无需覆盖附件。
  upload_flags+=(--clobber)
fi

require_draft
gh release upload "$RELEASE_TAG" "$assets"/* --repo "$GITHUB_REPOSITORY" "${upload_flags[@]}"
verify_download --match "$local_manifest"
require_draft
gh release edit "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --draft=false \
  --prerelease="$PRERELEASE" --latest="$MAKE_LATEST" \
  --title "$RELEASE_NAME" --notes-file "$assets/RELEASE_NOTES.md"
printf 'Release 已发布：https://github.com/%s/releases/tag/%s\n' "$GITHUB_REPOSITORY" "$RELEASE_TAG" >> "$GITHUB_STEP_SUMMARY"
