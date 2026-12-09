# Repository monitor: API budget and refresh policy

## Data displayed

The single-screen monitor displays repository name, the latest push timestamp, and sampled running/queued GitHub Actions workflow-run counts.

Running/queued values are workflow-run counts derived from GitHub GraphQL CheckSuite `workflowRun` metadata. They are not individual job-step counts. The query samples the default branch and up to ten branch refs, with a bounded recent commit/check-suite window. If GitHub reports more matching suites than the sample contains, the UI marks the count as a lower bound rather than presenting it as exact.

## Request plan

- Repository discovery uses one GraphQL request per page of up to 50 repositories.
- Discovery returns repository identity, visibility, `pushedAt`, workflow-file presence, and default-branch identity.
- No second repository-metadata request is made. The discovery response already contains the fields needed by the monitor.
- Only repositories admitted by the shared adaptive scheduler receive a CheckSuite snapshot. Each snapshot query contains at most ten repositories.
- A manual fleet refresh admits at most ten repositories for Actions enrichment. The budget is shared across all discovery batches.
- Repositories without workflow files are resolved to known zero running/queued counts without a CheckSuite request.

## Adaptive Actions eligibility

| Evidence | Earliest next probe |
| --- | ---: |
| Push timestamp changed since last probe | Immediately |
| Known running or queued workflow | 1 minute |
| Latest completed run updated within 24 hours | 15 minutes |
| Last push within 3 days | 5 minutes |
| Last push within 14 days | 1 hour |
| No push for more than 14 days and no recent CI activity | 7 days |

A new push makes a repository eligible immediately. Repositories not admitted retain their last successful counts and timestamps. Unknown or stale data is never rewritten as a fresh zero.

## Shared HTTP safety controls

All runtime GitHub API traffic uses one shared client and GraphQL POST requests to the exact `https://api.github.com/graphql` endpoint. REST paths, alternate API hosts, GraphQL GET, and automatic REST fallbacks are rejected.

- Maximum four concurrent HTTP requests across the process.
- At least 100 ms between request starts.
- No automatic retries for transport errors, 5xx, 403, or 429 responses.
- Primary rate-limit exhaustion honors `X-RateLimit-Reset`.
- Secondary rate limits honor `Retry-After`; otherwise exponential cooldown is capped at 64 minutes.
- GraphQL quota reserve stops requests before consuming the final 100 points.
- Transient transport and upstream failures open a short circuit breaker.

## Failure behavior

- Discovery failure: keep the previous repository snapshot and do not start enrichment.
- CI snapshot failure: keep last successful counts and timestamps for affected repositories; stop remaining queued CI work.
- No REST fan-out or alternate endpoint is used after a GraphQL failure.
- Cached values remain visible during API outages.
- Startup and navigation are network-silent. Pressing `Space` is the only refresh trigger.

## Intentional limits

The monitor favors predictable API use over continuously polling every repository. A manual refresh probes at most ten repositories for Actions state; other repositories retain cached values until their adaptive interval makes them eligible. Workflow-run counts are sampled CheckSuite counts, not a complete count of individual jobs.

