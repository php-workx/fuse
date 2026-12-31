#!/usr/bin/env bash
# Test generated release files without mutating the operator's installation.
set -euo pipefail

dist="$(cd "${1:-dist}" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

shopt -s nullglob

require_asset() {
    local manifest="$1" asset="$2"
    [[ -f "$dist/$asset" ]] || return 1
    # An asset's existence is not proof that the release manifest covers it.
    awk -v asset="$asset" '$2 == asset { count++; valid = length($1) == 64 && $1 ~ /^[[:xdigit:]]+$/ }
        END { exit !(count == 1 && valid) }' "$manifest" || {
        echo "Missing, duplicate or invalid checksum: $asset" >&2
        return 1
    }
}

verify_release_manifest() {
    local manifest="$1" os arch extension asset
    local -a packages
    (cd "$dist" && sha256sum --strict --check "$manifest") || return 1
    for os in linux darwin; do
        for arch in amd64 arm64; do
            require_asset "$manifest" "fuse_${os}_${arch}.tar.gz" || return 1
        done
    done
    for arch in amd64 arm64; do
        require_asset "$manifest" "fuse_windows_${arch}.zip" || return 1
        # GoReleaser names nFPM packages with their release version.
        for extension in deb rpm apk; do
            packages=("$dist"/fuse_*_linux_"${arch}.${extension}")
            [[ "${#packages[@]}" -eq 1 ]] || return 1
            asset="$(basename "${packages[0]}")"
            require_asset "$manifest" "$asset" || return 1
        done
    done
}

verify_release_manifest "$dist/checksums.txt"

# Regressions: sha256sum alone accepts a manifest missing a required asset
# and can accept a duplicate entry. Use copies, never alter release metadata.
grep -v 'fuse_windows_arm64.zip$' "$dist/checksums.txt" >"$tmp/missing-checksums.txt"
cp "$dist/checksums.txt" "$tmp/duplicate-checksums.txt"
grep 'fuse_windows_arm64.zip$' "$dist/checksums.txt" >>"$tmp/duplicate-checksums.txt"
for invalid in missing duplicate; do
    if verify_release_manifest "$tmp/$invalid-checksums.txt" >"$tmp/manifest-error.log" 2>&1; then
        echo "Accepted a $invalid release checksum entry" >&2
        exit 1
    fi
done

for os in linux darwin; do
    for arch in amd64 arm64; do
        tar -tzf "$dist/fuse_${os}_${arch}.tar.gz" | grep -Fx fuse
    done
done
for arch in amd64 arm64; do
    unzip -Z -1 "$dist/fuse_windows_${arch}.zip" | grep -Fx fuse.exe
done

tar -xzf "$dist/fuse_linux_amd64.tar.gz" -C "$tmp" fuse
export FUSE_HOME="$tmp/state"
export HOME="$tmp/home"
export CODEX_HOME="$tmp/codex"
mkdir -p "$HOME/.claude"
printf '%s\n' '{"fixture":"keep","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"fixture-hook"}]}]}}' >"$HOME/.claude/settings.json"
"$tmp/fuse" version
"$tmp/fuse" --help >/dev/null

# Register in isolated agent homes. Restrict PATH to the unpacked fuse binary
# for detection so this tests the deterministic Codex MCP fallback.
(cd "$tmp" && PATH="$tmp" ./fuse install claude --secure </dev/null)
(cd "$tmp" && PATH="$tmp" ./fuse install codex </dev/null)
python3 - "$HOME/.claude/settings.json" <<'PY_CHECK'
import json, sys
with open(sys.argv[1], encoding="utf-8") as file:
    settings = json.load(file)
assert settings["fixture"] == "keep"
entries = settings["hooks"]["PreToolUse"]
for matcher in ("Bash", "mcp__.*", "Read", "Write", "Edit", "MultiEdit"):
    assert any(entry["matcher"] == matcher and any(
        hook.get("command") == "fuse hook evaluate" and hook.get("timeout") == 300
        for hook in entry["hooks"]
    ) for entry in entries), matcher
assert any(hook.get("command") == "fixture-hook" for entry in entries for hook in entry["hooks"])
PY_CHECK
grep -Fx 'shell_tool = false' "$CODEX_HOME/config.toml"
grep -Fx '[mcp_servers.fuse-shell]' "$CODEX_HOME/config.toml"
grep -Fx 'args = ["proxy", "codex-shell"]' "$CODEX_HOME/config.toml"
cp "$HOME/.claude/settings.json" "$tmp/claude-installed.json"
cp "$CODEX_HOME/config.toml" "$tmp/codex-installed.toml"
(cd "$tmp" && PATH="$tmp" ./fuse install claude --secure </dev/null)
(cd "$tmp" && PATH="$tmp" ./fuse install codex </dev/null)
cmp "$HOME/.claude/settings.json" "$tmp/claude-installed.json"
cmp "$CODEX_HOME/config.toml" "$tmp/codex-installed.toml"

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
# Run a benign sentinel through the actual standalone execution entry point.
[[ "$("$tmp/fuse" run -- 'printf release-ok')" == release-ok ]]

(cd "$tmp" && PATH="$tmp" ./fuse uninstall)
python3 - "$HOME/.claude/settings.json" <<'PY_CHECK'
import json, sys
with open(sys.argv[1], encoding="utf-8") as file:
    settings = json.load(file)
assert settings["fixture"] == "keep"
entries = settings["hooks"]["PreToolUse"]
assert any(hook.get("command") == "fixture-hook" for entry in entries for hook in entry["hooks"])
assert not any(hook.get("command") == "fuse hook evaluate" for entry in entries for hook in entry["hooks"])
PY_CHECK
if grep -q '^\[mcp_servers.fuse-shell\]' "$CODEX_HOME/config.toml"; then
    echo 'Codex fallback remained registered after uninstall' >&2
    exit 1
fi

# Confirm the actual Debian package includes the executable and runs.
deb=("$dist"/fuse_*_linux_amd64.deb)
[[ "${#deb[@]}" -eq 1 ]]
dpkg-deb -x "${deb[0]}" "$tmp/deb"
"$tmp/deb/usr/bin/fuse" version
"$tmp/deb/usr/bin/fuse" --help >/dev/null
