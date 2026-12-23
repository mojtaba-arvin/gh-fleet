# gh-fleet

A compact terminal monitor for all repositories accessible to your authenticated GitHub account.

The dashboard shows repositories pushed within the last seven days only, with these columns:

| Column | Meaning |
| --- | --- |
| Repository | Repository name |
| Push age | Time since the repository's latest push |
| Finished | Age of the latest completed default-branch GitHub Actions run; green for success, red for failure, gray for skipped |
| Running | Number of active GitHub Actions entries shown in the Running column |
| Queued | Number of waiting GitHub Actions entries shown in the Queued column |
| Branches | Exact number of remote branches in the repository |
| Issues | Exact number of open issues in the repository |
| PRs | Exact number of open pull requests in the repository |

The Finished column shows how long ago the latest completed GitHub Actions run on the default branch finished. It uses the run completion timestamp and is colored green for success, red for failure, and gray for skipped (other or unavailable conclusions remain muted). The column is independent of the Running and Queued job counts. The row values count actual job records from each active workflow run's latest attempt, not workflow-run records. Jobs with `in_progress` status count as Running; `queued` and `waiting` jobs count as Queued. The header totals sum those same per-repository job counts across the filtered table. A successful count remains visible across the adaptive polling interval (up to two hours); if GitHub cannot provide a complete snapshot or the last successful count is older than that, the monitor shows a muted `-` instead of `?` or a misleading zero. Counts are plain numbers with no lower-bound prefix.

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

See [RELEASES.md](RELEASES.md) for the Semantic Versioning policy and reproducible installation by version.

## Keyboard shortcuts

| Key | Action |
| --- | --- |
| `↑` / `↓`, `←` / `→`, `j` / `k`, `Tab` / `Shift+Tab` | Select previous / next repository |
| `1` / `2` / `3` / `4` | Jump to one of the first four repositories |
| `Home` / `End` | First / last repository |
| `Enter`, `l`, `o` | Open the selected repository on GitHub |
| `Space` | Refresh repositories and job counts |
| `/` | Filter repositories |
| `c` | Copy the selected repository URL |
| `?` | Show help |
| `q` | Quit |
| `C` | Clear the local cache |

The header's RUNNING and QUEUED values are calculated by summing the corresponding numeric columns across the currently filtered repository table. They use the same per-repository count function as the table rows, so the totals cannot drift from the displayed rows. Click an Overview column header to sort by that column; click it again to reverse the order. Use keyboard navigation and the `c` shortcut to copy the selected repository URL. Clipboard copying uses the operating system clipboard utility when available and falls back to the OSC 52 terminal clipboard protocol when it is not.

## Data collection and API budget

- One GraphQL discovery page returns up to 50 repositories, their latest push timestamps, visibility, default branch, exact remote branch count, and workflow-file presence.
- Repositories without workflow files are resolved to exact zero without Actions requests.
- For each CI-enabled repository, the monitor retrieves three active workflow-run listings for Running/Queued and a separate, bounded completed-run listing for the exact default branch to refresh Finished.
- The Finished lookup uses `status=completed`, `branch=<default>`, `per_page=100`, and `page=1`; it is independent of Running/Queued job counts and preserves the last successful value when the lookup fails.
- Running and Queued row values are computed from the same workflow-run records; the header sums those row values over the filtered repository table.
- Four workers share one HTTP client, with at most four concurrent requests and at least 100 ms between request starts.
- Only repositories pushed within the last seven days are displayed or probed for Actions counts. Older repositories are skipped before any Actions REST request, reducing the fleet request budget. A refresh can probe up to 50 eligible repositories. Active repositories are rechecked every three minutes; recent repositories use longer adaptive intervals; repositories older than seven days are not probed.
- The previous sampled-count cache is automatically migrated: repositories with an older count-method version are eligible for a fresh exact job probe.
- Rate-limit responses, incomplete pagination, and permission failures never become zero. The last successful snapshot is retained.

The HTTP client permits only GraphQL repository discovery and three narrowly scoped, read-only Actions endpoint families: active workflow-run listing, completed default-branch workflow-run listing for Finished, and latest-attempt job listing. It does not expose a generic REST client, write permissions, or arbitrary API paths.
