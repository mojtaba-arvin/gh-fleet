# gh-fleet UX research and interaction model

Reviewed: 2026-12-13

## Product boundary

gh-fleet is a GitHub delivery console for an operator coordinating work across many repositories. The default screen must answer, without drilling into each repository:

1. Which repositories were pushed within the last seven days, and how recently?
2. How many individual Actions jobs are running or queued in each repository?
3. How many remote branches, open issues, and open pull requests does each repository have?

Detailed workflow outcomes, PR review context, and logs remain in their dedicated views.

The dashboard reports GitHub facts. It does not infer agent lifecycle, productivity, ownership, or customer impact from workflow actors, commit authors, or activity counts. Optional local agent telemetry remains opt-in.

## External UX review

| Reference | Useful interaction pattern | Application to gh-fleet |
| --- | --- | --- |
| [lazygit guide](https://lazygit.dev/docs/guide/) and [keybindings](https://lazygit.dev/keybindings/) | Predictable keyboard navigation, direct-number shortcuts, selection, and drill-down. | Keep Tab/Shift+Tab, direct 1–4 navigation, arrows and j/k, Enter, Esc, and visible help. |
| [gh-dash usage](https://www.gh-dash.dev/getting-started/usage/) and [keybindings](https://www.gh-dash.dev/getting-started/keybindings/) | GitHub-specific facts remain attached to canonical PR/issue objects. | Keep navigation and actions attached to explicit GitHub objects and URLs. |
| [Charm Bubbles](https://github.com/charmbracelet/bubbles) | Reusable lists, filtering, pagination, viewport scrolling, and generated help. | Prefer predictable list focus and bounded rendering over custom animation or new infrastructure. |

These references inform interaction patterns; gh-fleet remains an opinionated delivery dashboard rather than a clone of another TUI.

## Decisions implemented

### 1. Overview is a compact, exact repository inventory

The default home table includes only repositories pushed within the last seven days, sorted newest push first. It has exactly eight columns:

- Repository
- Push age
- Finished
- Running
- Queued
- Branches
- Issues
- PRs

Finished is the age of the latest completed default-branch workflow run, colored by conclusion and independent of active job counts. A failed completed-run lookup preserves the last known Finished value and exposes its diagnostic. Running and Queued count individual job records from the latest attempt of active workflow runs, not workflow runs themselves. Running counts status `in_progress`; Queued counts `queued` and `waiting`. Every matching workflow-run listing and every returned job list is paginated. A repository without workflow files has exact zero Actions counts.

Known zero Running/Queued values use a muted dash in the compact table. Known zero Branches, Issues, and PRs values display as `0`. Unknown or unavailable values display as a muted `-`; they are never converted to zero, `?`, `ERR`, or a lower-bound `≥` value. If pagination is incomplete or GitHub's 1,000-result filtered workflow-run cap is reached, affected job counts remain unavailable rather than showing partial totals.

### 2. Freshness and failure behavior are part of the value

A failed refresh preserves the last successful exact snapshot while it remains within its freshness window. If no trustworthy snapshot exists, or the snapshot is too old, the cell displays a muted dash. Repository-level count updates are atomic: a failed workflow-run listing or job page cannot overwrite either count with a partial value or zero. Summary totals are shown only when every contributing value is complete.

### 3. Progressive disclosure keeps the home table light

The home view stays focused on the seven-column repository inventory. Other operational views remain separately navigable. Detailed PR review context, branch names, full workflow queues, and logs load only when requested. Repository detail contains PR titles/review decisions, workflow links, branches, and recent commit context.

### 4. GitHub-only mode stays quiet

An unused optional agent event source does not occupy a permanent line on the default screen. When a source is explicitly configured, its actual connection state and errors are shown. GitHub workflow actors are not treated as coding agents.

### 5. Navigation is discoverable

Tab/Shift+Tab switch between operational views; direct number shortcuts, arrows, j/k, Enter, Esc, and visible help support keyboard navigation. Navigation and opening a tab are local-only; GitHub data is refreshed only through the explicit refresh action.

### 6. Terminal constraints are explicit

- The seven-column contract remains consistent across supported terminal widths.
- Narrow layouts use compact rows rather than silently dropping requested metrics.
- Short terminal heights remain bounded; list content scrolls around the selected item.
- Backspace removes the final UTF-8 rune from search text so non-ASCII repository names remain valid.

## Network and refresh contract

The app is network-silent on startup, cache load, and tab navigation. Space is the explicit refresh action for the active tab.

Repository discovery uses GraphQL pages of up to 50 repositories. The discovery query returns repository identity, visibility, latest push time, exact remote branch count, open issue count, open pull request count, workflow-file presence, and default branch. Only repositories pushed within the last seven days are displayed or probed for Actions counts.

For each eligible repository with workflow files, gh-fleet lists workflow runs in `in_progress`, `queued`, and `waiting` states using 100 records per page. It also makes one bounded `status=completed` listing for the exact default branch (`branch=<default>`, `per_page=100`, `page=1`) solely to refresh Finished. It then reads each returned active run's latest-attempt jobs using `filter=latest`, also paginating 100 records per page. Counts come from actual job records, never from sampled CheckSuites or workflow-run totals.

Four repository workers share one HTTP client with a maximum of four concurrent requests and at least 100 ms between request starts. The scheduler admits up to 50 eligible repositories per fleet refresh. Adaptive probes use the latest observed evidence: changed pushes immediately; known running/queued jobs every three minutes; recent completed CI activity (within 24 hours) every 15 minutes; pushes within three days every five minutes; pushes within seven days but older than three days every hour; older or undated repositories are not probed.

GitHub caps status-filtered workflow-run searches at 1,000 results. If a repository reaches that cap, or any required run/job page fails, gh-fleet does not present a partial count as exact. The last successful exact snapshot remains visible while fresh; otherwise the cell shows a muted dash. Rate-limit handling, request spacing, quota reserve, and the circuit breaker are shared across requests. Automatic retries are disabled.

CI logs and expanded repository/PR history are fetched only after explicit selection. The dashboard does not generate GitHub requests while idle; no animation-driven polling loop is required.

## Cache controls

- **Space:** refresh the active view.
- **/**: filter repositories.
- **c:** copy the selected repository URL.
- **C:** clear the local cache and ETags only; it does not fetch.
- **?:** show help.
- **q:** quit.

A second repository snapshot refresh is not started while one is already running. The last good snapshot remains visible when refresh fails and is marked stale where the UI exposes freshness.

## Acceptance criteria

The Go test suite and CI cover:

- all seven home-table metrics and responsive terminal rendering;
- exact Running/Queued job-record semantics, including latest-attempt pagination;
- unknown, unavailable, stale, failed-refresh, truncated, and complete-zero states;
- atomic preservation of the last successful snapshot;
- incomplete aggregate totals never appearing as exact values;
- GraphQL repository discovery and the narrow Actions workflow-run/jobs HTTP allowlist;
- shared HTTP concurrency limit, request spacing, rate-limit reserve, and circuit-breaker behavior;
- startup and tab navigation making no GitHub requests;
- Unicode-safe filter backspace and bounded terminal layouts.

CI runs gofmt, go vet, Go tests, Python SDK tests, commit-identity policy self-tests, and current/release-target builds. The UX path adds no runtime dependency, daemon, database, or scheduled polling loop.

## Color and motion system

The palette is semantic, not decorative:

- **Green:** successful completion.
- **Red / rose:** failure or an actionable problem.
- **Amber:** queued, waiting, or caution.
- **Cyan / blue:** active workspace, navigation, and focus.
- **Violet:** branch and secondary context.
- Muted text: metadata and stale/unavailable context; color is never the only indication of a critical state.

Motion is a local visual cue only. It adds no network polling. Set `GH_FLEET_NO_ANIMATION=1` or `TERM=dumb` to disable it; `NO_COLOR` is respected. Text remains selectable and copyable in terminal emulators.

## Implementation boundary

The home table exposes push age as one of its seven columns; it does not add a separate recent-push panel, commit-volume chart, contributor leaderboard, or guessed agent status. The Repositories, CI queue, and In Flight / Waiting views provide progressive detail. The minimum Go version is 1.26.
