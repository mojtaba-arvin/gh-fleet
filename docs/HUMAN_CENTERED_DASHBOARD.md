# Human-centered operations dashboard

## Design brief

gh-fleet is used by a human operator who coordinates delivery across many repositories and coding-agent runs. The default screen must reduce the time between opening the dashboard and knowing what deserves attention. It is not a contribution chart, productivity scoreboard, or a terminal replica of GitHub's repository list.

The primary operator questions are:

1. What needs a human decision or intervention now?
2. What is progressing, and what is waiting on CI or review?
3. Which repository, pull request, and workflow are involved?
4. What is the next useful action, and where can I perform it?
5. How fresh and trustworthy is the information?

## Design principles

### 1. Action before activity

The first screen is an exception-oriented command center. It places concrete intervention items before historical activity. Every attention item must include:
- a specific object (repository, PR, or workflow run);
- an observable reason (not an inferred diagnosis);
- age / last-update context;
- a suggested next action;
- a direct GitHub destination where available.

Do not elevate an item merely because it has many commits, contributors, branches, or lines changed.

### 2. Evidence and uncertainty are visible

Every status belongs to one of three evidence classes:
- **GitHub fact:** PR review decision, requested reviewer, workflow state/conclusion, timestamps, branch and repository metadata.
- **Agent-reported fact:** only a future event received from a configured runner/orchestrator.
- **Derived hint:** a threshold-based cue such as "queued for 18m" or "no activity for 4d".

Derived hints must be phrased as observations, not diagnoses. "Running for 52m" is valid; "agent is stuck" is not. A workflow trigger actor is not the task owner. A commit author is not proof of a human or agent identity.

When no agent event source is configured or the spool cannot be read, show **Agent runtime: not connected** or **source unavailable** and explicitly state that the dashboard is showing GitHub signals only. Do not show zero agents or invent agent states. With a valid source, show counts and states only from runner-reported events.

### 3. Optimize for human decisions, not individual surveillance

Do not rank people or agent-like GitHub accounts by commits, PR counts, activity, or utilization. Those measures are easy to game and do not represent productivity. Actor attribution is diagnostic context only and is never labelled as agent workload without explicit telemetry.

The overview uses delivery state: open work, review state, CI state, failures, and data freshness. Historical commit volume remains secondary and may be inspected in repository context.

### 4. Progressive disclosure

The information architecture is deliberately small:

1. **Overview** — needs attention, in-flight work, review/CI waiting, freshness.
2. **Repositories** — portfolio-level status and current work per repository.
3. **CI queue** — queued, running, and recent failed workflow runs with log access.
4. **Repository detail** — open PRs, recent CI, branches, and links, loaded/scoped on demand.
5. **GitHub identities** — optional diagnostic view; labels explicitly say "observed commit authors" and "workflow trigger actors", never "agents".
6. **Agent runtime (optional)** — runner-reported task lifecycle, displayed separately from GitHub facts; no agent ranking or control actions.

A screen should not show all metrics and all underlying events simultaneously.

## Default overview layout

The first screen is an operational repository inventory, not a chart or a second queue view. Every visible repository row must make the following facts readable without opening another tab:

1. Repository name.
2. Exact count of GitHub Actions workflow runs currently `in_progress`.
3. Exact count of workflow runs currently `queued`.
4. The latest workflow run's state/conclusion and age.
5. Exact open issue count.
6. Exact branch count.
7. Exact open pull-request count.

Failed latest runs appear first, followed by repositories with running CI, queued CI, incomplete data, and then the remaining repositories. This ordering is a navigation aid, not a health score. Do not rank people or infer productivity from these counts.

### Summary strip

Show fleet totals for repositories, repositories with at least one currently running workflow (`R-REPOS`), repositories with at least one queued workflow (`Q-REPOS`), open issues, branches, and open PRs. Do not sum per-repository workflow counts into a fleet concurrency figure: the Overview summary reports active repository counts, while each repository row shows its exact all-branch RUNNING and QUEUED workflow run counts. Label the summary metrics explicitly so they cannot be confused with row-level run counts. Each total must distinguish complete data from partial data:
- exact totals are plain numbers;
- partial totals are prefixed with `≥`;
- totals with no known values are shown as `?`.

A missing request, permission failure, or stale cache must never be rendered as zero.

### Repository table

