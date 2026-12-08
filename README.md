# gh-fleet

A terminal **delivery operations console** for coordinating work across GitHub repositories, pull requests, and CI pipelines. It is designed for a human operator who needs to know what requires attention, what is waiting, and what to do next.

The GitHub-only mode does not claim to know whether an external coding agent is running. Connect an agent-runner event source before treating agent lifecycle status as known.

## Operations dashboard

The default screen is **Overview**, an operational status table with one row per repository: running and queued Actions counts, the latest workflow result and age, open issue count, branch count, and open PR count. Failed and active repositories are prioritized. At 80 columns and wider, all metrics appear in one row; narrower terminals use a compact two-line row so the requested signals remain visible. Private repository names have a distinct background. **In Flight / Waiting** is a separate tab for workflow details and PRs with an explicitly requested reviewer. **Repositories** contains the repository portfolio and PR details; **CI queue** contains active and recent failed workflows. Opening any tab is local-only and never refreshes data.

The first screen does not rank repositories or people by commit volume. The optional `a` diagnostic view groups GitHub-observed identities; it does not establish whether an identity is a person, bot, or coding agent.

See [Human-centered dashboard design](docs/HUMAN_CENTERED_DASHBOARD.md) for the information architecture, state rules, layout, keyboard model, accessibility, and acceptance criteria. See [UX research and interaction decisions](docs/UX_RESEARCH.md) for the comparative review, keyboard model, semantic colors, and restrained motion policy.

## What the dashboard can and cannot know

The dashboard can run in GitHub-only mode or with an optional local agent event source. Without a configured event spool, the standard GitHub-only dashboard stays focused on GitHub work and does not display a permanent warning for an unused optional source. When a source is configured, its actual connection state is shown; only runner-reported lifecycle events establish task state. GitHub provides repository, pull-request, review, and Actions facts, but it does not reveal whether an external coding agent is actively working, blocked on a user, or finished. A workflow trigger actor is not necessarily the agent that created the code. A commit author is not proof of a human or agent identity.

True agent lifecycle state requires explicit events from the agent runner/orchestrator. The target event contract and privacy boundaries are documented in [Agent telemetry](docs/AGENT_TELEMETRY.md). gh-fleet does not synthesize agent states from GitHub usernames or workflow activity.

## Design principles

- **Human decisions first:** show a reason and next action, not just a count or chart.
- **Evidence before inference:** distinguish GitHub facts, future runner-reported facts, and threshold-based hints.
- **No productivity leaderboard:** commit, PR, and workflow actor counts are not measures of individual productivity.
- **Progressive disclosure:** Overview first; In Flight / Waiting, repository details, CI runs, and logs live in independent views.
- **Quiet by default:** startup and tab navigation never contact GitHub. Space is the only key that starts a GitHub request.
- **Bounded resource use:** bounded concurrency, explicit user-triggered refreshes, cached data during errors, and detailed history loaded only on demand.
- **Local-first security:** credentials never enter the cache; private repository metadata remains in an owner-only local cache.

## Requirements

- GitHub CLI installed and authenticated with gh auth login.
- Go 1.26 or newer to build or install from source.
- A terminal with at least 80 columns is recommended for the side-by-side overview. The layout stacks vertically at narrower widths and supports terminals down to 40 columns.

The authenticated GitHub CLI account needs access to the repositories and Actions data you want to monitor.

## Install

    go install github.com/mojtaba-arvin/gh-fleet@latest
    gh-fleet

Or build from a checkout:

    git clone https://github.com/mojtaba-arvin/gh-fleet.git
    cd gh-fleet
    go build -o gh-fleet .
    ./gh-fleet

