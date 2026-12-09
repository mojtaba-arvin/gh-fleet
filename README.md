# gh-fleet

A terminal **delivery operations console** for coordinating work across GitHub repositories, pull requests, and CI pipelines. It is designed for a human operator who needs to know what requires attention, what is waiting, and what to do next.

The GitHub-only mode does not claim to know whether an external coding agent is running. Connect an agent-runner event source before treating agent lifecycle status as known.

## Operations dashboard

The default screen is **Overview**, a compact repository table with one row per repository: sampled all-branch running/queued workflow counts (shown as lower bounds when GraphQL connections are truncated), default-branch HEAD check result, last push, open issues, branches, and open PRs. Fleet summary R-REPOS/Q-REPOS counts repositories with at least one sampled active run; row R/Q values count sampled workflow runs and become lower bounds when a GraphQL connection is truncated. Failed and active repositories are prioritized. Details stream into the table in small GraphQL batches; repositories not yet enriched show an animated placeholder. The layout adapts to narrow terminals, including Termux. Private repository names have a distinct background. **In Flight / Waiting** is a separate tab for workflow details and PRs with an explicitly requested reviewer. **Repositories** contains the repository portfolio and PR details; **CI queue** contains active and recent failed workflows. Opening any tab is local-only and never refreshes data.

The first screen does not rank repositories or people by commit volume. The optional `a` diagnostic view groups GitHub-observed identities; it does not establish whether an identity is a person, bot, or coding agent.

See [Human-centered dashboard design](docs/HUMAN_CENTERED_DASHBOARD.md) for the information architecture, state rules, layout, keyboard model, accessibility, and acceptance criteria. See [UX research and interaction decisions](docs/UX_RESEARCH.md) for the comparative review, keyboard model, semantic colors, and restrained motion policy.

## What the dashboard can and cannot know

The dashboard can run in GitHub-only mode or with an optional local agent event source. Without a configured event spool, the standard GitHub-only dashboard stays focused on GitHub work and does not display a permanent warning for an unused optional source. When a source is configured, its actual connection state is shown; only runner-reported lifecycle events establish task state. GitHub provides repository, pull-request, review, and Actions facts, but it does not reveal whether an external coding agent is actively working, blocked on a user, or finished. A workflow trigger actor is not necessarily the agent that created the code. A commit author is not proof of a human or agent identity.

True agent lifecycle state requires explicit events from the agent runner/orchestrator. The target event contract and privacy boundaries are documented in [Agent telemetry](docs/AGENT_TELEMETRY.md). gh-fleet does not synthesize agent states from GitHub usernames or workflow activity.

## Design principles

- **Human decisions first:** show a reason and next action, not just a count or chart.
- **Evidence before inference:** distinguish GitHub facts, future runner-reported facts, and threshold-based hints.
- **No productivity leaderboard:** commit, PR, and workflow actor counts are not measures of individual productivity.
- **Progressive disclosure:** Overview first; In Flight / Waiting, repository details, CI runs, and CheckRun output details live in independent views.
- **Quiet by default:** startup and tab navigation never contact GitHub. Space is the only key that starts a GitHub request.
- **Bounded resource use:** bounded concurrency, explicit user-triggered refreshes, cached data during errors, and detailed history loaded only on demand.
- **Local-first security:** credentials never enter the cache; private repository metadata remains in an owner-only local cache.

## Requirements

- GitHub CLI installed and authenticated with gh auth login.
- Go 1.26 or newer to build or install from source.
- The Overview is optimized for narrow terminals and Termux; it uses abbreviated headers and a single compact summary line, and remains usable from 40 columns.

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

Private repository names use a distinct purple-tinted background so visibility is apparent independently of the name color. The interface uses a dark, high-contrast operator palette with distinct colors for repository names, workload numbers, trends, contributors, branch counts, PR counts, and CI states. The Overview puts repository activity on one row: current checks attached to the default-branch HEAD, latest HEAD check result, open issues, branches, and open PRs. Failed latest checks and active HEAD checks are prioritized so the most actionable repositories appear first. Green means success, rose means failure, amber means waiting, cyan means primary context, blue means numeric workload, violet means trends/branches, teal means active branch counts, and magenta means contributors. Selected rows use a full-width background across every visible cell and continuation line. Every chart is rendered as terminal text (sparklines, bars, and heatmaps), not as an image, so labels and values remain selectable and copyable in terminal emulators. Critical states always include text or symbols; color is not the only signal. A compact spinner appears only while an operation is active and stops when the UI is idle. Set `GH_FLEET_NO_ANIMATION=1` to disable motion. `TERM=dumb` also disables it, and terminal color preferences including `NO_COLOR` are respected.

