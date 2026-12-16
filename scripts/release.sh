#!/usr/bin/env bash
# Signs a release. Runs on the developer's machine: the release key never goes anywhere else.
#
#   1. raise VERSION (e.g. 0.6.0 -> 0.6.1)
#   2. scripts/release.sh
#   3. commit VERSION and release.json, tag it (v<version>), push
#
# The Hindsight server builds the same bytes (same pinned Go image) and offers the update only if its
# files match this manifest; the app installs it only if the signature verifies with its built-in key.
set -euo pipefail
here="$(cd "$(dirname "$0")/.." && pwd)"
key="${HINDSIGHT_RELEASE_KEY:-$HOME/.config/hindsight-release/release.key}"
[ -f "$key" ] || { echo "No release key at $key (back it up: losing it means players must reinstall by hand)." >&2; exit 1; }
version="$(tr -d '[:space:]' < "$here/VERSION")"
image="golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1"
run() {
  docker run --rm -u "$(id -u):$(id -g)" -e HOME=/tmp -e GOCACHE=/tmp/gocache -e GOPATH=/tmp/gopath -e GOFLAGS=-buildvcs=false -e CGO_ENABLED=0 "$@"
}

echo "Testing..."
run -v "$here":/src -w /src "$image" go test ./... >/dev/null
echo "Building $version..."
"$here/scripts/build.sh" >/dev/null
echo "Signing..."
run -v "$here":/src -v "$(dirname "$key")":/keys:ro -w /src "$image" \
  go run ./cmd/release sign "/keys/$(basename "$key")" "$version" /src/dist /src/release.json
echo "Now commit VERSION and release.json, tag v$version, and push."
