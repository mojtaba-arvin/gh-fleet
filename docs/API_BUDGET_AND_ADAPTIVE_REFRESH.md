# Repository monitor: exact Actions job counts and API budget

## Display contract

The home table displays only repositories pushed within the last seven days, sorted newest push first, with exactly eight columns: Repository, Push age, Finished, Running, Queued, Branches, Issues, and PRs. Finished is the age of the latest completed GitHub Actions run on the exact default branch, colored by its conclusion and independent of Running/Queued job counts.

- **Running** is the exact number of job records whose status is `in_progress`.
- **Queued** is the exact number of job records whose status is `queued` or `waiting`.
- These are individual GitHub Actions jobs, not workflow-run counts; jobs are read from the latest attempt of each active workflow run.
- **Branches** is the exact remote-ref count; **Issues** and **PRs** are open-item counts from the same GraphQL discovery query.
- A repository without workflow files has exact zero Actions counts; the compact Running/Queued cells render known zero as a muted `-`.
- Unknown or unavailable values render as a muted `-`; known zero Branches, Issues, and PRs render as `0`.
- Issue and PR cells retain the last successful exact snapshot during API outages, even when it is old; the header changes to `STALE · CACHED DATA` so stale values are not mistaken for a fresh read. If no trustworthy snapshot has ever existed, the cell is `-`.
- Incomplete pagination or GitHub's 1,000-run cap never produces a partial count or a `≥` value; affected cells and any incomplete summary total render as `-`.
- The table never renders `?` or `ERR` for unknown counts and never converts unknown data to zero.

## Why the CheckSuite sampler was replaced

The former GraphQL sampler inspected only a small set of CheckSuites on the default branch and recent commits on up to ten branch refs. That sample could miss active runs on older commits, additional branches, or busy repositories. It also counted workflow runs rather than individual jobs. It could not support the requested fleet job monitor.

The new path enumerates active workflow runs, then reads each run's latest-attempt jobs and counts job-level statuses. A separate, default-branch-only completed-run query refreshes FINISHED; completed workflow runs are never treated as jobs.

## Request plan

- Discovery: one GraphQL request per page of up to 50 repositories.
- Discovery fields: repository identity, visibility, latest push time, exact remote branch count (the `refs` connection's `totalCount`), open issue count, open pull request count, workflow-file presence, and default branch. Branch, issue, and PR totals are returned in the same paginated discovery query; no per-repository branch/issue/PR list request is needed.
- Repositories without workflow files require no Actions requests.
- Each CI-enabled repository uses three filtered workflow-run listings for `in_progress`, `queued`, and `waiting`, with `per_page=100`, plus one completed-run listing scoped to its exact default branch for FINISHED (`status=completed`, `branch=<default>`, `per_page=100`, `page=1`).
- Each returned workflow run uses the jobs endpoint with `filter=latest` and `per_page=100`. Job pages are fetched until the endpoint's `total_count` is fully covered.
- Only job records with status `in_progress` are counted as Running; `queued` and `waiting` are counted as Queued.
- GitHub caps status-filtered workflow-run searches at 1,000 results. If a repository exceeds that cap, the snapshot fails closed and preserves the previous values rather than presenting a partial count.
- Only repositories with a push timestamp in the last seven days are eligible for Actions probes; older or undated repositories are skipped before REST requests. The shared scheduler admits up to 50 eligible repositories per fleet refresh.
- Four repository workers share the API client's global maximum of four concurrent requests and 100 ms minimum request-start spacing.

A fleet with 30 CI-enabled repositories and no active workflow runs uses 120 Actions requests for the initial exact snapshot: three active-state listings and one bounded FINISHED listing per repository. Each active workflow run adds one jobs-list request per 100-job page. The monitor does not download logs, artifacts, or job details beyond status.

## Adaptive refresh

| Evidence | Earliest next probe |
| --- | ---: |
| Push timestamp changed | Immediately |
| Known running or queued job | 3 minutes |
| Recent completed CI activity (within 24 hours) | 15 minutes |
| Last push within 3 days | 5 minutes |
| Last push within 7 days (but more than 3 days) | 1 hour |
| Older than 7 days or no push timestamp | Not probed |

The first exact-job probe is forced for cached repositories using the old sampled-count method, but only when their latest push is within the last seven days. Repositories outside that window are not probed. The cache stores `actions_count_version=4` after a successful exact job snapshot. Version 4 deliberately invalidates every earlier sampled-count cache, including caches that were incorrectly stamped by an intermediate build. Repositories without workflow files are also marked version 4 because their zero counts are exact.

## Narrow HTTP allowlist

All requests use one shared authenticated HTTP client.

- GraphQL: POST only to the exact `https://api.github.com/graphql` URL, for repository discovery.
- Active workflow runs: GET only to `/repos/{owner}/{repo}/actions/runs`, with status `in_progress`, `queued`, or `waiting`, `per_page=100`, and a positive page number.
- FINISHED: GET only to the same workflow-runs path with `status=completed`, exactly one non-empty `branch` equal to the repository's default branch, `per_page=100`, and `page=1`. This query is used only for the FINISHED signal and never contributes to Running/Queued counts.
- Workflow jobs: GET only to `/repos/{owner}/{repo}/actions/runs/{run_id}/jobs`, with `filter=latest`, `per_page=100`, and a positive page number.
- Other GitHub REST paths, hosts, methods, query parameters, and arbitrary endpoints are rejected.
- No write-capable Actions permission is requested or used.

## Rate limits and failure behavior

- Maximum four concurrent HTTP requests across the process.
- At least 100 ms between request starts.
- No automatic retries for transport errors, 5xx, 403, or 429 responses.
- Primary rate-limit exhaustion honors `X-RateLimit-Reset`.
- Secondary rate limits honor `Retry-After`; otherwise exponential cooldown is capped at 64 minutes.
- GraphQL quota reserve stops discovery before consuming the final 100 points.
- Transient transport and upstream failures open a short circuit breaker.
- A repository's counts are applied atomically: if one workflow-run listing or job page fails, neither displayed count is overwritten with a partial value or zero. The last successful exact snapshot remains visible while fresh; if it is unavailable or too old, the cell shows a muted `-`.
- One repository's failure does not prevent other repositories in the same or later batches from refreshing; the refresh completes all eligible repositories and retains per-repository errors.
- Cached successful issue and PR values remain visible during API outages and permission failures; the header identifies stale cached data. Running/queued job counts continue to use their separate freshness window.
- `API TOTAL` is a process-session counter: every new `gh-fleet` process starts at zero and counts only requests attempted by that process. It is not persisted across launches.

## Authentication

The application obtains its token from `gh auth token --hostname github.com`; it does not store credentials or create a GitHub App. For private repositories, use a classic token with `repo` scope or a fine-grained token with `Actions: read` and repository metadata access. If an endpoint returns 403, show the permission error and keep the last successful counts; do not silently display zero.

## Deliberate scope

This monitor counts job records in the latest attempt of active/queued workflow runs. It does not count workflow runs as jobs, and it does not fetch logs or artifacts. GitHub's status-filtered workflow-run listing is capped at 1,000 results; exceeding that limit is reported as incomplete rather than misrepresented as an exact number.
