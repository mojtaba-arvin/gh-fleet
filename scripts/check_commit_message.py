#!/usr/bin/env python3
"""Validate gh-fleet commit messages and every commit in a pull request."""
from __future__ import annotations

import argparse
import json
import os
import re
import sys
import urllib.error
import urllib.request
from typing import Any, Callable

GRAPHQL_URL = "https://api.github.com/graphql"
ALLOWED_TYPES = frozenset({
    "build", "chore", "ci", "docs", "feat", "fix",
    "perf", "refactor", "revert", "style", "test",
})
HEADER_RE = re.compile(
    r"^(?P<type>[a-z][a-z0-9-]*)"
    r"(?:\((?P<scope>[a-z0-9]+(?:-[a-z0-9]+)*)\))?"
    r"(?P<breaking>!)?: (?P<summary>.+)$"
)
BREAKING_RE = re.compile(r"^BREAKING CHANGE:\s*(.*)$")
GENERIC_SUMMARIES = frozenset({"update", "updates", "work", "misc", "changes", "fix stuff", "wip"})
MAX_SUBJECT_LENGTH = 100

PULL_REQUEST_QUERY = """
query PullRequestMessageAudit($owner: String!, $name: String!, $number: Int!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      title
      body
      commits(first: 100, after: $cursor) {
        totalCount
        nodes {
          commit {
            oid
            message
            parents(first: 1) { totalCount }
          }
        }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}
"""


class MessageAuditError(RuntimeError):
    """Raised when GitHub data cannot be proven complete and valid."""


def validate_message(message: str, *, allow_merge_commit: bool = False) -> list[str]:
    errors: list[str] = []
    if not isinstance(message, str) or not message:
        return ["message is empty or not text"]
    if "\x00" in message:
        return ["message contains a NUL byte"]

    normalized = message.replace("\r\n", "\n").replace("\r", "\n")
    lines = normalized.split("\n")
    subject = lines[0]
    if not subject or subject != subject.strip():
        return ["subject is empty or has leading/trailing whitespace"]

    if allow_merge_commit and subject.startswith("Merge "):
        return []

    if len(subject) > MAX_SUBJECT_LENGTH:
        errors.append(f"subject is {len(subject)} characters; maximum is {MAX_SUBJECT_LENGTH}")

    match = HEADER_RE.fullmatch(subject)
    if not match:
        errors.append("subject must use '<type>(<optional-scope>)!: <lowercase summary>'")
    else:
        commit_type = match.group("type")
        scope = match.group("scope")
        summary = match.group("summary")
        breaking = match.group("breaking") == "!"
        if commit_type not in ALLOWED_TYPES:
            errors.append(f"unsupported type '{commit_type}'")
        if scope is not None and not re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*", scope):
            errors.append("scope must be lowercase kebab-case")
        if not re.match(r"[a-z0-9]", summary):
            errors.append("summary must begin with a lowercase ASCII letter or digit")
        if summary != summary.strip():
            errors.append("summary must not have leading/trailing whitespace")
        if re.search(r"[.!?]$", summary):
            errors.append("summary must not end with punctuation")
        summary_core = re.sub(r"\s+\(#\d+\)$", "", summary).casefold()
        if summary_core in GENERIC_SUMMARIES:
            errors.append("summary is too vague")

        breaking_footers = [
            (index, BREAKING_RE.fullmatch(line))
            for index, line in enumerate(lines[1:], start=1)
            if line.startswith("BREAKING CHANGE:")
        ]
        if breaking and len(breaking_footers) != 1:
            errors.append("a '!' header requires exactly one BREAKING CHANGE: footer")
        elif breaking and breaking_footers and not breaking_footers[0][1].group(1).strip():
            errors.append("BREAKING CHANGE: footer must contain a non-empty explanation")
        if not breaking and breaking_footers:
            errors.append("BREAKING CHANGE: footer requires '!' in the header")

    return errors


def graphql_request(query: str, variables: dict[str, Any], token: str) -> dict[str, Any]:
    payload = json.dumps({"query": query, "variables": variables}).encode("utf-8")
    request = urllib.request.Request(
        GRAPHQL_URL,
        data=payload,
        headers={
            "Authorization": f"Bearer {token}",
            "Accept": "application/vnd.github+json",
            "Content-Type": "application/json",
            "User-Agent": "gh-fleet-commit-message-policy",
        },
        method="POST",
    )
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            result = json.loads(response.read().decode("utf-8"))
    except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError) as exc:
        raise MessageAuditError(f"GitHub GraphQL request failed: {exc}") from exc
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise MessageAuditError("GitHub GraphQL returned malformed JSON") from exc
    if not isinstance(result, dict) or result.get("errors"):
        raise MessageAuditError("GitHub GraphQL returned errors or an invalid response")
    data = result.get("data")
    if not isinstance(data, dict):
        raise MessageAuditError("GitHub GraphQL response is missing data")
    return data


