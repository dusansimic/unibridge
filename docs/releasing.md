# Release unibridge

A git tag makes a release. You push the tag. GitHub Actions (`.github/workflows/release.yml`) does the rest
with [GoReleaser](https://goreleaser.com) (`.goreleaser.yaml`).

## Versions

| Tag | Release type | Meaning |
| --- | --- | --- |
| `vX.Y.Z-alpha.N` | pre-release | test build for the next release `X.Y.Z`. `N` starts at 1. |
| `vX.Y.Z` | stable | release |

Only tags of the form `vX.Y.Z` and `vX.Y.Z-*` start a release. A tag such as `v0.1` does nothing.

To see the newest tags:

```sh
git fetch --tags && git tag --list 'v*' --sort=-creatordate | head
```

## Make a release

1. Make sure that CI passed for the last commit on `main`.
2. Make the tag and push it.

Alpha:

```sh
git switch main && git pull
git tag -a v0.1.0-alpha.1 -m v0.1.0-alpha.1
git push origin v0.1.0-alpha.1
```

Stable:

```sh
git switch main && git pull
git tag -a v0.1.0 -m v0.1.0
git push origin v0.1.0
```

## What the workflow publishes

The workflow runs CI first. Then it publishes:

- The container image `ghcr.io/dusansimic/unibridge:X.Y.Z[-alpha.N]` for amd64 and arm64. A stable tag also
  moves `:stable`. Each stable tag moves it, also a tag for an older version.
- A GitHub release. A tag with `-` gives a pre-release. The release has these files:
  - `unibridge_<version>_linux_<arch>.deb` for amd64 and arm64
  - `unibridge_<version>_linux_<arch>.tar.gz` for amd64 and arm64
  - `unibridge-agent_<version>_linux_<arch>.tar.gz` for amd64, arm64, 386, armv5, mips_softfloat and
    mipsle_softfloat: the small binary for [OpenWrt](drivers/openwrt.md) and other devices that run a driver
  - `checksums.txt`
- Build attestations for the image and for the files in `checksums.txt`.

## Release notes

GoReleaser makes the notes from the commit subjects. It puts them in groups: breaking changes, features, fixes
and other. Use conventional commits. The start of the notes depends on the type of the release:

| Release | The notes start at |
| --- | --- |
| alpha | the previous tag |
| stable | the previous stable tag, so they include the changes of all alphas |

For the first stable release, the notes start at the first commit.

## Test locally

This builds the same files without a tag and without a publish. It empties `dist/` first. The file names
contain `SNAPSHOT`.

```sh
mise install
mise run web:install
mise run web:build      # build:all does not build the web UI
mise run build:all
mise exec -- goreleaser check
```

## Verify a release

```sh
gh release download v0.1.0-alpha.1 --repo dusansimic/unibridge
sha256sum -c checksums.txt
gh attestation verify unibridge_0.1.0-alpha.1_linux_arm64.deb --repo dusansimic/unibridge
gh attestation verify oci://ghcr.io/dusansimic/unibridge:0.1.0-alpha.1 --repo dusansimic/unibridge
```

## If a release fails

Never reuse a published tag. A tag is published when its image or its GitHub release exists.

- The failure is temporary and nothing is published: run the failed jobs again in GitHub Actions.
- The code or the workflow is wrong: correct it on `main`. Then make the next alpha (`alpha.N+1`).
- The image or a part of the release is published: make the next alpha. For a stable release, use the next
  patch version.

The image job runs before the release job. Thus `:stable` can move although the GitHub release fails.
