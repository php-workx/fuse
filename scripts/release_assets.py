#!/usr/bin/env python3
"""Stage and verify the exact stable release asset set without rebuilding."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import shutil
import sys

MANIFEST_NAME = "checksums.txt"


def digest(path):
    if path.is_symlink() or not path.is_file():
        raise ValueError(f"not a regular file: {path.name}")
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def expected_names(tag):
    if not re.fullmatch(r"v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)", tag, re.ASCII):
        raise ValueError("expected a stable vMAJOR.MINOR.PATCH tag")
    version = tag[1:]
    names = {
        f"fuse_{os}_{arch}.{extension}"
        for os, extension in (("linux", "tar.gz"), ("darwin", "tar.gz"), ("windows", "zip"))
        for arch in ("amd64", "arm64")
    }
    names.update(
        f"fuse_{version}_linux_{arch}.{extension}"
        for arch in ("amd64", "arm64")
        for extension in ("apk", "deb", "rpm")
    )
    return names


def check_manifest(directory, tag):
    manifest = directory / MANIFEST_NAME
    manifest_digest = digest(manifest)
    if manifest.stat().st_size > 8192:
        raise ValueError("manifest is too large")
    entries = {}
    for line in manifest.read_text(encoding="utf-8").splitlines():
        match = re.fullmatch(r"([0-9a-f]{64}) {2}([a-z0-9._-]+)", line)
        if not match:
            raise ValueError("invalid checksum entry")
        checksum, name = match.groups()
        if name in entries:
            raise ValueError(f"duplicate checksum entry: {name}")
        entries[name] = checksum
    if entries.keys() != expected_names(tag):
        raise ValueError("manifest does not match the exact expected stable asset set")
    for name, checksum in entries.items():
        if digest(directory / name) != checksum:
            raise ValueError(f"checksum mismatch: {name}")
    return manifest_digest


def verify(directory, tag, manifest_digest):
    if not re.fullmatch(r"[0-9a-f]{64}", manifest_digest):
        raise ValueError("invalid expected manifest digest")
    if directory.is_symlink() or not directory.is_dir():
        raise ValueError("invalid asset directory")
    if {entry.name for entry in directory.iterdir()} != expected_names(tag) | {MANIFEST_NAME}:
        raise ValueError("staged directory does not match the manifest asset set")
    if check_manifest(directory, tag) != manifest_digest:
        raise ValueError("manifest digest changed")


def stage(dist, destination, tag, commit):
    names = expected_names(tag)
    if not re.fullmatch(r"[0-9a-f]{40}", commit) or destination.exists() or destination.is_symlink():
        raise ValueError("invalid commit or destination already exists")
    metadata_path = dist / "metadata.json"
    if metadata_path.is_symlink() or not metadata_path.is_file() or metadata_path.stat().st_size > 8192:
        raise ValueError("invalid build metadata")
    metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
    for name, expected in {
        "tag": tag, "version": tag[1:], "commit": commit, "project_name": "fuse"
    }.items():
        if metadata.get(name) != expected:
            raise ValueError(f"build metadata mismatch: {name}")
    actual = {
        entry.name for entry in dist.iterdir()
        if entry.name.endswith((".tar.gz", ".zip", ".apk", ".deb", ".rpm"))
    }
    if actual != names:
        raise ValueError("build output has missing or extra release packages")
    manifest = check_manifest(dist, tag)
    destination.mkdir()
    try:
        for name in sorted(names | {MANIFEST_NAME}):
            shutil.copyfile(dist / name, destination / name)
        verify(destination, tag, manifest)
    except BaseException:
        shutil.rmtree(destination)
        raise
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="operation", required=True)
    stage_command = commands.add_parser("stage")
    stage_command.add_argument("dist", type=Path)
    stage_command.add_argument("destination", type=Path)
    stage_command.add_argument("tag")
    stage_command.add_argument("commit")
    verify_command = commands.add_parser("verify")
    verify_command.add_argument("directory", type=Path)
    verify_command.add_argument("tag")
    verify_command.add_argument("manifest_digest")
    args = parser.parse_args()
    try:
        if args.operation == "stage":
            print(stage(args.dist, args.destination, args.tag, args.commit))
        else:
            verify(args.directory, args.tag, args.manifest_digest)
    except (OSError, ValueError) as err:
        print(f"release verification failed: {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
