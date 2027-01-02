#!/usr/bin/env bash
# Report optional tap readiness without printing credential values.
set -euo pipefail
: "${GITHUB_OUTPUT:?}" "${GITHUB_STEP_SUMMARY:?}"
[[ "${TAP_ONLY:?}" == true || "$TAP_ONLY" == false ]]
if [[ -n "${GH_TOKEN:-}" ]]; then
    echo 'configured=true' >> "$GITHUB_OUTPUT"
    exit 0
fi
echo 'configured=false' >> "$GITHUB_OUTPUT"
if [[ "$TAP_ONLY" == true ]]; then
    echo 'Homebrew recovery requires TAP_GITHUB_TOKEN; credential is required.' >> "$GITHUB_STEP_SUMMARY"
    echo 'TAP_GITHUB_TOKEN is required for explicit tap recovery' >&2
    exit 1
fi
echo 'Homebrew update deferred: TAP_GITHUB_TOKEN is not configured. GitHub release is published; run tap-only recovery after configuring it.' >> "$GITHUB_STEP_SUMMARY"
echo '::notice::Homebrew update deferred; GitHub release remains published.'