def fetch_pull_request(
    repository: str,
    number: int,
    token: str,
    graphql: Callable[[str, dict[str, Any], str], dict[str, Any]] = graphql_request,
) -> dict[str, Any]:
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repository):
        raise MessageAuditError("GITHUB_REPOSITORY must be owner/name")
    if number <= 0:
        raise MessageAuditError("pull request number must be positive")

    owner, name = repository.split("/", 1)
    cursor: str | None = None
    seen_cursors: set[str] = set()
    seen_oids: set[str] = set()
    commits: list[dict[str, Any]] = []
    title: str | None = None
    body: str | None = None
    page_count = 0
    expected_total: int | None = None

    while True:
        data = graphql(
            PULL_REQUEST_QUERY,
            {"owner": owner, "name": name, "number": number, "cursor": cursor},
            token,
        )
        repo_data = data.get("repository")
        pr = repo_data.get("pullRequest") if isinstance(repo_data, dict) else None
        if not isinstance(pr, dict):
            raise MessageAuditError("pull request was not found or is inaccessible")
        if page_count == 0:
            title, body = pr.get("title"), pr.get("body")
            if not isinstance(title, str) or not title:
                raise MessageAuditError("pull request title is missing")
            if body is None:
                body = ""
            if not isinstance(body, str):
                raise MessageAuditError("pull request body is malformed")

        connection = pr.get("commits")
        if not isinstance(connection, dict):
            raise MessageAuditError("commit connection is missing")
        total_count = connection.get("totalCount")
        nodes = connection.get("nodes")
        page_info = connection.get("pageInfo")
        if type(total_count) is not int or total_count < 0:
            raise MessageAuditError("commit totalCount is missing or malformed")
        if expected_total is None:
            expected_total = total_count
        elif total_count != expected_total:
            raise MessageAuditError("commit totalCount changed during pagination")
        if not isinstance(nodes, list) or not isinstance(page_info, dict):
            raise MessageAuditError("commit page is incomplete")
        has_next = page_info.get("hasNextPage")
        if not isinstance(has_next, bool):
            raise MessageAuditError("commit pagination state is missing")
        if has_next and not nodes:
            raise MessageAuditError("commit pagination returned an empty non-terminal page")

        for node in nodes:
            commit = node.get("commit") if isinstance(node, dict) else None
            if not isinstance(commit, dict):
                raise MessageAuditError("commit node is malformed")
            oid, message = commit.get("oid"), commit.get("message")
            parents = commit.get("parents")
            parent_count = parents.get("totalCount") if isinstance(parents, dict) else None
            if not isinstance(oid, str) or not re.fullmatch(r"[0-9a-f]{40}", oid):
                raise MessageAuditError("commit OID is missing or malformed")
            if oid in seen_oids:
                raise MessageAuditError("commit pagination repeated an OID")
            if not isinstance(message, str) or type(parent_count) is not int or parent_count < 0:
                raise MessageAuditError("commit message or parent count is missing")
            seen_oids.add(oid)
            commits.append({"oid": oid, "message": message, "parent_count": parent_count})

        page_count += 1
        if not has_next:
            break
        next_cursor = page_info.get("endCursor")
        if not isinstance(next_cursor, str) or not next_cursor or next_cursor in seen_cursors:
            raise MessageAuditError("commit pagination cursor is missing or repeated")
        seen_cursors.add(next_cursor)
        cursor = next_cursor

    if not commits:
        raise MessageAuditError("pull request contains no commits")
    if len(commits) != expected_total:
        raise MessageAuditError("commit pagination did not return the advertised totalCount")
    return {"title": title, "body": body, "commits": commits, "pages": page_count}


def audit_pull_request(data: dict[str, Any]) -> list[str]:
    errors: list[str] = []
    title_message = data["title"] + ("\n\n" + data["body"] if data.get("body") else "")
    for error in validate_message(title_message):
        errors.append(f"PR title: {error}")
    for index, commit in enumerate(data["commits"], start=1):
        subject = commit["message"].splitlines()[0] if commit["message"] else "<empty>"
        allow_merge = commit["parent_count"] > 1 and subject.startswith("Merge ")
        for error in validate_message(commit["message"], allow_merge_commit=allow_merge):
            errors.append(f"commit {index} ({commit['oid'][:12]}): {error}")
    return errors


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--message-file", help="path to a complete commit message file")
    source.add_argument("--pr", type=int, help="audit a pull request title and every commit")
    args = parser.parse_args(argv)

    try:
        if args.message_file:
            try:
                with open(args.message_file, encoding="utf-8") as handle:
                    message = handle.read()
            except OSError as exc:
                raise MessageAuditError(f"cannot read commit message file: {exc}") from exc
            errors = validate_message(message)
            if errors:
                for error in errors:
                    print(f"ERROR: {error}", file=sys.stderr)
                return 1
            print("commit message is valid")
            return 0

        repository = os.environ.get("GITHUB_REPOSITORY", "")
        token = os.environ.get("GITHUB_TOKEN", "")
        if not token:
            raise MessageAuditError("GITHUB_TOKEN is required for pull request auditing")
        data = fetch_pull_request(repository, args.pr, token)
        errors = audit_pull_request(data)
        if errors:
            for error in errors:
                print(f"ERROR: {error}", file=sys.stderr)
            return 1
        print(f"validated PR title and {len(data['commits'])} commit(s) across {data['pages']} page(s)")
        return 0
    except MessageAuditError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
