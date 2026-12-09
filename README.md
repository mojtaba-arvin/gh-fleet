# gh-fleet

A compact terminal monitor for all repositories accessible to your authenticated GitHub account.

The dashboard contains only four columns:

| Column | Meaning |
| --- | --- |
| Repository | Repository name |
| Push age | Time since the repository's latest push |
| Running | Exact number of GitHub Actions workflow runs with status `in_progress` |
| Queued | Exact number of workflow runs with status `queued`, `pending`, `waiting`, or `requested` |

These are **workflow-run counts**, not counts of individual jobs inside a workflow run. Counts come from GitHub Actions REST API `total_count` filters; they are not inferred from a sample of branches or commits. If GitHub cannot provide a count, the monitor keeps the last successful value and reports the error/freshness instead of inventing zero.

## Requirements

- GitHub CLI (`gh`) installed and authenticated.
- Read access to private repositories.
- Go 1.26 or newer only if installing from source.

The app reads the token from `gh auth token`; it does not store credentials. For private repositories, the token must have the classic `repo` scope, or a fine-grained token with `Actions: read` and repository metadata access. No GitHub App installation is required.

## Install

```sh
gh auth login
go install github.com/mojtaba-arvin/gh-fleet@latest
gh-fleet
```

If the existing GitHub CLI token lacks private-repository access, refresh its authorization:

```sh
gh auth refresh -h github.com -s repo
```

## Keyboard shortcuts

| Key | Action |
| --- | --- |
| `↑` / `↓`, `←` / `→`, `j` / `k`, `Tab` / `Shift+Tab` | Select previous / next repository |
| `1` / `2` / `3` / `4` | Jump to one of the first four repositories |
| `Home` / `End` | First / last repository |
| `Enter`, `l`, `o` | Open the selected repository on GitHub |
| `Space` | Refresh repositories and Actions counts |
| `/` | Filter repositories |
| `c` | Copy the selected repository URL |
| `?` | Show help |
| `q` | Quit |
| `C` | Clear the local cache |

The terminal color palette, private-repository distinction, selected-row styling, compact layout, reduced-motion behavior, and keyboard navigation are retained.

## Data collection and API budget

- One GraphQL discovery page returns up to 50 repositories, their latest push timestamps, visibility, default branch, and workflow-file presence.
- Repositories without workflow files are resolved to exact zero without an Actions request.
- Each repository with workflows is counted with five narrowly scoped Actions requests: `in_progress`, `queued`, `pending`, `waiting`, and `requested`. Every request asks for `per_page=1` and reads only `total_count`; it does not download run history.
- Four workers share one HTTP client, with at most four concurrent requests and at least 100 ms between request starts.
- A refresh can probe up to 50 repositories, enough for a normal personal fleet. Active repositories are rechecked every three minutes; recent activity uses longer adaptive intervals, and dormant repositories are checked weekly.
- The previous sampled-count cache is automatically migrated: repositories with the old count-method version are eligible for a fresh exact probe.
- Rate-limit responses and permission failures never become zero. The last successful snapshot is retained.

The HTTP client permits only GraphQL repository discovery and the exact, read-only Actions run-count endpoint. It does not expose a generic REST client, write permissions, or arbitrary API paths.
