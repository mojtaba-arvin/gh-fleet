# Operations dashboard design

## Product objective

gh-fleet is a human-facing delivery operations console across GitHub repositories, pull requests, and CI pipelines. Its default home view is a compact, trustworthy repository inventory: which repositories changed recently, how fresh that activity is, and the exact running/queued job and open-work counts. Separate operational views provide deeper review, CI, repository, and optional agent-lifecycle context.

The home view is not a contribution graph or productivity leaderboard. Historical activity is secondary, and every displayed status must preserve the distinction between observed facts and derived inspection cues.

## Evidence model

Every displayed status belongs to one of three evidence classes:

| Evidence class | Examples | What it proves |
| --- | --- | --- |
| GitHub-observed | Repository push, open PR, review decision, requested reviewer, Actions run | GitHub recorded the fact or state |
| Orchestrator-reported | Agent started, heartbeat, waiting for CI, completed | A configured runner reported the lifecycle event |
| Derived hint | Queued for 18m, running for 52m, stale heartbeat | gh-fleet calculated a cue from explicit inputs |

Never infer that an agent is live from a commit author, branch name, open PR, or Actions trigger actor. A running workflow does not prove an external agent is waiting for CI. Render a missing agent source as **Agent runtime: NOT CONNECTED**, not as zero agents, idle, or healthy.

Derived thresholds are inspection prompts rather than diagnoses. For example, "queued for 18m" is supported; "CI is stuck" is not. Thresholds are not SLAs unless an operator explicitly configures them.

## Information architecture

### 1. Overview (default)

The home page is a compact repository table, limited to repositories pushed within the last seven days and sorted newest push first. It contains exactly eight columns: Repository, Push age, Finished, Running, Queued, Branches, Issues, and PRs. Finished is the age/conclusion of the latest completed default-branch Actions run and is independent of Running/Queued.

- Finished shows the latest completed default-branch Actions run age and conclusion; failed lookups preserve the last successful value.
- Running counts actual latest-attempt job records with status `in_progress`.
- Queued counts actual latest-attempt job records with status `queued` or `waiting`.
- Branches is the exact remote-ref count; Issues and PRs are open-item counts.
- Known zero Running/Queued values use a muted dash; known zero Branches/Issues/PRs values display as `0`.
- Unknown or unavailable values display as a muted dash. Incomplete pagination and GitHub's 1,000-result workflow-run cap never produce partial counts presented as exact.
- Failed refreshes retain the last successful exact snapshot while it remains fresh; otherwise the cell remains unavailable.

The home view stays focused on this table. Attention, in-flight/waiting, repository detail, and CI queue/log context remain in their separately navigable views. Do not put commit counts, contributor totals, actor matrices, or charts in the home table. Do not rank people, agents, or repositories by raw activity.

### 2. Attention classification

The current implementation uses these initial rules:

| Priority | Signal | Rule | Operator cue |
| --- | --- | --- | --- |
| 1 | CI failed | Failed workflow updated within 24h | Inspect failed run/logs |
| 2 | Changes requested | Non-draft PR decision is CHANGES_REQUESTED | Review feedback |
| 3 | Merge conflict | Non-draft PR merge state is DIRTY | Inspect branch conflicts |
| 4 | Reviewer not requested | Non-draft PR decision is REVIEW_REQUIRED, no requested reviewer | Choose a reviewer |
| 5 | CI queued | Queue age >= 15m | Check runner queue |
| 6 | CI running | Run age >= 45m | Inspect if unexpected |
| 7 | Review follow-up | Review requested, no update for >= 72h | Follow up with reviewer |

A draft PR is not treated as review-ready. A requested reviewer is not treated as a completed review. When more than the latest ten open PRs exist, the attention queue includes an explicit sample-coverage warning; review states for additional PRs remain unknown until inspected on GitHub. An approved PR is not an attention item. Old failures outside the 24h window are not in the urgent list.

The duration thresholds do not prove work is stuck. The UI should describe the observable fact and the suggested next check. If data is missing, do not synthesize a healthy value or zero age.

### 3. Repository portfolio and detail

The portfolio has one row per repository and is sorted by operational need, not popularity or commit volume. It shows:
- a plain-language state (attention, CI running, CI queued, in review, open PRs, open issues, quiet, or no open work);
- repository name;
- open PR and issue counts;
- last push age;
- latest CI signal.

Selecting a repository opens detail with the ten most recently updated open PRs, review decisions, requested reviewers, branch context, and current/recent failed CI runs. The total open PR count remains complete; the UI marks when the ten-item detail sample is truncated.

### 4. CI queue

Show running, queued, and recent failed workflow runs. Include workflow, repository, branch, trigger actor, state, update/queue age, and direct log access. The trigger actor is labelled as such; it is not treated as task owner or agent identity. Successful historical runs are not mixed into the urgent queue.

### 5. GitHub identity diagnostic

The optional diagnostic view groups observed commit authors and Actions trigger actors. It is not an agent list, team performance report, or productivity measure. It must keep the source distinction visible and must not imply that GitHub usernames represent people or autonomous agents.

The default overview does not load 30-day commit histories or branch activity samples. The diagnostic loads this data only when explicitly opened.

## Interaction model

- `Tab` / `Shift+Tab`: switch operational views.
- `↑` / `↓` or `j` / `k`: navigate the selected queue/list.
- `Enter`: open selected attention destination, repository detail, or CI logs depending on the current view.
- `o`: open the selected GitHub destination in a browser.
- `l`: open selected workflow logs.
- `a`: open optional observed-identity diagnostic.
- `/`: filter repositories.
- `Space`: refresh the active view.
- `c`: copy the selected repository URL.
- `C`: clear the local cache and ETags without fetching.
- `Esc`: leave detail/filter.
- `?`: help; `q`: quit.

