#!/usr/bin/env bash
# Called only by the gated promotion job. Never build or overwrite release assets.
set -euo pipefail

: "${RELEASE_TAG:?}" "${SOURCE_SHA:?}" "${MANIFEST_SHA:?}" "${GITHUB_REPOSITORY:?}"
[[ "$SOURCE_SHA" =~ ^[0-9a-f]{40}$ ]]
[[ "$GITHUB_REPOSITORY" =~ ^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$ ]]
python3 scripts/release_assets.py verify candidate/assets "$RELEASE_TAG" "$MANIFEST_SHA"
latest=$(gh release view --repo "$GITHUB_REPOSITORY" --json tagName --jq .tagName)
[[ "$(bash scripts/can-publish-homebrew.sh "$RELEASE_TAG" "$latest")" == true ]]

# Create the exact tag only after hosted and native gates pass.
# Never overwrite a tag; recovery must preserve these bytes.
gh api --method POST "repos/$GITHUB_REPOSITORY/git/refs" \
    -f ref="refs/tags/$RELEASE_TAG" -f sha="$SOURCE_SHA" --jq '.object.sha' | grep -Fx "$SOURCE_SHA"
gh release create "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --verify-tag \
    --draft --title "$RELEASE_TAG" --generate-notes candidate/assets/*
gh release download "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --pattern '*' --dir draft-assets
python3 scripts/release_assets.py verify draft-assets "$RELEASE_TAG" "$MANIFEST_SHA"
gh api "repos/$GITHUB_REPOSITORY/git/ref/tags/$RELEASE_TAG" --jq '.object.sha' | grep -Fx "$SOURCE_SHA"
latest=$(gh release view --repo "$GITHUB_REPOSITORY" --json tagName --jq .tagName)
[[ "$(bash scripts/can-publish-homebrew.sh "$RELEASE_TAG" "$latest")" == true ]]
gh release edit "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --draft=false --latest
gh release download "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --pattern '*' --dir published-assets
python3 scripts/release_assets.py verify published-assets "$RELEASE_TAG" "$MANIFEST_SHA"
gh api "repos/$GITHUB_REPOSITORY/git/ref/tags/$RELEASE_TAG" --jq '.object.sha' | grep -Fx "$SOURCE_SHA"
