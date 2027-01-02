#!/usr/bin/env bash
# Read-only verification before generating or recovering a tap update.
set -euo pipefail
: "${RELEASE_TAG:?}" "${SOURCE_SHA:?}" "${MANIFEST_SHA:?}" "${GITHUB_REPOSITORY:?}"
: "${1:?published asset directory required}"
[[ "$SOURCE_SHA" =~ ^[0-9a-f]{40}$ && "$MANIFEST_SHA" =~ ^[0-9a-f]{64}$ ]]
[[ "$RELEASE_TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]
[[ "$GITHUB_REPOSITORY" =~ ^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$ ]]
[[ "$(gh release view "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --json isDraft,isPrerelease --jq '(.isDraft or .isPrerelease) | not')" == true ]]
[[ "$(gh release view --repo "$GITHUB_REPOSITORY" --json tagName --jq .tagName)" == "$RELEASE_TAG" ]]
gh api "repos/$GITHUB_REPOSITORY/git/ref/tags/$RELEASE_TAG" --jq '.object.sha' | grep -Fx "$SOURCE_SHA"
gh release download "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --pattern '*' --dir "$1"
python3 scripts/release_assets.py verify "$1" "$RELEASE_TAG" "$MANIFEST_SHA"
gh api "repos/$GITHUB_REPOSITORY/git/ref/tags/$RELEASE_TAG" --jq '.object.sha' | grep -Fx "$SOURCE_SHA"
[[ "$(gh release view --repo "$GITHUB_REPOSITORY" --json tagName --jq .tagName)" == "$RELEASE_TAG" ]]
