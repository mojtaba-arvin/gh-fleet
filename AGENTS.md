# Agent instructions for gh-fleet

## Project invariants

- Keep the runtime API surface narrow: GraphQL POST is allowed only at the exact `https://api.github.com/graphql` endpoint for repository discovery. Actions monitoring may use GET only at `/repos/{owner}/{repo}/actions/runs` with either status `in_progress`, `queued`, or `waiting` and exactly `per_page=100` plus a positive page, or status `completed` with exactly one non-empty `branch` (the repository's default branch), `per_page=100`, and a positive page for the FINISHED signal; and `/repos/{owner}/{repo}/actions/runs/{run_id}/jobs` with `filter=latest`, `per_page=100`, and a positive page. Reject every other REST path, host, method, or query parameter.
- Running and queued values must come from actual job records returned by the latest-attempt jobs endpoint. Count job status `in_progress` as Running and `queued` or `waiting` as Queued; never treat a workflow run as a job or infer job counts from sampled CheckSuites, branch refs, or commits.
- Enumerate all `in_progress`, `queued`, and `waiting` workflow runs and paginate every returned job list. Fetch at most the first 100 completed runs for the exact default branch solely to refresh FINISHED; this request is separate from Running/Queued job counts. If the workflow-run listing exceeds GitHub's 1,000-result filtered-search cap, or any page fails, do not present partial counts as exact.
- Preserve adaptive request budgeting, activity-aware refresh, shared rate-limit controls, and cached values when upstream requests fail. Apply a repository's two displayed counts atomically; one failed listing must not replace either value with a partial count or zero.
- Cached counts from previous CheckSuite/workflow-run samplers must be migrated by forcing a v4 exact-job probe. Version 4 invalidates all earlier sampled-count caches, including intermediate caches incorrectly marked as exact. Never silently treat a stale sampled cache as exact.
- Before changing GitHub API behavior, read `README.md` and `docs/API_BUDGET_AND_ADAPTIVE_REFRESH.md`, then update the relevant tests and documentation.
- Authentication remains delegated to `gh auth token`; do not store credentials or introduce a GitHub App private key/token flow without explicit product need.

## Gateway installation

The canonical read-only task policy and workflow are in `.github/agent-policy.json` and `.github/workflows/agent-task.yml`. The operator-selected central Gateway is configured in `.github/agent-gateway.json`; its target routing and security contract is documented in `.github/agent-capabilities.md`.

GitHub operation routing: `.github/agent-capabilities.md`.
Bootstrap Agent Skills: `.agents/skills/README.md`.
