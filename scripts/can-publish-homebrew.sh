#!/usr/bin/env bash
# Print whether a stable release is at least as new as the comparison tag.
set -euo pipefail

candidate="${1:?usage: can-publish-homebrew.sh CANDIDATE CURRENT}"
current="${2:?usage: can-publish-homebrew.sh CANDIDATE CURRENT}"
for tag in "$candidate" "$current"; do
    if [[ ! "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
        echo "Expected stable vMAJOR.MINOR.PATCH tags" >&2
        exit 1
    fi
done

newest=$(printf '%s\n' "$candidate" "$current" | sort -V | tail -n 1)
if [[ "$candidate" == "$newest" ]]; then
    echo true
else
    echo false
fi
