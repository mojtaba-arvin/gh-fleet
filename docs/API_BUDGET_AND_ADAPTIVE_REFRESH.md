# GitHub API budget and adaptive refresh

## Design goal

gh-fleet must remain useful during slow or partially unavailable GitHub APIs without turning a failed request into a request storm. The default Overview is a cached operational snapshot, not a live poll of every workflow in every repository.

## Request plan

### Repository discovery and metadata

- Overview discovery returns up to 50 repositories per GraphQL page, push timestamps, default branch names, and actual YAML workflow files under `.github/workflows`.
- Overview metadata and scalar open issue / PR / branch totals are enriched in GraphQL batches of up to 25 repositories; only one batch is in flight.
- The Repositories, CI queue, and In Flight / Waiting views use GraphQL repository pages of 25, followed by a selective CI snapshot for repositories admitted by the shared activity-aware scheduler.
- After metadata is loaded, one separate cross-branch CI snapshot query is built only for repositories admitted by the adaptive scheduler. It samples the default branch and at most ten branch refs, with two recent commits and two suites per commit.

### Actions eligibility

Repositories without `.yml` or `.yaml` workflow files are resolved to zero running/queued workflows without a CI CheckSuite query.

For repositories with workflows, the scheduler uses evidence and elapsed time rather than polling every repository on every refresh:

| Repository evidence | Earliest next probe |
| --- | ---: |
| Push timestamp changed since last probe | Immediately |
| Known running or queued workflow | 1 minute |
| Latest completed CI run updated within 24 hours | 15 minutes |
| Last push within 3 days | 5 minutes |
| Last push within 14 days | 1 hour |
| No push for more than 14 days and no recent CI activity | 7 days |

A known-workflow repository receives one initial probe. The successful or attempted probe timestamp and push snapshot are persisted. A failed request is not retried on every keypress.

### Hard fleet budget

- At most 10 repositories receive CI probes during any fleet refresh (Overview, Repositories, CI queue, or In Flight / Waiting).
- Each admitted repository is included in a bounded GraphQL CheckSuite snapshot; the query is batched for up to ten repositories and replaces the two per-repository Actions REST count requests.
- Therefore one fleet refresh probes at most ten repositories for CI, with at most one CI GraphQL request when the configured metadata batch size is at least ten.
- Overview HEAD CheckSuite samples are capped at five per admitted repository. The Repositories / CI queue / In Flight snapshot uses five default-branch suites plus at most ten branch refs, two recent commits per branch, and two suites per commit.
- Repositories not admitted retain the last successful counts and timestamps; unknown or stale data is never rewritten as a fresh zero.

The cap is deliberately conservative. Repeated manual refreshes cannot multiply the number of repositories probed faster than the per-repository interval and fleet cap permit. The same scheduler and budget are shared by all tabs, rather than each tab maintaining its own independent Actions poller.

## Shared HTTP safety controls

All GitHub API traffic uses one shared client:

The runtime contract is GraphQL-only: the client accepts only POST to the exact `https://api.github.com/graphql` endpoint and rejects REST paths, alternate GitHub API hosts/URL variants, and GraphQL GET. Repository identity uses GraphQL node IDs (the equivalent of REST `node_id`), not numeric database IDs. CheckRun output summaries are fetched through one bounded GraphQL query only when a user opens details; full runner logs remain on GitHub and are opened in the browser without an app API request.

- Maximum four concurrent HTTP requests across all features.
- At least 100 ms between request starts.
- Persistent request counter increments only when an HTTP request is actually sent.
- No automatic retries for transport errors, 5xx, 403, or 429 responses.
- Primary rate-limit exhaustion honors `X-RateLimit-Reset`.
- Secondary rate limits honor `Retry-After` as seconds or HTTP date. If absent, exponential cooldown starts at one minute and is capped at 64 minutes.
- GraphQL responses report `rateLimit.remaining`; gh-fleet stops before consuming the final 100 points.
- GraphQL rate-limit errors open the same cooldown.
- Transport failures and upstream 5xx responses open a short circuit breaker (15–30 seconds for transport failures, 20 seconds for 5xx).

A request already in flight may finish after a cooldown is opened. Requests waiting for admission re-check the cooldown immediately before sending, so they do not consume the exhausted budget.

## Failure behavior

- Discovery failure: keep the previous repository snapshot; do not start enrichment.
- Enrichment failure: apply any completed repositories from the current batch, stop the remaining batch queue, and keep the last successful values for everything else.
- Rate-limit or transient upstream failure: do not switch to a per-repository REST fallback. A fallback that fans one failed GraphQL request into multiple REST requests makes the incident worse.
- A failed refresh is not evidence that cached values are zero or false. Preserve the cached values and expose source-level error / freshness state.
- Explicit user refresh is the only Overview trigger; the idle timer does not poll GitHub.

## Why dormant repositories are treated differently

A repository that has not been pushed to for weeks and has no recent CI run is unlikely to need minute-level CI snapshots. It receives a weekly probe at most, while recent pushes and active runs are checked sooner. A repository with no workflow files never receives a CI snapshot query. A new push or newly detected workflow file immediately makes it eligible again.

This is a freshness-versus-cost policy, not a claim that scheduled workflows cannot run without pushes. A dormant repository with known workflows is periodically rechecked, and any newly observed run moves it into the recent/active tiers.

## Acceptance tests

- No-workflow repositories produce known zero counts without Actions HTTP requests.
- Dormant repositories omit CI snapshot queries until their weekly interval.
- A new push bypasses the dormant interval.
- Active/queued repositories are not probed more often than once per minute.
- One refresh never probes more than ten repositories for GraphQL CI snapshots.
- GraphQL timeout does not trigger REST fan-out.
- Primary/secondary rate limits and GraphQL quota reserve prevent subsequent queued HTTP requests.
- 5xx and transport failures do not cause automatic retry loops.
- Last successful cached data survives failed refreshes.
