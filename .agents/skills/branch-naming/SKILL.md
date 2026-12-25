---
name: branch-naming
description: Choose and validate the exact canonical issue-linked branch name before creating or pushing any human-authored task branch. Use whenever a task requires a new branch, a branch claim, a recovery branch, or a branch-name correction.
---

# Branch Naming

## Trigger and non-trigger

Trigger: invoke this Skill before any human-authored branch/ref creation, branch claim, or branch-name correction. Do not invoke it for read-only branch inventory or work that does not create a ref.

## Mission

Choose one canonical branch name before any branch/ref creation operation. This Skill is the agent-facing procedure; `docs/branch-naming-policy.md` is the authoritative policy and `scripts/check_branch_name.py` is the canonical syntax validator.

## Required procedure

1. Read `docs/branch-naming-policy.md` and the repository's `branch-lifecycle` Skill.
2. Identify the real, relevant, open Issue in this repository. Never invent an Issue number or use a PR number.
3. Derive the branch type from the Conventional Commit type in the Issue title. Keep that type fixed after the first claim.
4. Choose exactly `<type>/issue-N`. Do not add a descriptive slug, task summary, repository name, date, username, or other suffix.
5. Before creating a ref, inspect the exact proposed ref and open PR heads for the same head/base pair. If it already exists, resume that exact branch/PR; do not create an alternative.
6. A recovery ref `<same-type>/issue-N-recovery-K` is allowed only when the primary branch is genuinely unrecoverable and complete branch/PR inventory establishes the smallest unused positive K. Do not use recovery naming to avoid a conflict or failing CI.
7. On a host with the Bootstrap pre-tool hook, let the hook inspect the actual create-branch tool arguments. If denied, do not repeat the same request and do not try a different transport to bypass the hook. Correct the name using this policy and retry.
8. On a host without a supported pre-tool hook, apply the same policy before invoking the GitHub connector/API. Do not claim that a hook or local script ran if the host does not provide that execution surface. A valid name does not need Gateway mediation.
9. Only after the exact name is selected and checked, create the branch from the exact current default-branch SHA according to the branch lifecycle contract.

## Canonical forms

- Primary: `feat/issue-123`
- Recovery: `fix/issue-124-recovery-1`
- Default branch exception: `main` (never create a task branch named `main`).

Allowed types: `feat`, `fix`, `test`, `docs`, `refactor`, `perf`, `ci`, `build`, `chore`, `audit`, and `quality`.

Invalid examples: `feature/issue-123`, `feat/issue-123-add-login`, `work/issue-123-execution`, `fix/issue-123-recovery-0`.

## Hook behavior

The installed host adapters call the shared `scripts/agent_branch_name_hook.py`, which imports the canonical `scripts/check_branch_name.py` validator. The hook blocks recognized branch-creation tools before execution and returns an actionable denial. It is not a universal GitHub-side control: it only applies on hosts that load and execute the corresponding repository hook configuration.

Do not use the post-create deletion workflow as normal enforcement. It remains a last-resort detector for branch creation paths that bypass supported hooks.

## Consumer customization

Do not edit this Bootstrap-managed Skill in a consuming repository. Put repository-specific extensions in `agent-customizations/skills/branch-naming.md` and keep the canonical naming rule in `docs/branch-naming-policy.md`.