## Controls

| Key | Action |
| --- | --- |
| Tab / Shift+Tab | Switch between Overview, Repositories, CI queue, and In Flight / Waiting (no request) |
| 1 / 2 / 3 / 4 | Jump directly to the corresponding tab (no request) |
| ↑ / ↓, j / k | Move through the active tab's list |
| Enter on a repository | Open repository detail locally; use ↑ / ↓ to select a PR |
| Enter on a workflow run | Open its CheckRun detail view locally; Space fetches a bounded GraphQL output summary |
| l on a workflow item | Open its CheckRun detail view locally; Space fetches a bounded GraphQL output summary |
| a | Open the optional GitHub identity diagnostic locally; Space fetches its history |
| Esc | Return from repository or CheckRun detail |
| / | Filter repositories |
| Space | Fetch data for the active tab only; in CheckRun detail view, fetch one bounded GraphQL summary |
| r / R | No network action; use Space to refresh |
| C | Clear the local cache only; no network action |
| o | Open the selected GitHub page in a browser |
| c | Copy the selected repository URL or template output in Overview; a ✓ confirmation is shown in the footer |
| t | Open a hidden paste prompt for the repository copy template; paste any length, use `@@@` for the URL, Ctrl+S to save, Esc to cancel |
| ? | Show help |
| q | Quit |

## Network and execution trace

Every primary dashboard tab includes a persistent bottom trace panel. It records each GitHub GraphQL HTTP exchange with the exact method, URL, non-secret request headers, raw request body, response status, response headers, and complete raw response body. The only GitHub CLI command is the local `gh auth token` lookup; its token output is redacted. Workflow details are fetched through bounded GraphQL CheckRun output summaries, never through `gh run view` or REST.

The left side lists recent exchanges; the right side displays the selected full exchange. Use `,` / `.` to select older / newer entries and `[` / `]` to scroll the request and response independently of the dashboard list. The trace is kept in process memory (latest 40 operations) and is not written to the cache or sent anywhere. The `API TOTAL` counter is durably stored in a private `<cache path>.requests` sidecar, survives app restarts and the `C` cache-clear action, and counts every GitHub GraphQL HTTP request sent by the shared API client (automatic retries are disabled). If the counter cannot be persisted, the request is not sent. The shared client limits concurrency to four requests, spaces request starts by at least 100 ms, honors primary/secondary rate-limit cooldowns, reserves GraphQL quota, and stops queued work after transient upstream failures. It accepts only the exact `https://api.github.com/graphql` endpoint with POST; all GitHub REST paths, alternate GitHub API hosts/URL variants, and GraphQL GET are rejected. Authorization, proxy-authorization, cookie, and set-cookie header values are redacted; request and response bodies are not truncated or summarized.

## Repository copy template

In the Overview's repository table, press **t** to open a hidden paste prompt for the copy template. Put `@@@` wherever the selected repository URL should be inserted; every marker is replaced. If the template is empty, the plain repository URL is copied. If no marker is present, the URL is appended on a new line. Press Ctrl+S to save or Esc to cancel. The template is stored in the user configuration directory, separately from the removable repository cache.

## Refresh and network behavior

**The application is network-silent until Space is pressed.** This applies to cold starts, warm-cache starts, first display of every tab, tab switches, opening repository detail, and opening a CheckRun detail view.

| User action / view | GitHub requests |
| --- | ---: |
| App startup (cold or warm cache) | **0** |
| Any tab navigation / first tab display | **0** |
| Overview + Space | Lightweight GraphQL discovery pages of 50 repositories, followed by metadata batches of up to 25; a second GraphQL CI snapshot is issued only for up to 10 activity-eligible repositories per refresh |
| Repositories + Space | GraphQL metadata pages of up to 25 repositories, followed by a selective GraphQL CI snapshot for up to 10 eligible repositories |
| CI queue + Space | GraphQL repository snapshot pages, followed by selective GraphQL branch/CheckSuite snapshots |
| In Flight / Waiting + Space | GraphQL repository snapshot pages, followed by selective GraphQL branch/CheckSuite snapshots |
| CheckRun detail view opened | **0** |
| CheckRun detail view + Space | One bounded GraphQL POST for up to 10 CheckRun output summaries; full runner logs remain on GitHub and open in the browser |