The footer should show shortcuts relevant to the current view. No GitHub-only control should imply that gh-fleet can pause/resume or otherwise control an external agent.

## Visual and responsive behavior

- Prefer a clear type hierarchy, aligned data, concise status labels, and restrained separators.
- Red indicates explicit failure or conflict; amber indicates waiting or follow-up; cyan/blue indicates current activity; green indicates a confirmed clear state.
- Color reinforces text labels; it is never the only representation of state.
- At wide widths, the overview places attention and in-flight queues side by side. At narrower widths it stacks them while preserving the same priority order.
- At least 80 columns is recommended; the application supports a focused layout down to 40 columns.
- The first redesign intentionally has no decorative animation. Essential state is static, always readable, and not hidden behind motion. Refresh scheduling is not an animation loop.

## Resource and API budget

- Network, filesystem, and process work stay outside Bubble Tea `Update` and `View`.
- Repository discovery uses GraphQL pages of up to 50 repositories. The discovery query returns repository identity, visibility, latest push time, exact remote branch count, open issue count, open pull request count, workflow-file presence, and default branch.
- Only repositories pushed within the last seven days are displayed or probed for Actions counts. Older or undated repositories are skipped before Actions requests.
- Each eligible repository with workflow files uses three filtered workflow-run listings: `in_progress`, `queued`, and `waiting`, with `per_page=100`, plus one bounded `status=completed` listing scoped to its exact default branch for Finished (`per_page=100`, `page=1`). Every returned active run uses the latest-attempt jobs endpoint with `filter=latest` and `per_page=100`; all required pages are fetched.
- Running and Queued count actual job records, not workflow runs or CheckSuites. If a workflow-run listing reaches GitHub's 1,000-result cap, or a required page fails, affected counts are unavailable rather than partial.
- The scheduler admits up to 50 eligible repositories per fleet refresh. Four workers share one HTTP client, with a maximum of four concurrent requests and at least 100 ms between request starts.
- Adaptive refresh uses observed activity: changed pushes immediately; known running/queued jobs every three minutes; recent completed CI activity (within 24 hours) every 15 minutes; pushes within three days every five minutes; pushes within seven days but older than three days every hour; older or undated repositories are not probed.
- The client respects primary and secondary rate limits, reserves the final 100 GraphQL points, and opens a short circuit breaker on transient transport/upstream failures. Automatic retries are disabled.
- A repository's displayed job counts are applied atomically. Failed refreshes retain the last successful exact snapshot while fresh; otherwise affected cells and incomplete summary totals render as a muted dash.
- CI logs, expanded repository/PR detail, and history are fetched only after explicit selection. The home table does not trigger per-repository detail fan-out.
- The dashboard does not generate GitHub requests while idle; no one-second idle animation tick is required.
- Preserve cached content during transient failures, expose stale/error state, and fetch expanded details only on demand.

## Agent lifecycle integration (optional local source)

GitHub is not an agent runtime. gh-fleet now accepts an opt-in local JSONL event spool via `--agent-events PATH` or `GH_FLEET_AGENT_EVENTS`. The reader is read-only, incremental, bounded, and runs in a Bubble Tea command. The lifecycle reducer validates and deduplicates events, enforces sequence/terminal-state rules, and derives stale status from the declared heartbeat interval. Implementation limits and acceptance criteria are in [Agent runtime implementation](AGENT_RUNTIME_IMPLEMENTATION.md); the provider-neutral event schema and privacy boundaries are in [Agent telemetry](AGENT_TELEMETRY.md).

When that source is connected, the UI displays explicit starting/working/waiting task state in the in-flight queue and blocked/failed/stale tasks in Needs attention, separately from GitHub state. Stable `agent_id` and `task_id` identify work; workflow runs and PRs are correlated only through explicit IDs or trusted adapter evidence. Repository and branch alone may suggest a possible match but must not silently confirm it.

Never collect prompts, model reasoning, full model outputs, raw tool inputs/results, secrets, environment variables, or credentials. A heartbeat means liveness, not progress. Stale is a freshness overlay, not a lifecycle state, and must not become failed automatically.

The TUI is not a public webhook server. The implemented v1 reads a local, owner-only JSONL spool. A loopback-authenticated receiver or remote relay remains out of scope until a real multi-host requirement justifies the operational and security cost.

## Metrics policy

Commit counts, PR counts, branch counts, and workflow trigger activity are diagnostic signals. They are not measures of effort, complexity, quality, or individual productivity. A large merge commit and a one-line fix are each a commit; raw activity is easy to misinterpret and game.

Do not build per-person utilization or activity rankings from GitHub metadata. The overview prioritizes delivery flow, review handoffs, CI failures, and concrete operator decisions.

DORA measures require production deployment and outcome events. GitHub commit and CI data alone cannot establish deployment frequency, change lead time to production, change failure rate, failed-deployment recovery time, or deployment rework rate. Do not label GitHub-only proxies as DORA metrics.

## Acceptance criteria

- A first-time operator can find attention items and their next actions without opening an actor matrix or reading activity charts.
- The overview contains no contribution calendar, commit leaderboard, or per-person productivity ranking.
- Agent state is explicitly not connected until a readable runner telemetry source is configured.
- PR and CI items link to the GitHub object that supports their displayed state.
- Threshold cues state observable facts and do not diagnose stalled work.
- 80-column layout stacks cleanly and keeps the same priorities; 40-column minimum remains usable.
- Cached data and freshness/error state remain visible during API failures.
- No network or filesystem operation blocks the UI event loop.
- Idle mode has no animation-driven redraw loop.
- History and logs are loaded only when the operator requests them.
- Sensitive agent content and credentials are excluded by default.
