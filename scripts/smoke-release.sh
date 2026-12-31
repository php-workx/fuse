#!/usr/bin/env bash
# Test generated release files without mutating the operator's installation.
set -euo pipefail

dist="$(cd "${1:-dist}" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

(cd "$dist" && sha256sum --check checksums.txt)
for os in linux darwin; do
    for arch in amd64 arm64; do
        [[ -f "$dist/fuse_${os}_${arch}.tar.gz" ]]
        tar -tzf "$dist/fuse_${os}_${arch}.tar.gz" | grep -Fx fuse
    done
done
for arch in amd64 arm64; do
    [[ -f "$dist/fuse_windows_${arch}.zip" ]]
    # GoReleaser names nFPM packages with their release version.
    for extension in deb rpm apk; do
        compgen -G "$dist/fuse_*_linux_${arch}.${extension}" >/dev/null
    done
done

tar -xzf "$dist/fuse_linux_amd64.tar.gz" -C "$tmp" fuse
export FUSE_HOME="$tmp/state"
"$tmp/fuse" version
"$tmp/fuse" --help >/dev/null
"$tmp/fuse" enable
safe='{"tool_name":"Bash","tool_input":{"command":"ls -la"}}'
printf '%s\n' "$safe" | "$tmp/fuse" hook evaluate
# The dangerous command is data to classify, not something executed.
blocked='{"tool_name":"Bash","tool_input":{"command":"rm -rf /"}}'
set +e
printf '%s\n' "$blocked" | "$tmp/fuse" hook evaluate >"$tmp/blocked.log" 2>&1
rc=$?
set -e
[[ "$rc" -ne 0 ]]
grep -q 'POLICY_BLOCK' "$tmp/blocked.log"

# Confirm the actual Debian package includes the executable and runs.
deb=("$dist"/fuse_*_linux_amd64.deb)
[[ "${#deb[@]}" -eq 1 ]]
dpkg-deb -x "${deb[0]}" "$tmp/deb"
"$tmp/deb/usr/bin/fuse" version
"$tmp/deb/usr/bin/fuse" --help >/dev/null
