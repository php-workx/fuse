#!/usr/bin/env bash
# Verify the original prepared bytes and exact successful workflow evidence.
set -euo pipefail
: "${RELEASE_TAG:?}" "${SOURCE_SHA:?}" "${MANIFEST_SHA:?}" "${PREPARED_RUN_ID:?}" "${GITHUB_REPOSITORY:?}"
kind=$(bash scripts/check-release-source.sh "${1:-exact}")
web_args=()
if [[ "$kind" == web ]]; then
    web_args+=(--web)
fi
[[ "$RELEASE_TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]
[[ "$MANIFEST_SHA" =~ ^[0-9a-f]{64}$ ]]
attempt=$(python3 scripts/release_gate.py preparation "$GITHUB_REPOSITORY" "$SOURCE_SHA" "$PREPARED_RUN_ID" "${web_args[@]}")
gh run download "$PREPARED_RUN_ID" --repo "$GITHUB_REPOSITORY" \
  --name "fuse-release-$attempt" --dir candidate
jq -e --arg tag "$RELEASE_TAG" --arg sha "$SOURCE_SHA" --arg manifest "$MANIFEST_SHA" \
  --arg run "$PREPARED_RUN_ID" --arg attempt "$attempt" \
  '.tag==$tag and .source_sha==$sha and .manifest_sha==$manifest and .run_id==$run and .attempt==$attempt' \
  candidate/evidence.json
ci_run=$(jq -er .ci_run_id candidate/evidence.json)
python3 scripts/release_gate.py ci "$GITHUB_REPOSITORY" "$SOURCE_SHA" "$ci_run" "${web_args[@]}"
python3 scripts/release_assets.py verify candidate/assets "$RELEASE_TAG" "$MANIFEST_SHA"
