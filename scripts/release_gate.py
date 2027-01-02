#!/usr/bin/env python3
"""Verify exact GitHub CI and release preparation run metadata."""
import argparse
import json
import re
import subprocess
import sys

CODECOV_PROJECT = "codecov/project"


def check_run(run, repo, sha, path, events):
    checks = {
        "path": path, "head_sha": sha, "head_branch": "main",
        "status": "completed", "conclusion": "success",
    }
    for field, expected in checks.items():
        if run.get(field) != expected:
            raise ValueError(f"run metadata mismatch: {field}")
    if run.get("repository", {}).get("full_name") != repo or run.get("event") not in events:
        raise ValueError("unexpected repository or trigger")
    if not isinstance(run.get("run_attempt"), int) or run["run_attempt"] < 1:
        raise ValueError("missing run attempt")


def latest_jobs(jobs, run_attempt):
    """Use the most recent execution of each job across partial retries."""
    results = {}
    seen = set()
    for job in jobs:
        name, attempt = job["name"], job.get("run_attempt")
        if not isinstance(attempt, int) or not 1 <= attempt <= run_attempt or (name, attempt) in seen:
            raise ValueError(f"invalid or duplicated job attempt: {name}")
        seen.add((name, attempt))
        if name not in results or attempt > results[name]["run_attempt"]:
            results[name] = job
    return list(results.values())


def check_jobs(jobs, required):
    results = {}
    for job in jobs:
        name = job["name"]
        if name in results or job.get("conclusion") != "success":
            raise ValueError(f"job failed, skipped or duplicated: {name}")
        results[name] = job["conclusion"]
    if not set(required).issubset(results):
        raise ValueError("required jobs are missing")


def check_ci(run, jobs, checks, statuses, repo, sha, web):
    check_run(run, repo, sha, ".github/workflows/ci.yml", {"push", "workflow_dispatch", "schedule"})
    required = [
        "Quality Gate", "Shell Compatibility (ubuntu-latest)", "Shell Compatibility (macos-latest)",
        "Windows Cross-Compile Check", "Build", "Secret Scan", "Release Package Smoke Test",
    ]
    if web:
        required.append("Web Console Quality Gate")
    check_jobs(jobs, required)
    sonar = [check for check in checks if "sonar" in check.get("app", {}).get("slug", "").lower()
             and "sonar" in check.get("name", "").lower()]
    if not sonar or any(check.get("conclusion") != "success" for check in sonar):
        raise ValueError("missing or non-successful SonarQube result")
    combined = {entry.get("context"): entry.get("state") for entry in statuses}
    coverage_checks = [check for check in checks if check.get("app", {}).get("slug") == "codecov"
                       and check.get("name") in {CODECOV_PROJECT, "codecov/patch"}]
    project_reported = combined.get(CODECOV_PROJECT) == "success" or any(
        check.get("name") == CODECOV_PROJECT and check.get("conclusion") == "success"
        for check in coverage_checks)
    if (not project_reported or any(state != "success" for state in combined.values())
            or any(check.get("conclusion") != "success" for check in coverage_checks)):
        raise ValueError("missing or non-successful coverage or commit status")


def check_codeql(run, jobs, repo, sha):
    # GitHub default setup uses a generated workflow rather than a checked-in
    # CodeQL file. Match the actual workflow identity, not merely a job name.
    check_run(run, repo, sha, "dynamic/github-code-scanning/codeql", {"dynamic"})
    check_jobs(jobs, ("Analyze (go)", "Analyze (actions)"))


def check_preparation(run, jobs, repo, sha, web):
    check_run(run, repo, sha, ".github/workflows/release.yml", {"workflow_dispatch"})
    required = ["Prepare candidate"]
    required.extend(f"Native package ({os}-{arch})"
                    for os in ("linux", "darwin", "windows") for arch in ("amd64", "arm64"))
    if web:
        required.append("Verify embedded web console")
    check_jobs(jobs, required)
    attempt = next(job["run_attempt"] for job in jobs if job["name"] == "Prepare candidate")
    if any(job["run_attempt"] < attempt for job in jobs if job["name"] in required):
        raise ValueError("native verification predates prepared artifact")
    return attempt


def api(path, paginate=False):
    args = ["gh", "api", path]
    if paginate:
        args += ["--paginate", "--slurp"]
    return json.loads(subprocess.check_output(args, timeout=60))


def get_run(repo, run_id):
    run = api(f"repos/{repo}/actions/runs/{run_id}")
    pages = api(f"repos/{repo}/actions/runs/{run_id}/jobs?filter=all&per_page=100", paginate=True)
    jobs = latest_jobs([job for page in pages for job in page["jobs"]], run["run_attempt"])
    return run, jobs


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("operation", choices=("ci", "preparation"))
    parser.add_argument("repository")
    parser.add_argument("sha")
    parser.add_argument("run_id")
    parser.add_argument("--web", action="store_true")
    args = parser.parse_args()
    try:
        if not re.fullmatch(r"[\w.-]+/[\w.-]+", args.repository) or not re.fullmatch(r"[0-9a-f]{40}", args.sha):
            raise ValueError("invalid repository/source SHA")
        if not re.fullmatch(r"[1-9]\d*", args.run_id):
            raise ValueError("invalid run ID")
        run, jobs = get_run(args.repository, args.run_id)
        if args.operation == "ci":
            pages = api(f"repos/{args.repository}/commits/{args.sha}/check-runs?filter=latest&per_page=100", paginate=True)
            checks = [check for page in pages for check in page["check_runs"]]
            statuses = api(f"repos/{args.repository}/commits/{args.sha}/status?per_page=100")["statuses"]
            check_ci(run, jobs, checks, statuses, args.repository, args.sha, args.web)
            workflow_pages = api(
                f"repos/{args.repository}/actions/runs?head_sha={args.sha}&per_page=100", paginate=True
            )
            codeql_runs = [
                candidate for page in workflow_pages for candidate in page["workflow_runs"]
                if candidate.get("path") == "dynamic/github-code-scanning/codeql"
                and candidate.get("head_branch") == "main" and candidate.get("head_sha") == args.sha
            ]
            if not codeql_runs:
                raise ValueError("missing exact CodeQL default setup workflow run")
            latest = max(codeql_runs, key=lambda candidate: candidate["id"])
            codeql_run, codeql_jobs = get_run(args.repository, str(latest["id"]))
            check_codeql(codeql_run, codeql_jobs, args.repository, args.sha)
        else:
            print(check_preparation(run, jobs, args.repository, args.sha, args.web))
    except (ValueError, KeyError, TypeError, subprocess.SubprocessError) as err:
        print(f"release gate failed: {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
