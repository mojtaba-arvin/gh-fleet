import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import check_commit_message as policy


def oid(n: int) -> str:
    return f"{n:040x}"


class MessagePolicyTests(unittest.TestCase):
    def test_valid_subjects_and_optional_scope(self):
        for subject in (
            "feat: add repository filters",
            "fix(overview): preserve exact job counts",
            "style: shorten issue labels",
            "build(deps): bump golang.org/x/text from 0.20.0 to 0.39.0",
            "ci(commit-messages): add deterministic validation (#151)",
            "revert(ui): restore prior keyboard behavior",
        ):
            with self.subTest(subject=subject):
                self.assertEqual(policy.validate_message(subject), [])

    def test_rejects_unknown_type_scope_case_and_uppercase_summary(self):
        cases = (
            "unknown(ui): add a panel",
            "fix(Overview): preserve counts",
            "Fix(ui): preserve counts",
            "fix(ui): Preserve counts",
            "fix(ui): preserve counts.",
            "fix: updates",
        )
        for subject in cases:
            with self.subTest(subject=subject):
                self.assertTrue(policy.validate_message(subject))

    def test_rejects_subject_over_limit(self):
        subject = "feat: " + ("a" * 95)
        self.assertTrue(any("maximum is 100" in e for e in policy.validate_message(subject)))

    def test_breaking_change_requires_nonempty_footer(self):
        self.assertFalse(policy.validate_message(
            "feat(api)!: remove legacy field\n\nBREAKING CHANGE: clients must use the replacement"
        ))
        self.assertTrue(policy.validate_message("feat(api)!: remove legacy field"))
        self.assertTrue(policy.validate_message(
            "feat(api)!: remove legacy field\n\nBREAKING CHANGE:"
        ))
        self.assertTrue(policy.validate_message(
            "feat(api): remove legacy field\n\nBREAKING CHANGE: migrate clients"
        ))

    def test_merge_commit_exception_requires_multiple_parents(self):
        self.assertFalse(policy.validate_message(
            "Merge pull request #12 from owner/branch", allow_merge_commit=True
        ))
        self.assertTrue(policy.validate_message(
            "Merge pull request #12 from owner/branch", allow_merge_commit=False
        ))

    def test_accepts_real_merge_commit_only_when_multiple_parents(self):
        data = {"title": "fix(ui): preserve selection", "body": "", "commits": [
            {"oid": oid(1), "message": "Merge pull request #12 from owner/branch", "parent_count": 2},
        ]}
        self.assertEqual(policy.audit_pull_request(data), [])


class PullRequestPaginationTests(unittest.TestCase):
    def test_validates_title_and_non_head_commit_across_all_pages(self):
        responses = [
            {"repository": {"pullRequest": {
                "title": "feat(ui): add filter controls",
                "body": "",
                "commits": {
                    "totalCount": 2,
                    "nodes": [{"commit": {"oid": oid(1), "message": "feat(ui): add filter controls", "parents": {"totalCount": 1}}}],
                    "pageInfo": {"hasNextPage": True, "endCursor": "cursor-1"},
                },
            }}},
            {"repository": {"pullRequest": {
                "title": "feat(ui): add filter controls",
                "body": "",
                "commits": {
                    "totalCount": 2,
                    "nodes": [{"commit": {"oid": oid(2), "message": "WIP", "parents": {"totalCount": 1}}}],
                    "pageInfo": {"hasNextPage": False, "endCursor": "cursor-2"},
                },
            }}},
        ]
        calls = []

        def fake_graphql(query, variables, token):
            calls.append(variables["cursor"])
            return responses.pop(0)

        data = policy.fetch_pull_request("owner/repo", 12, "token", fake_graphql)
        errors = policy.audit_pull_request(data)
        self.assertEqual(calls, [None, "cursor-1"])
        self.assertEqual(len(data["commits"]), 2)
        self.assertTrue(any("commit 2" in e for e in errors))

    def test_fails_closed_on_missing_pagination_cursor(self):
        def fake_graphql(query, variables, token):
            return {"repository": {"pullRequest": {
                "title": "fix(ui): preserve selection",
                "body": "",
                "commits": {
                    "totalCount": 1,
                    "nodes": [{"commit": {"oid": oid(1), "message": "fix(ui): preserve selection", "parents": {"totalCount": 1}}}],
                    "pageInfo": {"hasNextPage": True, "endCursor": None},
                },
            }}}
        with self.assertRaises(policy.MessageAuditError):
            policy.fetch_pull_request("owner/repo", 12, "token", fake_graphql)

    def test_fails_closed_on_repeated_commit_oid(self):
        page = {"repository": {"pullRequest": {
            "title": "fix(ui): preserve selection",
            "body": "",
            "commits": {
                "totalCount": 2,
                "nodes": [{"commit": {"oid": oid(1), "message": "fix(ui): preserve selection", "parents": {"totalCount": 1}}}],
                "pageInfo": {"hasNextPage": True, "endCursor": "cursor-1"},
            },
        }}}
        page2 = {"repository": {"pullRequest": {
            "title": "fix(ui): preserve selection",
            "body": "",
            "commits": {
                "totalCount": 2,
                "nodes": [{"commit": {"oid": oid(1), "message": "fix(ui): preserve selection", "parents": {"totalCount": 1}}}],
                "pageInfo": {"hasNextPage": False, "endCursor": "cursor-1"},
            },
        }}}
        responses = [page, page2]
        with self.assertRaises(policy.MessageAuditError):
            policy.fetch_pull_request("owner/repo", 12, "token", lambda *args: responses.pop(0))

    def test_rejects_total_count_mismatch(self):
        page = {"repository": {"pullRequest": {
            "title": "fix(ui): preserve selection",
            "body": "",
            "commits": {
                "totalCount": 2,
                "nodes": [{"commit": {"oid": oid(1), "message": "fix(ui): preserve selection", "parents": {"totalCount": 1}}}],
                "pageInfo": {"hasNextPage": False, "endCursor": None},
            },
        }}}
        with self.assertRaises(policy.MessageAuditError):
            policy.fetch_pull_request("owner/repo", 12, "token", lambda *args: page)

    def test_invalid_title_is_rejected(self):
        data = {"title": "Add a feature", "body": "", "commits": [
            {"oid": oid(1), "message": "feat(ui): add a feature", "parent_count": 1},
        ]}
        self.assertTrue(any("PR title" in e for e in policy.audit_pull_request(data)))


if __name__ == "__main__":
    unittest.main()