At terminal widths of 94 columns and above, show one row per repository with columns for repository, last push, running, queued, last CI, issues, branches, and PRs. Render workflow counts as labeled values (for example, `8 RUNNING` and `4 QUEUED`) with vertical separators. Use orange for RUNNING, purple for QUEUED, green for LAST PUSH up to 30 minutes, red for LAST PUSH over 30 minutes through 7 days, and gray after 7 days. Private repository names are gray. A public repository name is orange when its last push is over 30 minutes and no more than 7 days old and both known workflow counts are zero. Zero RUNNING and QUEUED counts are shown as `-`; zero ISSUES and PR are red; positive PR is orange; exactly one BRANCH is green and more than one is red. At narrower widths, use two compact lines per repository so all seven signals remain visible; do not silently truncate the rightmost columns.

The latest CI cell shows the latest workflow's actual status or conclusion and its age. Examples include `FAILURE 2h`, `SUCCESS 15m`, `IN_PROGRESS 4m`, `QUEUED 1m`, and `NO RUN`. Last-known values are shown without a trailing marker. A value that was never fetched is shown as `?` or `UNAVAILABLE`, never as zero.

### Data and freshness

The Overview uses lightweight GraphQL discovery pages of up to 50 repositories to obtain repository identity, visibility, push timestamps, workflow-file presence, and default-branch identity. A separate metadata query enriches scalar open issue/PR/branch totals in batches of up to 25; neither discovery nor metadata enrichment requests CheckSuites.

GitHub Actions has no cross-repository workflow-run endpoint, so per-repository status counts are expensive and must be scheduled selectively. The fleet metadata queries identify actual `.yml` / `.yaml` files in `.github/workflows`; repositories without workflow files are resolved to zero without calling the Actions API. The Overview, Repositories, CI queue, and In Flight / Waiting tabs share one scheduler and one Actions request budget. For repositories with CI, the scheduler uses the following adaptive policy:

- A changed push is eligible immediately.
- Repositories with a known running or queued workflow are probed no more than once per minute.
- A recent completed CI run is rechecked no more than every 15 minutes.
- A repository pushed within three days is rechecked every five minutes; within 14 days, every hour.
- A repository with no push for more than 14 days and no recent CI activity is checked at most weekly.
- The first probe for a repository with known workflows is performed once; subsequent probes follow the activity tiers above.

A single fleet refresh from any tab can probe at most ten repositories for CI. Those repositories receive one bounded GraphQL snapshot containing up to five default-branch CheckSuites and up to ten branch refs, two recent commits per branch, and two CheckSuites per commit. Running/queued values are derived from this sample and deduplicated by workflow-run ID. If a nested connection is truncated, counts are explicitly lower bounds (`≥n`), not exact totals. A repository that is dormant or beyond the per-refresh budget retains its last successful CI snapshot and freshness timestamp; it is not represented as a new zero.

GraphQL metadata enrichment batches contain up to 25 repositories and run one at a time. CI snapshots are separate follow-up GraphQL queries and are scheduled only for admitted repositories. The shared HTTP client allows at most four concurrent requests and spaces request starts by at least 100 ms. It observes GraphQL's remaining quota and stops before the final 100 points. Primary and secondary rate limits honor reset / `Retry-After`; secondary limits without a retry hint use exponential cooldown. Transport failures and upstream 5xx responses open a circuit breaker. Requests are not automatically retried: retries during a quota or upstream incident amplify load.

A failed discovery or batch stops the remaining Overview queue. The last successful cached values remain visible with a source-level error/freshness indicator. There is deliberately no REST fan-out fallback: replacing one failed GraphQL request with several requests per repository makes rate-limit incidents worse.

The main table is an inventory of current delivery state. Detailed PR review context, branch names, full workflow queues, and logs remain in their dedicated views and load only when requested. Optional agent telemetry is shown only when configured; GitHub workflow actors are not treated as coding agents.

### Repositories view

Repository detail shows PR titles and review decisions, workflow links, branches, and recent commit context. Keep verbose history and branch diagnostics out of the first screen.

### CI queue

Include queued, running, and recent failed runs. Show workflow, repository, branch, event/PR context when available, trigger actor (as trigger actor only), queue/run age, and a direct log action. Keep successful historical runs out of the urgent queue unless the operator explicitly asks for history.

## State and attention rules

