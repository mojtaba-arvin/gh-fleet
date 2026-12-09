# Human-centered repository monitor

## Product purpose

gh-fleet is a small, read-only terminal monitor for a developer operating many GitHub repositories. The first screen answers only three questions:

1. Which repository is this?
2. When was it last pushed?
3. How many GitHub Actions jobs are running or queued in that repository?

## Single-screen contract

The table contains exactly four columns:

| Column | Source |
| --- | --- |
| Repository | Repository discovery |
| Push age | Repository `pushedAt` |
| Running | Exact count of job records with status `in_progress` |
| Queued | Exact count of job records with status `queued` or `waiting` |

Counts are individual jobs from the latest attempt of active/queued workflow runs, not workflow-run counts. The monitor enumerates all matching workflow runs and paginates their job lists. It never infers job counts from sampled CheckSuites, branch refs, or recent commits.

## Trust and failure states

- A numeric value is shown only after a complete exact job snapshot.
- A repository with no workflow files is shown as exact zero.
- Permission errors, disabled Actions, rate limits, incomplete pagination, and network failures preserve the last successful count.
- A repository with no successful count is shown as unknown, never as zero.
- Old sampled cache entries are forced through a one-time exact-job refresh before being trusted.
- A partial set of status responses is never applied as a complete count snapshot.

## Refresh and resource policy

- Repository discovery is one GraphQL page per up to 50 repositories.
- Each CI-enabled repository lists workflow runs in `in_progress`, `queued`, and `waiting` states, then lists the latest-attempt jobs for every returned run.
- Job lists use pages of 100 and are fully paginated.
- Up to 50 repositories can be admitted per refresh.
- Four workers share a four-request global concurrency limit and a 100 ms request-start interval.
- Active CI repositories are polled every three minutes; recently active repositories use longer intervals; dormant repositories are polled weekly.
- The client respects primary and secondary rate limits and does not automatically retry failed requests.
- GitHub's filtered workflow-run endpoint is capped at 1,000 results; the monitor fails closed if a repository exceeds that cap.

## Interaction

Preserve the compact terminal color palette, private-repository distinction, selected-row styling, reduced-motion behavior, and keyboard shortcuts. Navigation is local and network-silent. `Space` refreshes the monitor. Opening a repository navigates to its GitHub page.
