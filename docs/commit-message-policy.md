# Commit message policy

**Status:** Active target-repository policy  
**Merge strategy:** Squash only, as enforced by the active `Protect main` ruleset.

## Header grammar

Use:

```text
<type>(<optional-scope>)!: <summary>
```

The scope and breaking marker are optional. A scope, when present, is lowercase kebab-case.

Allowed types are `build`, `chore`, `ci`, `docs`, `feat`, `fix`, `perf`, `refactor`, `revert`, `style`, and `test`. This list preserves the types already present in repository history and the standard categories needed by this Go application.

The subject must:
- Be no longer than 100 characters, including type and scope.
- Begin its summary with a lowercase ASCII letter or digit. Proper nouns may retain their normal casing after the first character.
- Have no leading or trailing whitespace and no terminal period, question mark, or exclamation mark.
- Describe a concrete change; avoid generic summaries such as `updates`, `work`, `misc`, `changes`, `fix stuff`, and `WIP`.

Scope is optional because the repository's history consistently uses both scoped and scope-less subjects. Do not invent a scope when none improves clarity.

## Breaking changes

A breaking change must use `!` immediately before the colon and include exactly one non-empty `BREAKING CHANGE:` footer in the complete commit message. The footer must explain the incompatible behavior and migration impact. A breaking footer without `!`, or `!` without the footer, is invalid.

## Reverts, merge commits, and automation

- Reverts use the `revert` type and the same header rules.
- A merge commit is exempt from the header grammar only when GitHub reports more than one parent and its subject begins with `Merge `. A normal single-parent commit cannot use this exception.
- Automation commits do not receive a message-format bypass. Their subjects must satisfy this policy. The separate `COMMIT_IDENTITY.md` policy and `PR commit attribution` check continue to enforce the exact bot identity and the `allow-automation-commits` label.
- Historical free-form subjects are not rewritten. This policy applies prospectively to new PR titles and every commit in an open PR.

## Pull requests and enforcement

The repository uses squash merging, so the PR title is the eventual default-branch commit subject and must satisfy the same header rules. The CI validator checks the PR title and every commit message in the PR, using complete GitHub GraphQL pagination. Missing data, GraphQL errors, repeated cursors or commit IDs, and incomplete pagination fail closed.

The `Commit message policy` job is part of the aggregate `PR gate`. The aggregate must report success only when Go 1.26.x, Go stable, PR commit attribution, and commit-message validation all succeed. The active `Protect main` ruleset must require the aggregate `PR gate` context; CI without that required context is not merge enforcement.

## Local validation

Install the repository's advisory `commit-msg` hook from the repository root:

```sh
git config core.hooksPath .githooks
```

Run the deterministic policy tests with:

```sh
make test-commit-messages
```

The hook is developer feedback and can be bypassed or omitted; the required PR gate is the merge control. Do not rewrite existing merged history to make it conform.
