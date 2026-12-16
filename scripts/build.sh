#!/usr/bin/env bash
# Builds the app for every system into ./dist with Docker (no Go install needed), with the same
# pinned Go image as the official builds, and prints each file's SHA-256 to compare with them.
set -euo pipefail
here="$(cd "$(dirname "$0")/.." && pwd)"
image="golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1"
rm -rf "$here/dist"
docker run --rm -u "$(id -u):$(id -g)" -e HOME=/tmp -e GOCACHE=/tmp/gocache -e GOPATH=/tmp/gopath \
  -v "$here":/src -w /src "$image" sh build.sh dist
cd "$here/dist" && sha256sum -- *
