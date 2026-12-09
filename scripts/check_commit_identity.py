#!/usr/bin/env python3
"""Validate GitHub pull-request commit authors, committers, and co-author trailers."""
import argparse
import json
import os
import re
import sys
import urllib.error
import urllib.request

GRAPHQL_URL = "https://api.github.com/graphql"
NAME = "Mojtaba Arvin"
EMAIL = "m.arvin@live.com"
LOGIN = "mojtaba-arvin"
MARKER = "<!-- maintainer-directed-ai-work -->"
AUTO_LABEL = "allow-automation-commits"
AUTOMATION = {
    "github-actions[bot]": {
        "email": "41898282+github-actions[bot]@users.noreply.github.com",
    },
    "dependabot[bot]": {
        "email": "49699333+dependabot[bot]@users.noreply.github.com",
    },
}
AGENT_MARKERS = (
    "ai agent", "ai-agent", "agent bot", "assistant bot", "ai assistant",
    "copilot", "claude", "cursor", "windsurf", "codex", "chatgpt",
    "gemini", "aider", "tabnine", "codeium", "devin", "openhands",
    "open hands", "opencode", "roo code", "sourcegraph cody",
    "amazon q", "replit agent", "sweep ai", "junie", "qodo",
    "augment code", "factory ai", "goose ai", "continue.dev",
)
COAUTHOR = re.compile(r"^\s*Co-authored-by:\s*(.*?)\s*<([^<>]+)>\s*$", re.I)

PULL_REQUEST_QUERY = """
query CommitIdentity($owner: String!, $name: String!, $number: Int!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      body
      labels(first: 100) {
        nodes { name }
        pageInfo { hasNextPage }
      }
      commits(first: 100, after: $cursor) {
        nodes {
          commit {
            oid
            message
            author { name email user { login } }
            committer { name email user { login } }
          }
        }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}
"""


def is_prohibited_identity(name, email, login=None, account_type=None):
    if (account_type or "").lower() == "bot":
        return True
    if login and login.lower().endswith("[bot]"):
        return True
    value = " ".join((name or "", email or "", login or "")).casefold()
    if "[bot]" in value or any(marker in value for marker in AGENT_MARKERS):
        return True
    return False


def automation_identity_is_genuine(login, account_type, name, email):
    expected = AUTOMATION.get(login or "")
    return bool(
        expected
        and (account_type or "").lower() == "bot"
        and (name or "").casefold() == login.casefold()
        and (email or "").casefold() == expected["email"].casefold()
    )


def normalize_git_actor(actor):
    actor = actor if isinstance(actor, dict) else {}
    user = actor.get("user") or {}
    name = actor.get("name") or ""
    email = actor.get("email") or ""
    login = user.get("login") if isinstance(user, dict) else None

    # GitActor.user exposes a User login. For the two narrowly allowlisted
    # automation accounts, normalize a bare login only when the Git author
    # name and canonical no-reply email also match exactly.
    if login:
        for bot_login, expected in AUTOMATION.items():
            bare_login = bot_login.removesuffix("[bot]")
            if (
                login.casefold() == bare_login.casefold()
                and name.casefold() == bot_login.casefold()
                and email.casefold() == expected["email"].casefold()
            ):
                login = bot_login
                break

    account_type = None
    if login:
        account_type = "Bot" if login.casefold().endswith("[bot]") else "User"
    return {"name": name, "email": email, "login": login, "type": account_type}


def normalize_graphql_commit(node):
    commit = (node or {}).get("commit")
    if not isinstance(commit, dict):
        raise RuntimeError("GitHub GraphQL returned a commit node without commit data")
    return {
        "sha": commit.get("oid") or "",
        "commit": {
            "author": normalize_git_actor(commit.get("author")),
            "committer": normalize_git_actor(commit.get("committer")),
            "message": commit.get("message") or "",
        },
        "author": normalize_git_actor(commit.get("author")),
        "committer": normalize_git_actor(commit.get("committer")),
    }