- A failed workflow is an attention item only while it is recent (initially 24 hours); show the run URL and logs.
- A queued workflow becomes a follow-up item after 15 minutes. This is a queue-age threshold, not a stuck diagnosis.
- A running workflow becomes a follow-up item after 45 minutes. Phrase it as "running for …; inspect if unexpected".
- A PR with `CHANGES_REQUESTED` is an attention item.
- A PR with `REVIEW_REQUIRED` and no requested reviewer is labelled "reviewer not requested"; it is not silently assigned to a person.
- When more than the latest ten open PRs exist, an explicit "PR sample" attention cue warns that other review states have not been loaded.
- A PR with a requested reviewer is shown as awaiting review. After 72 hours without an update, show a follow-up cue; do not call it overdue unless an SLA is explicitly configured.
- A PR with a reported dirty/conflicting merge state is surfaced for inspection.
- Draft PRs are not treated as review-ready work.
- Missing, partial, stale, or unavailable data is shown as unknown/incomplete, not as zero or healthy.

Thresholds are centralized constants and have unit tests. Agent stale detection uses max(three declared heartbeat intervals, 60 seconds); stale is a freshness overlay, not a lifecycle state.

## Interaction model

- `Tab` / `Shift+Tab`: Overview, Repositories, CI queue.
- `↑` / `↓` or `j` / `k`: move within the current list.
- `Enter`: open selected PR/repository/run context; on a run, open logs.
- `l`: open selected workflow logs.
- `o`: open the selected GitHub page.
- `/`: filter repositories.
- `r`: refresh.
- `Esc`: leave detail/filter.
- `?`: help; `q`: quit.

The selected row must be visually obvious. The footer shows only actions relevant to the current view. No keyboard shortcut may imply agent control in a GitHub-only mode.

## Responsive and visual behavior

- A useful one-column layout must work at 80 columns; below that, preserve labels and status while progressively hiding secondary metadata.
- Use concise plain-language labels, aligned columns, whitespace, and restrained separators.
- Color reinforces text labels; color is never the only status channel.
- In the repository inventory, orange denotes running work or an idle public repository whose last push is 30 minutes to 7 days old; purple denotes queued work; green denotes a last push within 30 minutes or exactly one branch; red denotes a last push older than 30 minutes through 7 days, zero issues/PRs, or more than one branch; gray denotes private repository names and last pushes older than 7 days.
- No large decorative charts or ASCII art on the overview.
- Animations are not part of the first human-centered redesign. Essential content is static and immediately readable. If transition feedback is added later, it must be brief, visible-only, and disabled by `NO_COLOR` / non-interactive output.
- Do not run a one-second animation/render timer while idle. Refresh scheduling should follow data-source cadence.

## Data, performance, and security

- Keep network, file I/O, and process execution out of Bubble Tea `Update` and `View`.
- Keep rendering deterministic and cheap; derive attention summaries when source data changes or in small pure helpers.
- Fetch repository/PR summaries first. Load logs and expanded details only on demand.
- Bound concurrent GitHub requests and retain cached data during errors.
- Distinguish last successful refresh for repository metadata and Actions; never imply a failed refresh is fresh.
- Cache only operational metadata, with owner-only permissions. Never cache credentials, prompts, model outputs, raw tool arguments, environment variables, or secrets.
- Bound summary text and sanitize terminal control characters.

## Metrics policy

DORA metrics require deployment and production-outcome data. GitHub commit and Actions activity alone is insufficient to calculate deployment frequency, change lead time to production, change failure rate, failed-deployment recovery time, or deployment rework rate. Do not label proxies as DORA metrics.

The SPACE research warns against reducing developer productivity to a single activity measure. gh-fleet therefore does not present per-person commit/PR counts as productivity measures. It focuses on flow, handoffs, delivery state, and actionable blockers.

## Acceptance criteria

- A first-time operator can identify attention items and next actions without opening the actor matrix or reading a chart.
- The first page has no contribution histogram, commit leaderboard, or per-person activity ranking.
- Agent state is explicitly "not connected" until backed by runner telemetry.
- CI and PR statuses identify their GitHub evidence and link to the underlying object.
- Threshold-based waiting/long-running cues are described as hints, not failures.
- A narrow terminal shows the same priorities in a stacked layout.
- Cached data and freshness are visible during API errors.
- Idle rendering does not require a one-second tick or continuous animation.
- Automated tests cover attention classification, prioritization, thresholds, and responsive view content.
