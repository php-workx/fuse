"""Fail-closed metadata gates; no GitHub credentials or network in these tests."""
import copy
import unittest

from release_gate import check_ci, check_preparation, latest_jobs

SHA = "1" * 40
REPO = "example/fuse"
CI_JOBS = (
    "Quality Gate", "Shell Compatibility (ubuntu-latest)", "Shell Compatibility (macos-latest)",
    "Windows Cross-Compile Check", "Build", "Secret Scan", "Release Package Smoke Test",
)
NATIVE_JOBS = tuple(f"Native package ({os}-{arch})" for os in ("linux", "darwin", "windows") for arch in ("amd64", "arm64"))


def run(path, event):
    return {"id": 123, "path": path, "event": event, "head_sha": SHA, "head_branch": "main",
            "repository": {"full_name": REPO}, "status": "completed", "conclusion": "success", "run_attempt": 1}


def jobs(names):
    return [{"name": name, "conclusion": "success", "run_attempt": 1} for name in names]


class ReleaseGate(unittest.TestCase):
    def setUp(self):
        self.ci = run(".github/workflows/ci.yml", "push")
        self.jobs = jobs(CI_JOBS)
        self.checks = [
            {"name": "SonarQube Code Analysis", "app": {"slug": "sonarcloud"}, "conclusion": "success"},
        ]
        self.statuses = [{"context": "codecov/project", "state": "success"}]

    def assert_ci(self):
        check_ci(self.ci, self.jobs, self.checks, self.statuses, REPO, SHA, False)

    def test_exact_gates(self):
        self.assert_ci()

    def test_wrong_source_or_workflow(self):
        for field, value in (("head_sha", "2" * 40), ("head_branch", "feature"), ("path", ".github/workflows/other.yml"),
                             ("conclusion", "failure"), ("status", "in_progress")):
            original = self.ci[field]
            self.ci[field] = value
            with self.assertRaises(ValueError):
                self.assert_ci()
            self.ci[field] = original

    def test_missing_or_skipped_jobs(self):
        for mutation in (self.jobs[:-1], [dict(self.jobs[0], conclusion="skipped"), *self.jobs[1:]]):
            original = self.jobs
            self.jobs = mutation
            with self.assertRaises(ValueError):
                self.assert_ci()
            self.jobs = original

    def test_external_gates(self):
        for checks in ([], [dict(self.checks[0], conclusion="failure")]):
            original = self.checks
            self.checks = checks
            with self.assertRaises(ValueError):
                self.assert_ci()
            self.checks = original
        self.statuses[0]["state"] = "pending"
        with self.assertRaises(ValueError):
            self.assert_ci()

    def test_codecov_checks_api_and_legacy_statuses(self):
        project = {"name": "codecov/project", "app": {"slug": "codecov"}, "conclusion": "success"}
        patch = dict(project, name="codecov/patch")
        self.statuses = []
        self.checks.extend([project, patch])
        self.assert_ci()
        for check in (project, patch):
            check["conclusion"] = "failure"
            with self.assertRaises(ValueError):
                self.assert_ci()
            check["conclusion"] = "success"
        self.statuses = [{"context": "codecov/project", "state": "failure"}]
        with self.assertRaises(ValueError):
            self.assert_ci()
        self.statuses = []
        project["app"] = {"slug": "unrelated"}
        with self.assertRaises(ValueError):
            self.assert_ci()

    def test_codeql_dynamic_workflow_is_required(self):
        from release_gate import check_codeql
        codeql=run("dynamic/github-code-scanning/codeql","dynamic")
        matrix=jobs(("Analyze (go)","Analyze (actions)"))
        check_codeql(codeql,matrix,REPO,SHA)
        for wrong in (
            dict(codeql,path=".github/workflows/impostor.yml"),
            dict(codeql,head_sha="2"*40),
            dict(codeql,conclusion="failure"),
        ):
            with self.assertRaises(ValueError):
                check_codeql(wrong,matrix,REPO,SHA)
        with self.assertRaises(ValueError):
            check_codeql(codeql,matrix[:-1],REPO,SHA)

    def test_native_retry_retains_producing_attempt(self):
        preparation = dict(run(".github/workflows/release.yml", "workflow_dispatch"), run_attempt=2)
        matrix = jobs(("Prepare candidate", *NATIVE_JOBS))
        matrix[-1]["conclusion"] = "failure"
        matrix.append(dict(matrix[-1], conclusion="success", run_attempt=2))
        self.assertEqual(check_preparation(preparation, latest_jobs(matrix, 2), REPO, SHA, False), 1)
        with self.assertRaises(ValueError):
            check_preparation(preparation, latest_jobs(matrix[:-1], 2), REPO, SHA, False)
        with self.assertRaises(ValueError):
            check_preparation(preparation, latest_jobs([*matrix, dict(matrix[0], run_attempt=2)], 2), REPO, SHA, False)
        with self.assertRaises(ValueError):
            latest_jobs([*matrix, matrix[-1]], 2)
        with self.assertRaises(ValueError):
            latest_jobs([dict(matrix[-1], run_attempt=3)], 2)

    def test_preparation_exact_matrix(self):
        preparation = run(".github/workflows/release.yml", "workflow_dispatch")
        matrix = jobs(("Prepare candidate", *NATIVE_JOBS))
        self.assertEqual(check_preparation(preparation, matrix, REPO, SHA, False), 1)
        with self.assertRaises(ValueError):
            check_preparation(preparation, matrix[:-1], REPO, SHA, False)
        stale = copy.deepcopy(preparation)
        stale["head_sha"] = "2" * 40
        with self.assertRaises(ValueError):
            check_preparation(stale, matrix, REPO, SHA, False)


if __name__ == "__main__":
    unittest.main()