def validate(pr, commits):
    errors = []
    labels = {item.get("name", "") for item in pr.get("labels", [])}
    allow_automation = AUTO_LABEL in labels
    maintainer_work = MARKER in (pr.get("body") or "")
    maintainer_author_seen = False

    for item in commits:
        commit = item.get("commit") or {}
        author = commit.get("author") or {}
        committer = commit.get("committer") or {}
        github_author = item.get("author") or {}
        github_committer = item.get("committer") or {}
        sha = (item.get("sha") or "unknown")[:12]

        author_name = author.get("name") or ""
        author_email = author.get("email") or ""
        author_login = github_author.get("login")
        author_type = github_author.get("type")
        committer_name = committer.get("name") or ""
        committer_email = committer.get("email") or ""
        committer_login = github_committer.get("login")
        committer_type = github_committer.get("type")

        if not author_name or not author_email:
            errors.append(f"{sha}: missing Git author name/email")
        if not committer_name or not committer_email:
            errors.append(f"{sha}: missing Git committer name/email")

        author_is_automation = automation_identity_is_genuine(
            author_login, author_type, author_name, author_email
        )
        committer_is_automation = automation_identity_is_genuine(
            committer_login, committer_type, committer_name, committer_email
        )
        automation_allowed = (
            allow_automation
            and author_is_automation
            and committer_is_automation
            and author_login == committer_login
        )

        if is_prohibited_identity(
            author_name, author_email, author_login, author_type
        ) and not automation_allowed:
            errors.append(
                f"{sha}: prohibited bot/agent author: "
                f"{author_name!r} <{author_email}> login={author_login!r}"
            )

        web_flow_committer = committer_login == "web-flow"
        if is_prohibited_identity(
            committer_name, committer_email, committer_login, committer_type
        ) and not (automation_allowed or web_flow_committer):
            errors.append(
                f"{sha}: prohibited bot/agent committer: "
                f"{committer_name!r} <{committer_email}> "
                f"login={committer_login!r}"
            )
        if (committer_type or "").lower() == "bot" and not (
            automation_allowed or web_flow_committer
        ):
            errors.append(f"{sha}: unapproved bot committer {committer_login!r}")

        if author_login == LOGIN:
            maintainer_author_seen = True
            if author_name != NAME or author_email.casefold() != EMAIL.casefold():
                errors.append(
                    f"{sha}: maintainer author must be {NAME} <{EMAIL}>, "
                    f"got {author_name!r} <{author_email}>"
                )
        elif author_email.casefold() == EMAIL.casefold():
            errors.append(
                f"{sha}: maintainer email must resolve to {LOGIN}, "
                f"not {author_login!r}"
            )

        for line in (commit.get("message") or "").splitlines():
            if not line.casefold().lstrip().startswith("co-authored-by:"):
                continue
            match = COAUTHOR.match(line)
            if not match:
                errors.append(f"{sha}: malformed Co-authored-by trailer")
                continue
            coauthor_name, coauthor_email = match.groups()
            if is_prohibited_identity(coauthor_name, coauthor_email):
                errors.append(
                    f"{sha}: prohibited bot/agent Co-authored-by trailer: "
                    f"{coauthor_name!r} <{coauthor_email}>"
                )

    if maintainer_work and not maintainer_author_seen:
        errors.append(
            "maintainer-directed AI work marker requires at least one commit "
            f"authored by {LOGIN}"
        )
    return errors


def build_graphql_request(query, variables, token):
    body = json.dumps({"query": query, "variables": variables}).encode("utf-8")
    return urllib.request.Request(
        GRAPHQL_URL,
        data=body,
        headers={
            "Accept": "application/vnd.github+json",
            "Authorization": "Bearer " + token,
            "Content-Type": "application/json",
            "X-GitHub-Api-Version": "2022-11-28",
            "User-Agent": "gh-fleet-commit-identity-policy",
        },
        method="POST",
    )


def parse_graphql_response(payload):
    if not isinstance(payload, dict):
        raise RuntimeError("GitHub GraphQL returned a non-object response")
    errors = payload.get("errors") or []
    if errors:
        messages = [
            item.get("message", "unknown GraphQL error")
            for item in errors if isinstance(item, dict)
        ]
        raise RuntimeError(
            "GitHub GraphQL returned errors; refusing incomplete identity validation: "
            + "; ".join(messages)
        )
    data = payload.get("data")
    if not isinstance(data, dict):
        raise RuntimeError("GitHub GraphQL response is missing its data object")
    return data


def get_graphql(query, variables, token):
    request = build_graphql_request(query, variables, token)
    with urllib.request.urlopen(request, timeout=30) as response:
        payload = json.loads(response.read().decode("utf-8"))
    return parse_graphql_response(payload)


