# Human-centered repository monitor

## Product purpose

gh-fleet is a small, read-only terminal monitor for a developer operating many GitHub repositories. The home view is one compact repository-health table, limited to repositories pushed within the last seven days and sorted newest push first.

The home screen stays focused on this table. Other operational views remain separately navigable; they are not appended as extra panels to the home screen.

## Home table contract

The table contains exactly eight columns:

| Column | Meaning and source |
| --- | --- |
| Repository | Repository identity and GitHub link |
| Push age | Repository `pushedAt`; newest push first, highlighted green within 30 minutes |
| Finished | Age and conclusion of the latest completed GitHub Actions run on the exact default branch |
| Running | Exact count of job records with status `in_progress` |
| Queued | Exact count of job records with status `queued` or `waiting` |
| Branches | Exact remote branch count from the GraphQL refs connection's `totalCount` |
| Issues | Open issue count from repository discovery |
| PRs | Open pull request count from repository discovery |

Finished is independent of Running/Queued and uses the latest completed default-branch run. If that lookup fails, preserve the last successful Finished value and expose the diagnostic. Running and Queued are individual jobs from the latest attempt of active/queued workflow runs, not workflow-run counts. The monitor enumerates all matching workflow runs and paginates their job lists. It never infers job counts from sampled CheckSuites, branch refs, or recent commits.

## Trust and failure states

- Finished shows the age and conclusion of the latest completed default-branch run; if no completed run is known or the lookup has never succeeded, show it as unavailable rather than infer success.
- Positive Running and Queued values are exact job counts; a known zero is shown as a muted `-` in the compact table.
- Known zero Branches, Issues, and PRs values are shown as `0`.
- Unknown or unavailable values use a muted `-`; they are never presented as zero, `?`, `ERR`, or a lower-bound `≥` value.
- A failed refresh keeps the last successful exact snapshot visible while it remains within its freshness window.
- If the workflow-run result set is truncated at GitHub's 1,000-result cap, affected job counts are shown as `-`, never as partial totals.
- Summary totals are shown only when every contributing repository has a complete value; otherwise the total is `-`.
- A partial set of status responses is never applied as a complete count snapshot.

## Refresh and resource policy

- Repository discovery is one GraphQL page per up to 50 repositories.
- The discovery query returns repository identity, visibility, latest push time, exact branch count, open issue count, open pull request count, workflow-file presence, and default branch.
- Each CI-enabled repository lists workflow runs in `in_progress`, `queued`, and `waiting` states, then lists the latest-attempt jobs for every returned run.
- A separate `status=completed` query scoped to the exact default branch (`per_page=100`, `page=1`) refreshes Finished and is not included in Running/Queued counts.
- Job lists use pages of 100 and are fully paginated.
- Up to 50 repositories can be admitted per refresh.
- Four workers share a four-request global concurrency limit and a 100 ms request-start interval.
- Active CI repositories are polled every three minutes; recently active repositories use longer intervals; dormant repositories are polled weekly.
- The client respects primary and secondary rate limits and does not automatically retry failed requests.
- GitHub's filtered workflow-run endpoint is capped at 1,000 results; the monitor fails closed if a repository exceeds that cap.

## Interaction

Preserve the compact terminal color palette, private-repository distinction, selected-row styling, reduced-motion behavior, and keyboard shortcuts. Navigation is local and network-silent. `Space` refreshes the monitor. Opening a repository navigates to its GitHub page.
