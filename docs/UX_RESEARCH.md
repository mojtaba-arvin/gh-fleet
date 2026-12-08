# gh-fleet UX research and interaction model

Reviewed: 2026-12-08

## Product boundary

gh-fleet is a GitHub delivery console for an operator coordinating work across many repositories. The default screen must answer, without drilling into each repository:

1. Which repositories have running or queued CI?
2. What happened in the latest CI run for each repository?
3. Where is open work accumulating: issues, branches, and pull requests?

The dashboard reports GitHub facts. It does not infer agent lifecycle, productivity, ownership, or customer impact from workflow actors, commit authors, or activity counts. Optional local agent telemetry remains opt-in.

## External UX review

| Reference | Useful interaction pattern | Application to gh-fleet |
| --- | --- | --- |
| [lazygit guide](https://lazygit.dev/docs/guide/) and [keybindings](https://lazygit.dev/keybindings/) | Predictable keyboard navigation, direct-number shortcuts, selection, and drill-down. | Keep Tab/Shift+Tab, direct 1–4 navigation, arrows and j/k, Enter, Esc, and visible help. |
| [gh-dash usage](https://www.gh-dash.dev/getting-started/usage/) and [keybindings](https://www.gh-dash.dev/getting-started/keybindings/) | GitHub-specific facts remain attached to canonical PR/issue objects. | Keep navigation and actions attached to explicit GitHub objects and URLs. |
| [Charm Bubbles](https://github.com/charmbracelet/bubbles) | Reusable lists, filtering, pagination, viewport scrolling, and generated help. | Prefer predictable list focus and bounded rendering over custom animation or new infrastructure. |

These references inform interaction patterns; gh-fleet remains an opinionated delivery dashboard rather than a clone of another TUI.

## Decisions implemented

### 1. Overview is a complete repository status inventory

The first screen shows one row per repository with all requested operational signals:

- repository name;
- exact running Actions count (`in_progress`);
- exact queued Actions count (`queued`);
- latest workflow run state/conclusion and age;
- open issue count;
- branch count;
- open PR count.

Failed latest runs are prioritized first, followed by repositories with running CI, queued CI, incomplete data, and then the remaining repositories. This is an inspection order, not a health or productivity score.

The summary strip shows fleet totals for repositories, running Actions, queued Actions, open issues, branches, and open PRs. Exact totals are plain numbers, partial totals use `≥`, and totals with no known values use `?`. A failed request must never silently become zero.

At widths of 70 columns and above, the table uses one row per repository. Below that, each repository uses two compact lines so the CI state and all work counts remain visible rather than disappearing beyond the right edge.

### 2. Data freshness is part of the value

A latest-run result includes its actual status/conclusion and age. Stale cached values retain their value with a `*` marker. Unfetched or unavailable values are explicitly marked. Cached values remain visible during transient failures; a successful zero is distinct from an unknown value.

### 3. Progressive disclosure keeps the first screen light

The Overview is an inventory, not a second workflow queue. Detailed PR review context, branch names, full workflow queues, and logs remain in their dedicated views and load only when requested. Repository detail contains PR titles/review decisions, workflow links, branches, and recent commit context.

### 4. GitHub-only mode stays quiet

An unused optional agent event source does not occupy a permanent line on the default screen. When a source is explicitly configured, its actual connection state and errors are shown. GitHub workflow actors are not treated as coding agents.

### 5. Navigation is discoverable

Tab/Shift+Tab switch between Overview, Repositories, CI queue, and In Flight / Waiting. Keys 1–4 jump directly to those views. Up/Down and j/k move within the current list; Enter opens a selected GitHub object; Esc returns; ? displays help. Navigation and opening a tab are local-only.

### 6. Terminal constraints are explicit

- At 80 columns and wider, all Overview metrics appear in a single row.
- From 40 to 69 columns, compact two-line rows preserve all requested metrics.
- Below 40 columns, the dashboard asks for a wider terminal.
- Short terminal heights remain bounded; list content scrolls around the selected item.

Backspace removes the final UTF-8 rune from search text so non-ASCII repository names remain valid.

## Network and refresh contract

The app is network-silent on startup, cache load, and tab navigation. Space is the explicit refresh action for the active tab; r/R do not start network requests.

Overview uses one small GraphQL request per page of up to 100 repositories. Each node returns repository identity, visibility, pushed timestamp, and scalar total counts for open issues, open PRs, and branch refs. It does not fetch PR lists, branch lists, commit histories, or CheckSuite samples.

GitHub Actions has no cross-repository workflow-runs endpoint. For each repository, Overview fetches the newest 100 runs once. If the returned sample covers the full run history, running and queued counts are derived exactly from that sample. If `total_count` exceeds the sample, two filtered REST requests obtain exact `in_progress` and `queued` totals. A truncated sample is never represented as an exact count.

Actions requests use a four-worker concurrency limit and ETags. The latest-run sample and each filtered status count have separate cache validators. A 304 reuses only the data validated by that request. Per-repository Actions failures do not discard other repositories or the GraphQL issue/PR/branch counts.

Expected Overview requests for N repositories are `ceil(N/100)` GraphQL pages, plus N Actions samples, plus up to 2H exact status-count requests where H is the number of repositories with more than 100 workflow runs. The count requests are bounded to four concurrent workers. ETag 304 responses avoid payload transfer; rate-limit headers and retry delays are honored by the shared API client.

## Cache controls

- **Space:** refresh the active tab.
- **r / R:** no network action; use Space to refresh.
- **C:** clear the local cache and ETags only; it does not fetch.
- **Delete:** return from a detail view or clear the active repository filter.

A second repository snapshot refresh is not started while one is already running. The last good snapshot remains visible when refresh fails and is marked stale.

## Acceptance criteria

The Go test suite covers:

- every required Overview metric in wide and narrow layouts;
- exact running/queued totals from complete samples and filtered totals from truncated samples;
- latest workflow state and age;
- one GraphQL page per 100 repositories;
- four-worker Actions concurrency;
- ETag/304 reuse and independent stale-value handling;
- partial aggregate totals never appearing as verified zero;
- startup and tab navigation making no GitHub requests;
- Unicode-safe filter backspace and bounded terminal layouts.

CI runs gofmt, go vet, Go tests, Python SDK tests, and current/release-target builds. The UX path adds no runtime dependency, daemon, database, or scheduled polling loop.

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

The Overview does not expose a recent-push panel, commit-volume chart, contributor leaderboard, or a guessed agent status. The Repositories, CI queue, and In Flight / Waiting views provide progressive detail. The minimum Go version is 1.26.