def fetch_pull_request_identity(repository, pr_number, token, graphql=get_graphql):
    if repository.count("/") != 1:
        raise RuntimeError("repository must be in owner/name form")
    owner, name = repository.split("/", 1)
    if not owner or not name:
        raise RuntimeError("repository must be in owner/name form")

    variables = {
        "owner": owner,
        "name": name,
        "number": pr_number,
        "cursor": None,
    }
    pull_request = None
    commits = []
    seen_cursors = set()

    while True:
        data = graphql(PULL_REQUEST_QUERY, variables, token)
        repo_data = data.get("repository")
        if not isinstance(repo_data, dict):
            raise RuntimeError("GitHub GraphQL returned no repository")
        current_pr = repo_data.get("pullRequest")
        if not isinstance(current_pr, dict):
            raise RuntimeError(
                f"GitHub GraphQL returned no pull request for {repository}#{pr_number}"
            )

        if pull_request is None:
            labels_connection = current_pr.get("labels") or {}
            labels_page = labels_connection.get("pageInfo") or {}
            if labels_page.get("hasNextPage"):
                raise RuntimeError(
                    "pull request has more than 100 labels; refusing incomplete policy evaluation"
                )
            labels_nodes = labels_connection.get("nodes")
            if not isinstance(labels_nodes, list):
                raise RuntimeError("GitHub GraphQL returned an incomplete label connection")
            pull_request = {
                "body": current_pr.get("body") or "",
                "labels": [
                    item for item in labels_nodes if isinstance(item, dict)
                ],
            }

        connection = current_pr.get("commits")
        if not isinstance(connection, dict):
            raise RuntimeError("GitHub GraphQL returned no commit connection")
        nodes = connection.get("nodes")
        page_info = connection.get("pageInfo")
        if not isinstance(nodes, list) or not isinstance(page_info, dict):
            raise RuntimeError("GitHub GraphQL returned an incomplete commit page")
        commits.extend(normalize_graphql_commit(node) for node in nodes)

        if not page_info.get("hasNextPage"):
            break
        next_cursor = page_info.get("endCursor")
        if not next_cursor or next_cursor in seen_cursors:
            raise RuntimeError("GitHub GraphQL commit pagination returned a missing or repeated cursor")
        seen_cursors.add(next_cursor)
        variables["cursor"] = next_cursor

    if pull_request is None:
        raise RuntimeError("GitHub GraphQL did not return pull-request metadata")
    return pull_request, commits