For an account with **N accessible repositories**, the expected request counts for a normal Space refresh are:

- Overview: `ceil(N / 50) + ceil(N / B) + ceil(min(P, 10) / min(B, 10))` requests, where `B` is the metadata batch size (default 25, maximum 25) and `P` is the number of repositories admitted by the activity-aware CI scheduler. The final term is zero when no repository needs CI enrichment; no REST fan-out is used.
- Repositories: `ceil(N / 25) + I` GraphQL requests, where `I` is 1 when at least one repository is admitted to the CI snapshot budget, otherwise 0.
- CI queue: `ceil(N / 25) + I` GraphQL requests; `I` is at most 1 because the per-refresh CI probe budget is ten repositories.
- In Flight / Waiting: `ceil(N / 25) + I` GraphQL requests; `I` is at most 1 because the per-refresh CI probe budget is ten repositories.

Overview uses an adaptive GraphQL contract. Discovery requests only repository identity, visibility, `pushedAt`, workflow-file presence, and default-branch identity, paginating 50 repositories at a time. Metadata enrichment then requests batches of up to 25 repositories and retrieves scalar open issue/PR/branch totals; it deliberately contains no CheckSuite or workflow-run fields. Only repositories admitted by the activity-aware scheduler receive a second GraphQL CI snapshot, with a fleet-wide cap of ten repositories per refresh. That snapshot samples up to five CheckSuites on the default-branch HEAD and up to ten branch refs, two recent commits per branch, and two CheckSuites per commit. RUNNING/QUEUED counts are derived from those returned GitHub Actions CheckSuites, deduplicated by workflow-run ID. When any nested connection is truncated, row counts are displayed as lower bounds (`≥n`) and fleet totals are marked partial; the sample is never presented as an exact all-branches total. Repositories without workflow YAML files resolve to zero without a CI query. A failed GraphQL request preserves the last successful cached values and stops the remaining queue; it never triggers per-repository REST fan-out. The UI applies each metadata batch as soon as it arrives, keeps unfinished repositories visible with a placeholder, and shows `FETCH completed/total`. At the default batch size, 100 repositories require two discovery pages, four metadata batches, and at most one CI snapshot request.

Timer messages never refresh GitHub metadata, Actions runs, or CheckRun details. Optional agent telemetry reads a local JSONL file and is not a GitHub request. The `a` diagnostic view is also local-only until Space is pressed.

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

All fleet views use adaptive, activity-aware GraphQL CI polling and one shared per-refresh budget. Dormant repositories are not polled like active ones, repositories without workflow YAML files do not receive CI snapshot queries, and API failures stop queued work instead of triggering REST fan-out. See [GitHub API budget and adaptive refresh](docs/API_BUDGET_AND_ADAPTIVE_REFRESH.md) for the exact policy.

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

- Overview row RUNNING/QUEUED values are derived from GitHub Actions CheckSuites sampled on the default branch and selected branch refs. They are exact only when all sampled GraphQL connections are complete; otherwise the row shows a lower bound. Fleet summary R-REPOS/Q-REPOS values count repositories with at least one sampled currently running/queued run; they are not sums of run counts. Active runs older than the 2-hour live window are excluded from the separate In Flight / Waiting live view. The HEAD CI column is a separate signal: it reports the latest eligible check on the default-branch HEAD.
- The request trace header shows the number of shared-client GitHub HTTP requests sent since application startup and the number currently in flight. Automatic retries are disabled; explicit local `gh` commands are shown separately and do not count toward `API TOTAL`.
- Overview summary uses one compact line: `REPO · R-REPOS · Q-REPOS · ISS · BR · PR`. R-REPOS/Q-REPOS count repositories with sampled active work; each table row's R/Q columns count sampled workflow runs across the default branch and selected branch refs, with lower-bound labels when the sample is truncated. Incomplete summary data is shown as a lower bound (for example, `≥4`), never as a falsely exact total. Known zero row counts render as a gray dash.
