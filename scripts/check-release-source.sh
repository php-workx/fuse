#!/usr/bin/env bash
# Fresh publication requires current main; read-only tap recovery may use an older main commit.
set -euo pipefail
: "${SOURCE_SHA:?}" "${GITHUB_SHA:?}" "${GITHUB_REF:?}"
[[ "$SOURCE_SHA" =~ ^[0-9a-f]{40}$ && "$GITHUB_REF" == refs/heads/main ]]
[[ "$(git rev-parse HEAD)" == "$GITHUB_SHA" ]]
case "${1:-exact}" in
    exact) [[ "$SOURCE_SHA" == "$GITHUB_SHA" ]] ;;
    historical) git merge-base --is-ancestor "$SOURCE_SHA" "$GITHUB_SHA" ;;
    *) exit 1 ;;
esac
# The source being promoted determines whether packaged browser checks are mandatory.
if git cat-file -e "$SOURCE_SHA:web/.node-version" 2>/dev/null; then
    echo web
else
    echo cli
fi
