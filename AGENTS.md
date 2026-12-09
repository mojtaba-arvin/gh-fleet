# Agent instructions for gh-fleet

## Project invariants

- Keep the runtime API surface narrow: GraphQL POST is allowed only at the exact `https://api.github.com/graphql` endpoint for repository discovery. Actions monitoring may use GET only at `/repos/{owner}/{repo}/actions/runs` with status `in_progress`, `queued`, or `waiting`, `per_page=100`, and a positive page; and `/repos/{owner}/{repo}/actions/runs/{run_id}/jobs` with `filter=latest`, `per_page=100`, and a positive page. Reject every other REST path, host, method, or query parameter.
- Running and queued values must come from actual job records returned by the latest-attempt jobs endpoint. Count job status `in_progress` as Running and `queued` or `waiting` as Queued; never treat a workflow run as a job or infer job counts from sampled CheckSuites, branch refs, or commits.
- Enumerate all `in_progress`, `queued`, and `waiting` workflow runs and paginate every returned job list. If the workflow-run listing exceeds GitHub's 1,000-result filtered-search cap, or any page fails, do not present partial counts as exact.
- Preserve adaptive request budgeting, activity-aware refresh, shared rate-limit controls, and cached values when upstream requests fail. Apply a repository's two displayed counts atomically; one failed listing must not replace either value with a partial count or zero.
- Cached counts from the previous CheckSuite/workflow-run sampler must be migrated by forcing a v3 exact-job probe. Never silently treat a stale sampled cache as exact.
- Before changing GitHub API behavior, read `README.md` and `docs/API_BUDGET_AND_ADAPTIVE_REFRESH.md`, then update the relevant tests and documentation.
- Authentication remains delegated to `gh auth token`; do not store credentials or introduce a GitHub App private key/token flow without explicit product need.

## Gateway installation

The canonical read-only task policy and workflow are in `.github/agent-policy.json` and `.github/workflows/agent-task.yml`. The operator-selected central Gateway is configured in `.github/agent-gateway.json`; its target routing and security contract is documented in `.github/agent-capabilities.md`.

## Required operation routing — do not stop at Connector capability gaps

This section is an installed consumer instruction. Follow it even when the canonical Gateway Skill is not loaded in the current conversation.

**Choose the execution path from the requested operation's meaning, not from the list of direct GitHub Connector actions.** A missing direct action for a privileged operation is a reason to use the central Gateway, not a reason to abandon the task or improvise a raw API/CLI mutation.

### Routing decision

1. Classify the requested action before checking tool availability:
   - Routine collaboration and ordinary reads (read files, inspect Issues/PRs, create/comment on Issues/PRs, apply an existing Issue label) may use the connected GitHub integration when supported and authorized.
   - Privileged repository administration (delete a branch/ref, change repository metadata/template flag, manage rulesets or milestones, manage Environments, dispatch an allowlisted workflow, or another operation in the Gateway catalog) must be evaluated against the central Gateway catalog first.
   - Repository-local inspect/test/build execution uses task-v1 only.
2. For a privileged operation, read `.github/agent-gateway.json`. Its `gateway_repository` is the operator-selected Gateway Issue Inbox. Do not infer it from the target owner, the current repository, a prior unrelated conversation, or the upstream author's repository. If it is null/missing/invalid, stop before any Inbox write and ask the operator for the exact `OWNER/REPOSITORY`; do not silently fall back to upstream.
3. Inspect the configured Gateway's live `docs/product/capabilities.md` and `gateway/api_contract.py`. If the exact operation is registered, continue through Gateway even when the active direct Connector does not expose a matching delete/admin action. Do not invent a direct tool name or report that the operation is impossible solely because the Connector lacks it.
4. Before creating an Issue, use the authenticated GitHub integration to read actual metadata and `visibility` for both the configured Gateway and exact target. A public Gateway may receive only a positively verified public target. For private/internal/unknown targets, do not disclose the target identifier, ref, SHA, or payload in a public Inbox. Use an authorized private Gateway if configured; otherwise stop with the precise privacy blocker. Never rely on post-submission redaction.
5. Confirm the target is included in the Gateway App installation, the current GitHub actor is trusted by that Gateway, and the App has the exact minimum permissions for the operation. Missing grants or unknown state fail closed; never broaden permissions or bypass target protections.
6. Create exactly one Issue in the configured Gateway repository using `gateway-request:v1`, the exact registered operation and parameters, and a unique request ID. Do not put credentials or actor identity in the body.
7. Read the same Issue until its `gateway-result:v1` comment contains the same request ID and a terminal result. A preview, dispatch, or queued workflow is not success. Do not create a duplicate request while the original outcome is pending or ambiguous.
8. Independently perform target read-back by reading the target resource after a mutation when supported. For workflow dispatch, correlate the exact target run and verify its terminal conclusion. Report the exact result and any remaining race/verification limitation.

If the exact operation is not in the live Gateway registry, state the missing capability precisely. Do not substitute a direct connector/API/CLI mutation unless the user explicitly authorizes that fallback or Gateway is ineligible and the operation is not required to pass through Gateway.

### Task-v1 is not the privileged Gateway

The installed target-local task-v1 workflow is limited to `inspect`, `test`, and `build`, with `contents: read` and no secrets. It cannot delete refs or perform repository administration. Never try to extend it for privileged operations.

The Gateway Issue Inbox is not a native ChatGPT tool or MCP endpoint. ChatGPT uses the authenticated GitHub integration to create/read Issues in the configured Gateway repository. If that integration cannot access the configured Inbox, report that exact transport blocker; do not claim the Gateway was invoked.
