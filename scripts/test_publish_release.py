"""Rehearse the real promotion script against an isolated, local-only gh fixture."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

from release_assets import stage, verify
from test_release_assets import TAG, SHA, fixture

FAKE_GH = r'''
import json
import os
from pathlib import Path
import shutil
import sys

args = sys.argv[1:]
root = Path(os.environ["FAKE_RELEASE_ROOT"])
mode = os.environ.get("FAKE_RELEASE_MODE", "valid")
sha = os.environ["SOURCE_SHA"]
tag = os.environ["RELEASE_TAG"]
with (root / "calls.jsonl").open("a", encoding="utf-8") as log:
    log.write(json.dumps(args) + "\n")

def argument(flag):
    return args[args.index(flag) + 1]

if args[:2] == ["release", "view"]:
    if len(args) > 2 and args[2] == tag:
        print("true" if (root / "published").exists() and mode != "draft_only" else "false")
    else:
        print("v0.9.0" if mode == "newer" or (mode == "newer_after_draft" and (root / "draft").exists()) else tag if (root / "published").exists() else "v0.1.3")
elif args[:2] == ["api", "--method"] and "POST" in args:
    if mode == "existing_tag":
        raise SystemExit(1)
    if f"sha={sha}" not in args or f"ref=refs/tags/{tag}" not in args:
        raise SystemExit(2)
    (root / "tag").write_text(sha)
    print(sha)
elif args[:2] == ["release", "create"]:
    if not (root / "tag").exists() or "--verify-tag" not in args or "--draft" not in args:
        raise SystemExit(2)
    draft = root / "draft"
    draft.mkdir()
    for arg in args:
        if arg.startswith("candidate/assets/"):
            shutil.copyfile(arg, draft / Path(arg).name)
    if mode == "tamper_draft":
        (draft / "fuse_linux_amd64.tar.gz").write_bytes(b"changed")
elif args[:2] == ["release", "download"]:
    target = Path(argument("--dir"))
    source = root / ("published" if (root / "published").exists() else "draft")
    shutil.copytree(source, target)
elif args[:2] == ["release", "edit"]:
    if "--draft=false" not in args:
        raise SystemExit(2)
    shutil.copytree(root / "draft", root / "published")
    if mode == "tamper_published":
        (root / "published" / "fuse_linux_amd64.tar.gz").write_bytes(b"changed")
elif args[0] == "api" and "/git/ref/tags/" in args[1]:
    print((root / "tag").read_text())
else:
    raise SystemExit("unexpected fake gh call: " + repr(args))
'''


class PublishRelease(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        dist = self.root / "dist"
        fixture(dist)
        (self.root / "candidate").mkdir()
        self.manifest = stage(dist, self.root / "candidate" / "assets", TAG, SHA)
        (self.root / "scripts").mkdir()
        source = Path(__file__).resolve().parent
        for name in ("publish-release.sh", "release_assets.py", "can-publish-homebrew.sh"):
            shutil.copyfile(source / name, self.root / "scripts" / name)
        fake = self.root / "bin"
        fake.mkdir()
        gh = fake / "gh"
        gh.write_text("#!" + sys.executable + "\n" + FAKE_GH)
        gh.chmod(0o700)
        self.env = {
            "PATH": str(fake) + os.pathsep + os.defpath,
            "RELEASE_TAG": TAG, "SOURCE_SHA": SHA, "MANIFEST_SHA": self.manifest,
            "GITHUB_REPOSITORY": "example/fuse", "FAKE_RELEASE_ROOT": str(self.root),
        }

    def invoke(self, mode="valid"):
        result = subprocess.run(
            ["bash", "scripts/publish-release.sh"], cwd=self.root,
            env=dict(self.env, FAKE_RELEASE_MODE=mode), capture_output=True, text=True, timeout=15
        )
        log = self.root / "calls.jsonl"
        calls = [json.loads(line) for line in log.read_text().splitlines()] if log.exists() else []
        return result, calls

    def test_missing_tap_credential_defers_only_normal_publication(self):
        helper = Path(__file__).resolve().with_name("check-tap-credential.sh")
        for tap_only, token, want_status, configured in (
            ("false", "", 0, "false"), ("true", "", 1, "false"),
            ("false", "fixture-secret", 0, "true"), ("true", "fixture-secret", 0, "true"),
        ):
            with self.subTest(tap_only=tap_only, configured=configured):
                output = self.root / "step-output"
                summary = self.root / "summary"
                output.write_text("")
                summary.write_text("")
                result = subprocess.run(["bash", str(helper)], env=dict(self.env, GH_TOKEN=token,
                    TAP_ONLY=tap_only, GITHUB_OUTPUT=str(output), GITHUB_STEP_SUMMARY=str(summary)),
                    capture_output=True, text=True, timeout=10)
                self.assertEqual(result.returncode, want_status, result.stderr)
                self.assertEqual(output.read_text(), f"configured={configured}\n")
                self.assertNotIn("fixture-secret", result.stdout + result.stderr + summary.read_text())
                if not token:
                    self.assertIn("deferred" if tap_only == "false" else "required", summary.read_text())

    def test_release_source_guard_allows_ancestor_only_for_recovery(self):
        helper = Path(__file__).resolve().with_name("check-release-source.sh")
        repo = self.root / "source"
        repo.mkdir()
        def git(*args):
            return subprocess.check_output(["git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", *args], cwd=repo, text=True).strip()
        git("init", "-q", "-b", "main")
        git("commit", "-q", "--allow-empty", "-m", "original")
        original = git("rev-parse", "HEAD")
        (repo / "web").mkdir()
        (repo / "web/.node-version").write_text("fixture\n")
        git("add", "web/.node-version")
        git("commit", "-q", "-m", "web source")
        current = git("rev-parse", "HEAD")
        def guard(source, mode, ref="refs/heads/main"):
            return subprocess.run(["bash", str(helper), mode], cwd=repo,
                env=dict(self.env, SOURCE_SHA=source, GITHUB_SHA=current, GITHUB_REF=ref),
                capture_output=True, text=True, timeout=10)
        self.assertNotEqual(guard(original, "exact").returncode, 0)
        historical = guard(original, "historical")
        self.assertEqual(historical.returncode, 0, historical.stderr)
        self.assertEqual(historical.stdout.strip(), "cli")
        exact = guard(current, "exact")
        self.assertEqual(exact.returncode, 0, exact.stderr)
        self.assertEqual(exact.stdout.strip(), "web")
        self.assertNotEqual(guard("1" * 40, "historical").returncode, 0)
        self.assertNotEqual(guard(current, "historical", "refs/heads/other").returncode, 0)

    def test_exact_bytes(self):
        result, calls = self.invoke()
        self.assertEqual(result.returncode, 0, result.stderr)
        verify(self.root / "published", TAG, self.manifest)
        self.assertEqual((self.root / "tag").read_text(), SHA)
        self.assertEqual(sum(call[:2] == ["release", "edit"] for call in calls), 1)

    def verify_existing(self, mode="valid"):
        source = Path(__file__).resolve().parent / "verify-published-release.sh"
        shutil.copyfile(source, self.root / "scripts" / source.name)
        result = subprocess.run(
            ["bash", "scripts/verify-published-release.sh", "recovery-assets"], cwd=self.root,
            env=dict(self.env, FAKE_RELEASE_MODE=mode), capture_output=True, text=True, timeout=15,
        )
        calls = [json.loads(line) for line in (self.root / "calls.jsonl").read_text().splitlines()]
        return result, calls

    def test_tap_recovery_verifies_existing_bytes_without_writes(self):
        self.assertEqual(self.invoke()[0].returncode, 0)
        (self.root / "calls.jsonl").unlink()
        result, calls = self.verify_existing()
        self.assertEqual(result.returncode, 0, result.stderr)
        verify(self.root / "recovery-assets", TAG, self.manifest)
        self.assertTrue(all(call[:2] in (["release", "view"], ["release", "download"]) or
                            call[0] == "api" and "--method" not in call for call in calls))

    def test_tap_recovery_rejects_tamper_and_wrong_tag(self):
        self.assertEqual(self.invoke()[0].returncode, 0)
        (self.root / "published" / "fuse_linux_amd64.tar.gz").write_bytes(b"changed")
        self.assertNotEqual(self.verify_existing()[0].returncode, 0)
        shutil.rmtree(self.root / "recovery-assets", ignore_errors=True)
        shutil.copytree(self.root / "draft", self.root / "published", dirs_exist_ok=True)
        (self.root / "tag").write_text("2" * 40)
        self.assertNotEqual(self.verify_existing()[0].returncode, 0)
        shutil.rmtree(self.root / "recovery-assets", ignore_errors=True)
        (self.root / "tag").write_text(SHA)
        self.assertNotEqual(self.verify_existing("draft_only")[0].returncode, 0)

    def test_bad_manifest_stops_before_api_call(self):
        self.env["MANIFEST_SHA"] = "0" * 64
        result, calls = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(calls, [])

    def test_draft_tamper_never_publishes(self):
        result, calls = self.invoke("tamper_draft")
        self.assertNotEqual(result.returncode, 0)
        self.assertTrue((self.root / "draft").exists())
        self.assertFalse(any(call[:2] == ["release", "edit"] for call in calls))

    def test_existing_tag_stops_before_draft(self):
        result, calls = self.invoke("existing_tag")
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(any(call[:2] == ["release", "create"] for call in calls))

    def test_newer_release_stops_before_tag(self):
        result, calls = self.invoke("newer")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(len(calls), 1)

    def test_newer_release_during_draft_stops_publication(self):
        result, calls = self.invoke("newer_after_draft")
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(any(call[:2] == ["release", "edit"] for call in calls))

    def test_published_tamper_is_failure_not_success(self):
        result, calls = self.invoke("tamper_published")
        self.assertNotEqual(result.returncode, 0)
        self.assertTrue(any(call[:2] == ["release", "edit"] for call in calls))


if __name__ == "__main__":
    unittest.main()