def self_test():
    def item(author, committer, author_account, committer_account, message="feat: test"):
        return {
            "sha": "a" * 40,
            "commit": {"author": author, "committer": committer, "message": message},
            "author": author_account,
            "committer": committer_account,
        }

    maintainer = {"name": NAME, "email": EMAIL}
    human = {"name": "External Human", "email": "human@example.org"}
    web_flow = {"name": "GitHub", "email": "noreply@github.com"}
    maintainer_account = {"login": LOGIN, "type": "User"}
    human_account = {"login": "external-human", "type": "User"}
    web_flow_account = {"login": "web-flow", "type": "User"}

    assert not validate(
        {"body": "", "labels": []},
        [item(maintainer, maintainer, maintainer_account, maintainer_account)],
    )
    assert not validate(
        {"body": "", "labels": []},
        [item(human, web_flow, human_account, web_flow_account)],
    )
    assert validate(
        {"body": "", "labels": []},
        [item(
            {"name": "Copilot", "email": "copilot@example.org"},
            web_flow, {"login": "copilot[bot]", "type": "Bot"}, web_flow_account,
        )],
    )
    assert validate(
        {"body": "", "labels": []},
        [item(
            human, {"name": "Claude", "email": "claude@example.org"},
            human_account, {"login": "claude[bot]", "type": "Bot"},
        )],
    )
    assert validate(
        {"body": "", "labels": []},
        [item(
            human, web_flow, human_account, web_flow_account,
            "feat: test\n\nCo-authored-by: Copilot <copilot[bot]@users.noreply.github.com>",
        )],
    )
    assert not validate(
        {"body": MARKER, "labels": []},
        [item(maintainer, maintainer, maintainer_account, maintainer_account)],
    )
    assert validate(
        {"body": MARKER, "labels": []},
        [item(human, web_flow, human_account, web_flow_account)],
    )
    assert validate(
        {"body": "", "labels": []},
        [item(
            {"name": NAME, "email": "wrong@example.org"},
            maintainer, maintainer_account, maintainer_account,
        )],
    )
    actions = {
        "name": "github-actions[bot]",
        "email": AUTOMATION["github-actions[bot]"]["email"],
    }
    actions_account = {"login": "github-actions[bot]", "type": "Bot"}
    assert not validate(
        {"body": "", "labels": [{"name": AUTO_LABEL}]},
        [item(actions, actions, actions_account, actions_account)],
    )
    assert validate(
        {"body": "", "labels": []},
        [item(actions, actions, actions_account, actions_account)],
    )
    assert validate(
        {"body": "", "labels": [{"name": AUTO_LABEL}]},
        [item(actions, maintainer, actions_account, maintainer_account)],
    )
    assert validate(
        {"body": "", "labels": []},
        [item(maintainer, {}, maintainer_account, {})],
    )

    request = build_graphql_request("query Smoke { viewer { login } }", {}, "test-token")
    assert request.full_url == GRAPHQL_URL and request.get_method() == "POST"
    assert json.loads(request.data.decode("utf-8"))["query"].startswith("query Smoke")
    bot_actor = normalize_git_actor({
        "name": "github-actions[bot]",
        "email": AUTOMATION["github-actions[bot]"]["email"],
        "user": {"login": "github-actions"},
    })
    assert bot_actor["type"] == "Bot" and bot_actor["login"] == "github-actions[bot]"
    try:
        parse_graphql_response({"data": {"repository": {}}, "errors": [{"message": "partial"}]})
    except RuntimeError:
        pass
    else:
        raise AssertionError("partial GraphQL errors must fail closed")

    pages = []
    def fake_graphql(query, variables, token):
        assert query == PULL_REQUEST_QUERY and token == "test-token"
        pages.append(variables.get("cursor"))
        if variables.get("cursor") is None:
            return {"repository": {"pullRequest": {
                "body": MARKER,
                "labels": {"nodes": [], "pageInfo": {"hasNextPage": False}},
                "commits": {
                    "nodes": [{
                        "commit": {
                            "oid": "a" * 40, "message": "feat: maintainer",
                            "author": {"name": NAME, "email": EMAIL, "user": {"login": LOGIN}},
                            "committer": {"name": "GitHub", "email": "noreply@github.com", "user": {"login": "web-flow"}},
                        }
                    }],
                    "pageInfo": {"hasNextPage": True, "endCursor": "cursor-1"},
                },
            }}}
        return {"repository": {"pullRequest": {
            "body": MARKER,
            "labels": {"nodes": [], "pageInfo": {"hasNextPage": False}},
            "commits": {
                "nodes": [{
                    "commit": {
                        "oid": "b" * 40, "message": "feat: contributor",
                        "author": {"name": "External Human", "email": "human@example.org", "user": {"login": "external-human"}},
                        "committer": {"name": "GitHub", "email": "noreply@github.com", "user": {"login": "web-flow"}},
                    }
                }],
                "pageInfo": {"hasNextPage": False, "endCursor": "cursor-1"},
            },
        }}}

    pr, commits = fetch_pull_request_identity("owner/repo", 7, "test-token", fake_graphql)
    assert pages == [None, "cursor-1"] and len(commits) == 2
    assert not validate(pr, commits)
    print("PASS: GraphQL POST, pagination, partial-response, identity, trailer, and automation policy self-tests")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--repository", default=os.getenv("GITHUB_REPOSITORY"))
    parser.add_argument("--pr-number", type=int, default=int(os.getenv("PR_NUMBER", "0")))
    parser.add_argument("--token", default=os.getenv("GITHUB_TOKEN"))
    parser.add_argument("--self-test", action="store_true")
    args = parser.parse_args()
    if args.self_test:
        self_test()
    if not (args.repository and args.pr_number and args.token):
        if args.self_test and not args.pr_number:
            return 0
        parser.error("--repository, --pr-number and --token are required")

    pr, commits = fetch_pull_request_identity(args.repository, args.pr_number, args.token)
    if not commits:
        print("ERROR: empty PR commit list; refusing to pass")
        return 2

    errors = validate(pr, commits)
    print(f"Checked {len(commits)} commits in {args.repository}#{args.pr_number}")
    if errors:
        print("\n".join("ERROR: " + error for error in errors))
        return 1
    print("PASS: no prohibited bot/agent authors, committers, or co-author trailers")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except urllib.error.HTTPError as error:
        print(f"ERROR: GitHub GraphQL HTTP {error.code}: {error.reason}", file=sys.stderr)
        sys.exit(2)
    except (urllib.error.URLError, TimeoutError, ValueError, RuntimeError) as error:
        print(f"ERROR: identity validation incomplete: {error}", file=sys.stderr)
        sys.exit(2)
