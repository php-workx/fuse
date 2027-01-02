#!/usr/bin/env python3
"""Exercise the actual candidate binaries, not a local rebuild."""
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile


def run(args, **kwargs):
    return subprocess.run(args, check=True, timeout=30, **kwargs)


def unpack_binary(assets, os_name, arch, directory):
    name = "fuse.exe" if os_name == "windows" else "fuse"
    target = directory / name
    if os_name == "windows":
        with zipfile.ZipFile(assets / f"fuse_{os_name}_{arch}.zip") as archive:
            members = [member for member in archive.infolist() if member.filename == name]
            if len(members) != 1 or members[0].is_dir():
                raise RuntimeError("expected exactly one binary in Windows archive")
            with archive.open(members[0]) as source, target.open("wb") as output:
                shutil.copyfileobj(source, output)
    else:
        with tarfile.open(assets / f"fuse_{os_name}_{arch}.tar.gz", "r:gz") as archive:
            members = [member for member in archive.getmembers() if member.name == name]
            if len(members) != 1 or not members[0].isfile():
                raise RuntimeError("expected exactly one regular binary in archive")
            with archive.extractfile(members[0]) as source, target.open("wb") as output:
                shutil.copyfileobj(source, output)
        target.chmod(0o700)
    return target


def check_version(binary, tag, sha, env):
    version = run([str(binary), "version"], env=env, capture_output=True, text=True).stdout.strip()
    if not version.startswith(f"fuse {tag[1:]} ({sha}) built "):
        raise RuntimeError(f"unexpected binary version: {version}")
    run([str(binary), "--help"], env=env, stdout=subprocess.DEVNULL)
    print(version)


def linux_packages(assets, tag, sha, arch, temp, env):
    for extension in ("deb", "rpm", "apk"):
        package = assets / f"fuse_{tag[1:]}_linux_{arch}.{extension}"
        dest = temp / extension
        dest.mkdir()
        if extension == "deb":
            run(["dpkg-deb", "-x", str(package), str(dest)])
        elif extension == "rpm":
            payload = run(["rpm2cpio", str(package)], capture_output=True).stdout
            run(["cpio", "-id", "--quiet", "--no-absolute-filenames", "./usr/bin/fuse"],
                cwd=dest, input=payload)
        else:
            run(["tar", "--ignore-zeros", "-xzf", str(package), "-C", str(dest), "usr/bin/fuse"])
        check_version(dest / "usr" / "bin" / "fuse", tag, sha, env)


def main():
    if len(sys.argv) != 6:
        raise SystemExit("usage: native-release-smoke.py ASSETS TAG SHA OS ARCH")
    assets, tag, sha, expected_os, expected_arch = sys.argv[1:]
    assets = Path(assets).resolve()
    actual_os = platform.system().lower()
    actual_arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(platform.machine().lower())
    if (actual_os, actual_arch) != (expected_os, expected_arch):
        raise RuntimeError("runner architecture does not match package architecture")
    with tempfile.TemporaryDirectory(prefix="fuse-release-smoke-") as directory:
        temp = Path(directory)
        home = temp / "home"
        home.mkdir()
        env = dict(os.environ, HOME=str(home), USERPROFILE=str(home), FUSE_HOME=str(temp / "state"),
                   CODEX_HOME=str(temp / "codex"), FUSE_NON_INTERACTIVE="1")
        binary = unpack_binary(assets, actual_os, actual_arch, temp)
        check_version(binary, tag, sha, env)
        run([str(binary), "enable"], cwd=temp, env=env)
        run([str(binary), "profile"], cwd=temp, env=env)
        run([str(binary), "hook", "evaluate"], cwd=temp, env=env,
            input='{"tool_name":"Bash","tool_input":{"command":"echo release-fixture"}}\n', text=True)
        run([str(binary), "disable"], cwd=temp, env=env)
        if actual_os == "linux":
            linux_packages(assets, tag, sha, actual_arch, temp, env)


if __name__ == "__main__":
    main()
