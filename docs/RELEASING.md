# Releasing

This document describes how to cut a v2 release and how to create release
branches for future maintenance.

## How releases work

Releases are driven entirely by git tags. Pushing a tag that matches `v*`
triggers the [Image workflow](../.github/workflows/image.yaml), which builds the
multi-arch `konnector` and `backend` images and pushes them to the GitHub
Container Registry:

```
ghcr.io/<owner>/konnector:<tag>
ghcr.io/<owner>/backend:<tag>
```

The same workflow publishes `konnector-v2` and `backend-v2` OCI Helm charts
under `oci://ghcr.io/<owner>/charts`. Their chart version drops the leading
`v`, while `appVersion` retains it to select the matching image tag.

Final release tags also move the `:latest` image tag. Pushes to `main`
publish development images tagged `:main` and `:<sha>`, plus matching dev
charts versioned `0.0.0-<sha>` (their `appVersion` pins the `<sha>` image).
Prerelease tags publish only the exact version tag.

The [CLI workflow](../.github/workflows/cli.yaml) publishes CLI archives and
updates krew only for final tags. Prerelease users must build the CLI from
the intended checkout.

Version tags follow [semantic versioning](https://semver.org):

- `v2.0.0-rc1`, `v2.0.0-rc2`, …, release candidates (pre-releases).
- `v2.0.0`, the final GA release.
- `v2.0.1`, `v2.1.0`, …, patch / minor releases.

## The sdk tag

The repository contains a nested Go module at `sdk/`
(`github.com/kbind-dev/kbind/sdk/v2`). For `go get` to resolve it, every
release needs a second tag with the `sdk/` prefix on the same commit, e.g.
`sdk/v2.0.0-rc1` alongside `v2.0.0-rc1`. The `release` helper creates both.

## Cutting a release candidate

Release candidates are cut directly from `main` (the v2 development branch)
until GA, then from the release branch (see below).

### The `release` helper

Rather than working out the next rc number by hand, use the
[`cmd/release`](../cmd/release) tool. It reads the tags already on the upstream
remote, finds the highest rc for the target version, and creates the next one
together with the matching `sdk/` tag:

```bash
# see what the next tags would be, without creating anything
go run ./cmd/release -dry-run

# create the next rc tags locally (e.g. v2.0.0-rc3 and sdk/v2.0.0-rc3)
go run ./cmd/release

# create AND push them (this triggers the Image workflow)
go run ./cmd/release -push
```

Flags: `-remote` (default `origin`), `-version` (default `v2.0.0`, the GA
version the candidates lead up to), `-push`, and `-dry-run`. The tags are
created on your current `HEAD`, so check out the commit you intend to release
first.

### Cutting one by hand

1. Make sure your local checkout is up to date and on the branch you are
   releasing from:

   ```bash
   git checkout main
   git pull --ff-only
   ```

2. Confirm CI is green for the commit you are about to tag.

3. Create annotated tags (including the `sdk/` tag) and push them:

   ```bash
   git tag -a v2.0.0-rc1 -m "v2.0.0-rc1"
   git tag -a sdk/v2.0.0-rc1 -m "sdk/v2.0.0-rc1"
   git push origin v2.0.0-rc1 sdk/v2.0.0-rc1
   ```

4. The Image workflow runs automatically. When it finishes, images are
   available at `ghcr.io/<owner>/{konnector,backend}:v2.0.0-rc1`, and OCI
   charts at `oci://ghcr.io/<owner>/charts/{konnector-v2,backend-v2}`
   with version `2.0.0-rc1`.

5. (Optional) Create a GitHub Release from the tag and mark it as a
   pre-release:

   ```bash
   gh release create v2.0.0-rc1 --prerelease --generate-notes
   ```

Repeat with `-rc2`, `-rc3`, … as needed until the candidate is stable.

## Cutting the GA release

Once a release candidate is deemed stable, tag the same commit (or the tip of
the release branch) as the final version:

```bash
git tag -a v2.0.0 -m "v2.0.0"
git tag -a sdk/v2.0.0 -m "sdk/v2.0.0"
git push origin v2.0.0 sdk/v2.0.0
gh release create v2.0.0 --generate-notes
```

## Creating a release branch

Once `v2.0.0` ships, create a long-lived `release-2.0` branch so that `main`
can move on to the next minor version while patch releases can
still be cut from the stable line.

1. Branch from the GA tag (or the commit you released):

   ```bash
   git checkout -b release-2.0 v2.0.0
   git push origin release-2.0
   ```

2. Wire the branch into CI so pushes and PRs against it run the test suite. In
   [.github/workflows/ci.yaml](../.github/workflows/ci.yaml), add the branch to
   both the `push` and `pull_request` branch lists:

   ```yaml
   on:
     push:
       branches:
         - main
         - release-2.0
     pull_request:
       branches:
         - main
         - release-2.0
   ```

   (The Image workflow triggers on `v*` tags regardless of branch, so it needs
   no change.)

### Patch releases from a release branch

Cherry-pick or merge fixes into `release-2.0`, then tag the patch version from
that branch:

```bash
git checkout release-2.0
git pull --ff-only
# ... land fixes here ...
git tag -a v2.0.1 -m "v2.0.1"
git tag -a sdk/v2.0.1 -m "sdk/v2.0.1"
git push origin v2.0.1 sdk/v2.0.1
gh release create v2.0.1 --generate-notes
```

## krew indexes

The `bind` plugin is published to two krew indexes on final releases:

- **Custom index** [kbind-dev/krew-index](https://github.com/kbind-dev/krew-index):
  goreleaser's `krews` pushes the manifest directly (needs the
  `KREW_GITHUB_TOKEN` secret). Users: `kubectl krew index add kube-bind
  https://github.com/kbind-dev/krew-index.git && kubectl krew install
  kube-bind/bind`.
- **Central index** kubernetes-sigs/krew-index: krew-release-bot renders
  `.krew.yaml` and opens the version-bump PR. The first submission must be
  a manual PR adding `plugins/bind.yaml`, the bot only updates existing
  plugins.

A krew index serves one version per plugin, so publishing v2.0.0 moves
`kube-bind/bind` users forward from v1 on their next `krew upgrade`.

## Naming conventions

Documentation follows the release: pushes to `main` publish the `main`
version, and final release tags publish the minor version (e.g. `v2.0`)
and move the `latest` alias to it (see [docs/README.md](README.md)).
Prerelease tags do not publish docs.

| Kind             | Example        | Cut from        |
|------------------|----------------|-----------------|
| Release candidate| `v2.0.0-rc1`   | `main`          |
| GA release       | `v2.0.0`       | `main`          |
| sdk module tag   | `sdk/v2.0.0`   | same commit     |
| Release branch   | `release-2.0`  | tag `v2.0.0`    |
| Patch release    | `v2.0.1`       | `release-2.0`   |
| Next minor branch| `release-2.1`  | tag `v2.1.0`    |
