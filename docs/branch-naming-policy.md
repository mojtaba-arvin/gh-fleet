# Branch naming policy

## Canonical pattern

Every human-authored Issue branch must use exactly one of these forms:

```regex
^(main|(feat|fix|test|docs|refactor|perf|ci|build|chore|audit|quality)/issue-[1-9][0-9]*(?:-recovery-[1-9][0-9]*)?)\n?$
```

The only non-task exception is exactly `main`. Slugs are deliberately prohibited so one Issue cannot create multiple competing branch names. A recovery branch may use only the explicit `-recovery-N` suffix.

Allowed branch types: `feat`, `fix`, `test`, `docs`, `refactor`, `perf`, `ci`, `build`, `chore`, `audit`, and `quality`.

Examples:
- `feat/issue-123`
- `fix/issue-124-recovery-1`
- `docs/issue-125`

Rejected examples:
- `docs/issue-1005-automatic-rollout` (slug is prohibited)
- `feat/issue-0` and `feat/issue-01` (invalid Issue numbers)
- `feature/issue-123` (unsupported type)
- `fix/issue-123-recovery-0` (invalid recovery number)

## Enforcement by GitHub account capability

- On GitHub Enterprise Cloud accounts where GitHub accepts metadata restrictions, Bootstrap may install an active `branch_name_pattern` Ruleset. GitHub's documented metadata-rule end anchor is `\n?$` for push/CLI flows.
- On personal or non-Enterprise accounts, GitHub rejects this metadata rule. Bootstrap therefore installs agent-host pre-tool hooks for supported Codex and GitHub Copilot environments. These hooks reject invalid create-branch tool arguments before the host calls GitHub.
- Host hooks are not GitHub-side rules and cannot protect unsupported hosts, disabled/untrusted hooks, or direct requests made outside the hooked agent runtime. On such paths the agent must follow the Branch Naming Skill; the GitHub `create`-event workflow remains a last-resort post-create detector/cleanup mechanism, not pre-create enforcement.
- Gateway may independently reject invalid names on its own ref-creation path, but ordinary valid branch creation does not require Gateway mediation.
- The workflow ignores tags, never deletes the repository default branch, and fails visibly if it cannot verify deletion.

## Legacy transition

Existing branches are not automatically renamed or deleted by the policy installer. They must be reconciled through the repository's branch lifecycle process.
