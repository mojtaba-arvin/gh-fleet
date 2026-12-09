# Repository monitor: exact Actions counts and API budget

## Display contract

The monitor displays only repository name, latest push age, running workflow-run count, and queued workflow-run count.

- **Running** is the exact number of workflow runs whose GitHub Actions status is `in_progress`.
- **Queued** is the sum of exact counts for `queued`, `pending`, `waiting`, and `requested`.
- These are workflow-run counts, not individual job counts.
- Counts are read from the REST response `total_count`, with `per_page=1`; run records and pages are not downloaded.
- A repository without workflow files has exact zero counts.
- Permission, disabled-Actions, transport, or API failures preserve the previous successful snapshot. Unknown data is never converted to zero.

## Why the CheckSuite sampler was replaced

The former GraphQL sampler inspected only a small set of CheckSuites on the default branch and recent commits on up to ten branch refs. That sample could miss active runs on older commits, additional branches, or busy repositories. It could not support an exact fleet monitor and produced lower-bound labels even when the API contained the answer.

The Actions workflow-runs endpoint accepts a status filter and returns `total_count`. This is the authoritative count path for this dashboard.

## Request plan

- Discovery: one GraphQL request per page of up to 50 repositories.
- Discovery fields: repository identity, visibility, latest push time, workflow-file presence, and default branch.
- No second metadata-enrichment query is needed.
- Repositories without workflow files require no Actions requests.
- Each CI-enabled repository uses five GET requests, one for each status: `in_progress`, `queued`, `pending`, `waiting`, and `requested`.
- Every count request uses `per_page=1`; only `total_count` is decoded.
- The shared scheduler admits up to 50 repositories per fleet refresh.
- Four repository workers share the API client's global maximum of four concurrent requests and 100 ms minimum request-start spacing.

For a 30-repository fleet where every repository has Actions workflows, a full exact refresh uses at most 150 small Actions count requests plus the GraphQL discovery request(s). Adaptive scheduling reduces repeated calls between full/manual refreshes.

## Adaptive refresh

| Evidence | Earliest next probe |
| --- | ---: |
| Push timestamp changed | Immediately |
| Known running or queued workflow | 3 minutes |
| Recent completed CI activity (within 24 hours) | 15 minutes |
| Last push within 3 days | 5 minutes |
| Last push within 14 days | 1 hour |
| No push for more than 14 days and no recent CI activity | 7 days |

The first exact-count probe is forced for cached repositories using the old sampled-count method. The cache stores `actions_count_version=2` after a successful exact snapshot. Repositories without workflow files are also marked version 2 because their zero counts are exact.

## Narrow HTTP allowlist

All requests use one shared authenticated HTTP client.

- GraphQL: POST only to the exact `https://api.github.com/graphql` URL, for repository discovery.
- Actions counts: GET only to `https://api.github.com/repos/{owner}/{repo}/actions/runs`.
- The Actions endpoint accepts only one `status` from the five statuses above and `per_page=1`.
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
- A count snapshot is applied atomically: if one status query fails, neither running nor queued is overwritten with a partial value.
- One repository's failure does not prevent other repositories in the same batch from refreshing.
- Cached successful values remain visible during API outages and permission failures.

## Authentication

The application obtains its token from `gh auth token --hostname github.com`; it does not store credentials or create a GitHub App. For private repositories, use a classic token with `repo` scope or a fine-grained token with `Actions: read` and repository metadata access. If the endpoint returns 403, show the permission error and keep the last successful counts; do not silently display zero.

## Deliberate scope

This dashboard counts workflow runs. Counting individual jobs would require querying the jobs endpoint for each active run and is intentionally outside this monitor's four-column scope.
