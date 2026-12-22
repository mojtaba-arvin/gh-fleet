# GH Fleet Mobile (Termux)

A standalone, read-only Android/Termux dashboard. It does not import, start, or depend on the desktop gh-fleet executable.

## Requirements
- Termux from F-Droid or GitHub releases
- `gh` (GitHub CLI), authenticated with read access to the repositories and Actions
- Go 1.23+ only when building from source

## Install
```sh
pkg update
pkg install golang gh
gh auth login
git clone https://github.com/mojtaba-arvin/gh-fleet.git
cd gh-fleet/mobile
go build -o ghfleet-mobile .
./ghfleet-mobile
```

For repeat use, put the binary on PATH:
```sh
install -Dm755 ghfleet-mobile "$PREFIX/bin/ghfleet-mobile"
ghfleet-mobile
```

## Dashboard
```text
Repo | Push | CI R/Q | Br ±2h | I | PR
---------------------------------------
repo1 | 5m  | 2/1 | 12 (+2) | 8 | 3
```

- Repositories are sorted by most recent push.
- CI R/Q counts active workflow jobs: running / queued or waiting.
- Branch delta is based on locally persisted branch-count snapshots. The first run shows `—`; after two hours it shows the change against the closest saved sample at least two hours old.
- Issues excludes pull requests. Issues and PRs count open items.
- State is stored under `$HOME/.local/share/ghfleet-mobile/`. It contains counts and timestamps only, never credentials.
- `--all` includes repositories with no push in the last seven days; default shows recently pushed repositories.
- `--refresh` is accepted for scripts; the app always fetches live data.

The app uses the authenticated `gh` CLI for API requests and never writes to GitHub. GitHub API limits apply. Use `gh auth refresh -h github.com -s repo` if private repositories or Actions are missing.