Prebuilt archives for macOS, Linux, and Windows are published on the [Releases](https://github.com/mojtaba-arvin/gh-fleet/releases) page when a tagged release is available.

## Color, motion, and accessibility

Private repository names use a distinct purple-tinted background so visibility is apparent independently of the name color. The interface uses a dark, high-contrast operator palette with distinct colors for repository names, workload numbers, trends, contributors, branch counts, PR counts, and CI states. The Overview puts the operational signals for every repository on one row: running and queued Actions, latest run result, open issues, branches, and open PRs. Failed latest runs and active queues are prioritized so the most actionable repositories appear first. Green means success, rose means failure, amber means waiting, cyan means primary context, blue means numeric workload, violet means trends/branches, teal means active branch counts, and magenta means contributors. Selected rows use a full-width background across every visible cell and continuation line. Every chart is rendered as terminal text (sparklines, bars, and heatmaps), not as an image, so labels and values remain selectable and copyable in terminal emulators. Critical states always include text or symbols; color is not the only signal. A compact spinner appears only while an operation is active and stops when the UI is idle. Set `GH_FLEET_NO_ANIMATION=1` to disable motion. `TERM=dumb` also disables it, and terminal color preferences including `NO_COLOR` are respected.

## Controls

| Key | Action |
| --- | --- |
| Tab / Shift+Tab | Switch between Overview, Repositories, CI queue, and In Flight / Waiting (no request) |
| 1 / 2 / 3 / 4 | Jump directly to the corresponding tab (no request) |
| ↑ / ↓, j / k | Move through the active tab's list |
| Enter on a repository | Open repository detail locally; use ↑ / ↓ to select a PR |
| Enter on a workflow run | Open its log view locally; Space fetches logs |
| l on a workflow item | Open its log view locally; Space fetches logs |
| a | Open the optional GitHub identity diagnostic locally; Space fetches its history |
| Esc | Return from repository or log detail |
| / | Filter repositories |
| Space | Fetch data for the active tab only; in log view, fetch the selected log once |
| r / R | No network action; use Space to refresh |
| C | Clear the local cache only; no network action |
| o | Open the selected GitHub page in a browser |
| c | Copy the selected repository URL or template output in Overview; a ✓ confirmation is shown in the footer |
| t | Open a hidden paste prompt for the repository copy template; paste any length, use `@@@` for the URL, Ctrl+S to save, Esc to cancel |
| ? | Show help |
| q | Quit |

## Network and execution trace

Every primary dashboard tab includes a persistent bottom trace panel. It records each GitHub HTTP exchange with the exact method, URL, non-secret request headers, raw request body, response status, response headers, and complete raw response body. Background GitHub CLI operations such as `gh run view ... --log` are recorded with their command line, stdout, stderr, and exit error. The local `gh auth token` command is shown with its token output redacted.

The left side lists recent executions; the right side displays the selected full exchange. Use `,` / `.` to select older / newer entries and `[` / `]` to scroll the request and response independently of the dashboard list. The trace is kept in process memory (latest 40 operations) and is not written to the cache or sent anywhere. Authorization, proxy-authorization, cookie, and set-cookie header values are redacted; request and response bodies are not truncated or summarized.

## Repository copy template

In the Overview's repository table, press **t** to open a hidden paste prompt for the copy template. Put `@@@` wherever the selected repository URL should be inserted; every marker is replaced. If the template is empty, the plain repository URL is copied. If no marker is present, the URL is appended on a new line. Press Ctrl+S to save or Esc to cancel. The template is stored in the user configuration directory, separately from the removable repository cache.

## Refresh and network behavior

**The application is network-silent until Space is pressed.** This applies to cold starts, warm-cache starts, first display of every tab, tab switches, opening repository detail, and opening a workflow-log view.

| User action / view | GitHub requests |
| --- | ---: |
| App startup (cold or warm cache) | **0** |
| Any tab navigation / first tab display | **0** |
| Overview + Space | One lightweight GraphQL request per 100 repositories for identity and issue/PR/branch totals; one Actions REST sample per repository, with two exact status-count requests only when its history exceeds 100 runs; at most 4 Actions requests concurrently |
| Repositories + Space | GraphQL: one request per page of up to 100 repositories |
| CI queue + Space | One GraphQL repository snapshot, then one Actions REST request per repository with detected CI; max 4 concurrent |
| In Flight / Waiting + Space | GraphQL repository snapshot pages, then one Actions REST request per repository with detected CI |
| Workflow log view opened | **0** |
| Workflow log view + Space | One `gh run view --log` operation for the selected run |

For an account with **N accessible repositories**, the expected request counts for a normal Space refresh are:

- Overview: `ceil(N / 100)` GraphQL requests plus `N` Actions sample requests and up to `2H` exact status-count requests, where `H` is the number of repositories with more than 100 workflow runs; at most four Actions requests run concurrently.
- Repositories: `ceil(N / 100)` GraphQL requests.
- CI queue: `ceil(N / 100) + W` requests (GraphQL pages plus Actions REST requests for the `W` repositories with detected workflows or check suites).
- In Flight / Waiting: `ceil(N / 100) + W` requests (GraphQL pages plus Actions REST requests for repositories with detected CI).

Overview uses a deliberately small batched contract. One GraphQL query per 100 repositories returns only repository identity, visibility, `pushedAt`, and exact `totalCount` values for open issues, open PRs, and branches; it does not fetch PR/branch/commit/check-suite lists. Each repository then gets one Actions REST request for the newest 100 workflow runs. When the repository has at most 100 runs, the sample is complete and supplies exact running/queued counts plus the latest run state. Only when `total_count` exceeds the sample size does gh-fleet issue two additional filtered REST requests (`status=in_progress` and `status=queued`) to obtain exact totals rather than presenting sample counts as exact. Actions requests use a four-worker concurrency limit and ETags. A successful zero is shown as `0`; missing, failed, or stale data is never silently shown as zero. Last-known values remain visible with a `*` stale marker when a refresh fails. One repository's Actions failure does not discard other repositories or the GraphQL issue/PR/branch counts. The first-page table shows repository name, running Actions, queued Actions, latest workflow result and age, open issues, branch count, and open PR count. Counts are exact when all repositories are verified; aggregate totals use `≥` when some values are stale or unavailable. The Repositories, CI queue, and In Flight / Waiting tabs retain their richer, separately requested data paths. Counts above are expected request attempts; ETag 304 responses, retries, rate limits, and failures can change actual network traffic.

Timer messages never refresh GitHub metadata, Actions runs, or workflow logs. Optional agent telemetry reads a local JSONL file and is not a GitHub request. The `a` diagnostic view is also local-only until Space is pressed.

## Agent runtime telemetry (optional)

The default GitHub-only mode remains unchanged. To display real runner-reported task state, configure the local JSONL event spool described in [Agent telemetry](docs/AGENT_TELEMETRY.md):

    mkdir -p "$HOME/.cache/gh-fleet"
    chmod 700 "$HOME/.cache/gh-fleet"
    touch "$HOME/.cache/gh-fleet/agent-events.jsonl"
    chmod 600 "$HOME/.cache/gh-fleet/agent-events.jsonl"
    gh-fleet --agent-events "$HOME/.cache/gh-fleet/agent-events.jsonl"

Alternatively set `GH_FLEET_AGENT_EVENTS`. The CLI flag takes precedence. The runner/orchestrator appends the documented lifecycle events; gh-fleet reads them every five seconds and never sends commands to agents. The file is local, read-only to gh-fleet, capped at 4 MiB, and is not copied into the GitHub metadata cache. Keep prompts, model reasoning, tool arguments/results, file contents, environment variables, and secrets out of the event stream.

For Python-based runners, the repository includes a dependency-free producer SDK. Install it with `python -m pip install ./integrations/python`, then use `AgentTelemetry` to emit lifecycle callbacks or wrap a task in `with telemetry.task():` for automatic start, heartbeat, and terminal events. See [the Python SDK guide](integrations/python/README.md) for examples and security behavior.

## Data and privacy

gh-fleet calls the GitHub API directly. It obtains the active github.com token by running gh auth token; it does not write or print that token. The token is not included in the cache.

The cache contains repository names and metadata, branch names and commit summaries, Actions run metadata, and ETags. It may therefore contain information about private repositories. The cache is stored under the operating system's user cache directory with owner-only file permissions. On macOS this is typically ~/Library/Caches/gh-fleet/cache.json.

Agent telemetry is a separate, opt-in data source. Its default contract deliberately excludes prompts, model responses, environment variables, credentials, and raw tool arguments. See [the telemetry privacy model](docs/AGENT_TELEMETRY.md#privacy-and-security).

## Development

    gofmt -w main.go
    go vet ./...
    go test ./...
    go build ./...

Pull requests should explain the user-visible change and include manual reproduction steps for UI changes. Please do not include credentials, cache files, or private repository data in issues or pull requests.

## License

MIT. See [LICENSE](LICENSE).


### Live workflow and API telemetry

- Overview counts only GitHub Actions runs in `in_progress` with a valid `run_started_at` within the last **2 hours**. `updated_at` and `created_at` are never substituted for the start time; missing, future, or older start timestamps are excluded. Cached RUNNING/QUEUED counts older than the 5-minute refresh window are shown as unknown until refreshed, and failed refreshes are shown as errors rather than retaining a misleading live count. The filtered Actions result is paginated before an exact count is shown; results exceeding the bounded 1,000-run safety limit are marked unavailable rather than shown as a partial total.
- The request trace header shows the number of actual GitHub HTTP attempts sent since application startup and the number currently in flight. Retries count as separate HTTP attempts; local `gh` commands do not count as API requests.
- Overview summary uses compact, color-coded labels: `REPO · RUN · QUE` and `ISS · BR · PR`. Known zero workflow counts render as a gray dash without a RUNNING/QUEUED label.
