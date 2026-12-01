#!/usr/bin/env bash

set -euo pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$REPO_ROOT/docs"

if [[ "${GITHUB_EVENT_NAME:-}" == "pull_request" ]]; then
  echo "Pull requests must build documentation without deploying." >&2
  exit 1
fi

remote=${REMOTE:-origin}
branch=${BRANCH:-gh-pages}
options=(--remote "$remote" --branch "$branch")

if [[ "${PUSH:-0}" == "1" ]]; then
  options+=(--push)
fi

git fetch "$remote" "$branch"

ref=${GITHUB_REF:-refs/heads/main}
case "$ref" in
  refs/tags/v*)
    tag=${ref#refs/tags/}
    if [[ "$tag" == *-* ]]; then
      echo "Prerelease tag $tag does not publish docs." >&2
      exit 0
    fi
    # Releases publish under the minor version and move the latest alias.
    version=$(sed -E 's/^(v[0-9]+\.[0-9]+)\..*$/\1/' <<<"$tag")
    message=${DOCS_COMMIT_MESSAGE:-"Publish documentation for $tag"}
    mike deploy "${options[@]}" --update-aliases --message "$message" "$version" latest
    ;;
  *)
    message=${DOCS_COMMIT_MESSAGE:-"Publish main documentation"}
    mike deploy "${options[@]}" --message "$message" main
    ;;
esac
