# Human-centered repository monitor

## Product purpose

gh-fleet is a small, read-only terminal monitor for a developer operating many GitHub repositories. The first screen answers only three questions:

1. Which repository is this?
2. When was it last pushed?
3. How many GitHub Actions workflow runs are running or waiting to start?

## Single-screen contract

The table contains exactly four columns:

| Column | Source |
| --- | --- |
| Repository | Repository discovery |
| Push age | Repository `pushedAt` |
| Running | Exact Actions run count with status `in_progress` |
| Queued | Exact sum of `queued`, `pending`, `waiting`, and `requested` workflow-run counts |

Counts are workflow runs, not individual jobs. They come from filtered Actions API `total_count` values, never from a bounded sample of branch refs, commits, or CheckSuites.

## Trust and failure states

- A numeric value is shown only after a successful exact count response.
- A repository with no workflow files is shown as exact zero.
- Permission errors, disabled Actions, network failures, and rate limits preserve the last successful count.
- A repository with no successful count is shown as unknown, never as zero.
- Old sampled cache entries are forced through a one-time exact-count refresh before being trusted.
- A partial set of status responses is never applied as a complete count snapshot.

## Refresh and resource policy

- Repository discovery is one GraphQL page per up to 50 repositories.
- Each repository with workflows is counted using five status-filtered Actions requests with `per_page=1`; only `total_count` is read.
- Up to 50 repositories can be admitted per refresh.
- Four workers share a four-request global concurrency limit and a 100 ms request-start interval.
- Active CI repositories are polled every three minutes; recently active repositories use longer intervals; dormant repositories are polled weekly.
- The client respects primary and secondary rate limits and does not automatically retry failed requests.

## Interaction

Preserve the compact terminal color palette, private-repository distinction, selected-row styling, reduced-motion behavior, and keyboard shortcuts. Navigation is local and network-silent. `Space` refreshes the monitor. Opening a repository navigates to its GitHub page.
