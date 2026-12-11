# Release and versioning policy

gh-fleet uses Semantic Versioning and Go module version tags.

## Version rules

- Create releases only from commits already merged into `main`.
- Use annotated Git tags named `vMAJOR.MINOR.PATCH`.
- Increment PATCH for backward-compatible fixes, MINOR for backward-compatible features, and MAJOR for incompatible changes.
- The first stable release is `v1.0.0` only when the public CLI and configuration behavior are considered stable. Until then, use `v0.x.y` and treat the interface as pre-1.0.
- Never move or overwrite a published version tag.

## Release procedure

1. Merge the release-bound changes into `main` after all required CI checks pass.
2. Select the next SemVer version and create its tag on the exact `main` commit.
3. Push the tag. The `.github/workflows/release.yml` workflow runs GoReleaser from `.goreleaser.yaml`.
4. Verify the GitHub Release, checksums, and archives for macOS, Linux, and Windows before announcing the version.

The tag-triggered workflow is the release mechanism; a merge to `main` alone does not publish a release.

## Installation

Install the latest published release:

```sh
go install github.com/mojtaba-arvin/gh-fleet@latest
```

Install an exact, reproducible version:

```sh
go install github.com/mojtaba-arvin/gh-fleet@vX.Y.Z
```

Install an exact commit for testing (not a published release):

```sh
go install github.com/mojtaba-arvin/gh-fleet@<full-commit-sha>
```

Check the embedded build version:

```sh
gh-fleet --version
```

GoReleaser injects the tag version into the binary at build time. Builds from an untagged checkout report `dev`.
