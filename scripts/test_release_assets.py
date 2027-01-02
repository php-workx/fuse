"""Release artifact verification tests using harmless synthetic bytes."""
import hashlib
import json
from pathlib import Path
import tempfile
import unittest

from release_assets import expected_names, stage, verify

TAG = "v0.2.0"
SHA = "1" * 40


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def fixture(root):
    root.mkdir()
    names = {
        f"fuse_{os}_{arch}.{extension}"
        for os, extension in (("linux", "tar.gz"), ("darwin", "tar.gz"), ("windows", "zip"))
        for arch in ("amd64", "arm64")
    }
    names.update(
        f"fuse_0.2.0_linux_{arch}.{extension}"
        for arch in ("amd64", "arm64")
        for extension in ("apk", "deb", "rpm")
    )
    for name in names:
        (root / name).write_bytes(name.encode())
    (root / "checksums.txt").write_text(
        "".join(f"{digest(root / name)}  {name}\n" for name in sorted(names)), encoding="utf-8"
    )
    (root / "metadata.json").write_text(
        json.dumps({"tag": TAG, "version": "0.2.0", "commit": SHA, "project_name": "fuse"}),
        encoding="utf-8",
    )


class ReleaseAssets(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.dist = self.root / "dist"
        self.ready = self.root / "ready"
        fixture(self.dist)

    def test_exact_staging_and_verify(self):
        manifest = stage(self.dist, self.ready, TAG, SHA)
        self.assertEqual(len(list(self.ready.iterdir())), 13)
        self.assertEqual(manifest, digest(self.dist / "checksums.txt"))
        verify(self.ready, TAG, manifest)

    def test_incomplete_duplicate_or_extra_manifest(self):
        old = (self.dist / "checksums.txt").read_text()
        line = old.splitlines()[0] + "\n"
        for changed in (
            old.replace(line, ""),
            old + line,
            old + "0" * 64 + "  unexpected.zip\n",
            old + "0" * 64 + "  ../unexpected.zip\n",
            old.replace(line, "invalid " + line),
        ):
            with self.subTest(changed=changed[-70:]):
                (self.dist / "checksums.txt").write_text(changed)
                with self.assertRaises(ValueError):
                    stage(self.dist, self.ready, TAG, SHA)
                self.assertFalse(self.ready.exists())

    def test_wrong_version_or_source(self):
        for tag, sha in (("v0.3.0", SHA), (TAG, "2" * 40), ("invalid", SHA)):
            with self.assertRaises(ValueError):
                stage(self.dist, self.ready, tag, sha)

    def test_changed_asset_or_manifest_after_verification(self):
        manifest = stage(self.dist, self.ready, TAG, SHA)
        target = self.ready / "fuse_linux_amd64.tar.gz"
        original = target.read_bytes()
        target.write_bytes(b"changed")
        with self.assertRaises(ValueError):
            verify(self.ready, TAG, manifest)
        target.write_bytes(original)
        (self.ready / "checksums.txt").write_text("changed")
        with self.assertRaises(ValueError):
            verify(self.ready, TAG, manifest)

    def test_strict_ascii_tag_and_checksum_separator(self):
        self.assertEqual(len(expected_names("v12.34.56")), 12)
        for tag in ("v1٢.3.4", "v1.0٣.4", "v1.2.3٤", "v01.2.3"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                expected_names(tag)
        manifest = self.dist / "checksums.txt"
        original = manifest.read_text()
        for separator in (" ", "   ", "\t"):
            with self.subTest(separator=separator):
                manifest.write_text(original.replace("  ", separator))
                with self.assertRaises(ValueError):
                    stage(self.dist, self.ready, TAG, SHA)

    def test_extra_staged_asset(self):
        manifest = stage(self.dist, self.ready, TAG, SHA)
        (self.ready / "unreviewed.zip").write_bytes(b"extra")
        with self.assertRaises(ValueError):
            verify(self.ready, TAG, manifest)

    def test_extra_dist_release_asset(self):
        (self.dist / "unexpected.zip").write_bytes(b"extra")
        with self.assertRaises(ValueError):
            stage(self.dist, self.ready, TAG, SHA)


if __name__ == "__main__":
    unittest.main()
