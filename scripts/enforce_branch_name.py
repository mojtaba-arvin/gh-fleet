#!/usr/bin/env python3
"""Remove newly-created branch refs that violate the canonical Bootstrap naming policy.

GitHub personal-account repositories cannot enforce branch_name_pattern metadata
rulesets. This create-event guard is therefore post-create cleanup, not a
pre-receive rejection. Gateway also validates its own branch-ref creation path.
"""
from __future__ import annotations

import json
import os
import re
import sys
import urllib.error
import urllib.parse
import urllib.request
from typing import Callable, Any

BRANCH_NAME_RE = re.compile(
    r"(?:feat|fix|test|docs|refactor|perf|ci|build|chore|audit|quality)/"
    r"issue-[1-9][0-9]*(?:-recovery-[1-9][0-9]*)?"
)
API = "https://api.github.com"


def valid_branch_name(name: str) -> bool:
    return name == "main" or BRANCH_NAME_RE.fullmatch(name) is not None


def github_request(method: str, path: str, repository: str, token: str) -> Any:
    request = urllib.request.Request(
        f"{API}/repos/{repository}/{path}",
        method=method,
        headers={
            "Accept": "application/vnd.github+json",
            "Authorization": f"Bearer {token}",
            "X-GitHub-Api-Version": "2022-11-28",
            "User-Agent": "bootstrap-branch-name-enforcement",
        },
    )
    with urllib.request.urlopen(request, timeout=20) as response:
        payload = response.read()
    return json.loads(payload) if payload else None


def enforce_created_ref(
    event: dict[str, Any],
    repository: str,
    token: str,
    request_fn: Callable[[str, str, str, str], Any] = github_request,
) -> int:
    if event.get("ref_type") != "branch":
        print("Ignored non-branch create event.")
        return 0

    branch = event.get("ref")
    repo_info = event.get("repository")
    default_branch = repo_info.get("default_branch") if isinstance(repo_info, dict) else None
    if not isinstance(branch, str) or not branch:
        print("Create event did not contain a branch name; failing closed.", file=sys.stderr)
        return 2
    if not isinstance(default_branch, str) or not default_branch:
        print("Create event did not contain the repository default branch; failing closed.", file=sys.stderr)
        return 2

    if valid_branch_name(branch):
        print(f"Accepted canonical branch: {branch}")
        return 0

    if branch == default_branch:
        print(
            f"Invalid default branch {branch!r}; refusing to delete the repository's default branch.",
            file=sys.stderr,
        )
        return 2

    encoded = urllib.parse.quote(branch, safe="/")
    ref_path = f"git/refs/heads/{encoded}"
    try:
        request_fn("DELETE", ref_path, repository, token)
    except urllib.error.HTTPError as exc:
        if exc.code != 404:
            raise

    try:
        request_fn("GET", ref_path.replace("git/refs/", "git/ref/"), repository, token)
    except urllib.error.HTTPError as exc:
        if exc.code == 404:
            print(f"Policy violation: deleted invalid branch {branch!r}.", file=sys.stderr)
            return 1
        raise

    print(f"Deletion verification failed; invalid branch still exists: {branch!r}.", file=sys.stderr)
    return 2


def main() -> int:
    repository = os.environ.get("GITHUB_REPOSITORY", "")
    token = os.environ.get("GITHUB_TOKEN", "")
    event_path = os.environ.get("GITHUB_EVENT_PATH", "")
    if not repository or not token or not event_path:
        print("GITHUB_REPOSITORY, GITHUB_TOKEN, and GITHUB_EVENT_PATH are required.", file=sys.stderr)
        return 2
    try:
        with open(event_path, encoding="utf-8") as handle:
            event = json.load(handle)
        return enforce_created_ref(event, repository, token)
    except (OSError, ValueError, urllib.error.URLError, TimeoutError) as exc:
        print(f"Branch-name enforcement failed closed: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
