# gh-fleet

A small terminal monitor for all repositories accessible to your authenticated GitHub account.

The dashboard shows exactly four columns:

| Column | Meaning |
| --- | --- |
| Repository | Repository name |
| Last push | Relative time since the latest push |
| Running | Sampled running GitHub Actions workflow runs |
| Queued | Sampled queued GitHub Actions workflow runs |

Running and queued values are workflow-run counts from GitHub's CheckSuite data, not individual job-step counts. Truncated samples are marked as lower bounds; stale or unavailable values are not silently shown as fresh zeroes.

## Requirements

- GitHub CLI (`gh`) installed and authenticated with `gh auth login`.
- Go 1.26 or newer to install from source.

## Install

```sh
gh auth login
go install github.com/mojtaba-arvin/gh-fleet@latest
gh-fleet
```

Or build locally:

```sh
git clone https://github.com/mojtaba-arvin/gh-fleet.git
cd gh-fleet
go build -o gh-fleet .
./gh-fleet
```

## Keyboard shortcuts

| Key | Action |
| --- | --- |
| `↑` / `↓`, `←` / `→`, `j` / `k`, `Tab` / `Shift+Tab` | Select previous / next repository |
| `1` / `2` / `3` / `4` | Jump to one of the first four repositories |\n| `Home` / `End` | First / last repository |
| `Enter`, `l`, `o` | Open the selected repository on GitHub |
| `Space` | Refresh the repository and Actions snapshot |
| `/` | Filter repositories |
| `c` | Copy the selected repository URL |
| `?` | Show help |
| `q` | Quit |
| `C` | Clear the local cache |

The existing terminal color palette, private-repository distinction, selected-row styling, compact layout, and reduced-motion behavior are retained.

## Refresh and API behavior

The application is network-silent at startup and while navigating. Press `Space` to refresh. Repository discovery and Actions snapshots use GitHub GraphQL, bounded batches, adaptive per-repository refresh intervals, rate-limit protection, and a local cache. Cached values remain visible during upstream errors. Repositories without workflow files are reported as zero without an Actions snapshot request.

The dashboard does not display charts, commit activity, pull requests, issues, branch counts, CI details, agent telemetry, or additional operational panels.
