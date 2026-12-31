#!/usr/bin/env bash
# Exercise formula generation using the actual release checksum manifest.
set -euo pipefail

manifest="${1:?usage: test-homebrew-formula.sh CHECKSUMS}"
script="$(dirname "$0")/generate-homebrew-formula.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

bash "$script" v1.2.3 "$manifest" >"$tmp/fuse.rb"
grep -Fx '  version "1.2.3"' "$tmp/fuse.rb"
grep -Fx '  license "MIT"' "$tmp/fuse.rb"
for os in darwin linux; do
    for arch in amd64 arm64; do
        name="fuse_${os}_${arch}.tar.gz"
        expected=$(awk -v name="$name" '$2 == name {print $1}' "$manifest")
        [[ -n "$expected" ]]
        # The URL and its checksum must belong to the same asset.
        actual=$(awk -v url="https://github.com/php-workx/fuse/releases/download/v1.2.3/$name" \
            'index($0,"url \"" url "\"") { getline; gsub(/"/, "", $2); print $2 }' "$tmp/fuse.rb")
        [[ "$actual" == "$expected" ]]
    done
done

expect_failure() {
    local tag="$1" bad_manifest="$2"
    if bash "$script" "$tag" "$bad_manifest" >"$tmp/invalid.rb" 2>"$tmp/error.log"; then
        echo "accepted invalid input: $tag ($bad_manifest)" >&2
        exit 1
    fi
    [[ ! -s "$tmp/invalid.rb" ]]
}

# Missing, duplicate, malformed and non-exact archive records must fail closed.
grep -v 'fuse_darwin_arm64.tar.gz$' "$manifest" >"$tmp/missing.txt"
expect_failure v1.2.3 "$tmp/missing.txt"
cp "$manifest" "$tmp/duplicate.txt"
grep 'fuse_darwin_arm64.tar.gz$' "$manifest" >>"$tmp/duplicate.txt"
expect_failure v1.2.3 "$tmp/duplicate.txt"
sed '/fuse_darwin_arm64.tar.gz$/s/^[[:xdigit:]]\{64\}/bad/' "$manifest" >"$tmp/malformed.txt"
expect_failure v1.2.3 "$tmp/malformed.txt"
sed 's/  fuse_darwin_arm64.tar.gz$/  prefix_fuse_darwin_arm64.tar.gz/' "$manifest" >"$tmp/nonexact.txt"
expect_failure v1.2.3 "$tmp/nonexact.txt"
expect_failure 'v1.2.3"' "$manifest"

# Retry decisions must not downgrade an existing formula or supersede a newer release.
compare="$(dirname "$0")/can-publish-homebrew.sh"
[[ "$(bash "$compare" v1.2.9 v1.2.10)" == false ]]
[[ "$(bash "$compare" v1.2.10 v1.2.9)" == true ]]
[[ "$(bash "$compare" v1.2.10 v1.2.10)" == true ]]
[[ "$(bash "$compare" v2.0.0 v1.99.99)" == true ]]
if bash "$compare" v1.2.3 v1.2.4-rc1 >"$tmp/invalid-version" 2>&1; then
    echo 'Accepted an invalid version for the stable tap' >&2
    exit 1
fi
