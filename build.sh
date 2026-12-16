#!/bin/sh
# Builds the uploader for every platform into the folder given (default: dist).
# Runs inside the pinned golang:1.27.5-alpine image: scripts/build.sh, the GitHub build and the
# Hindsight server all use it, so they produce the same bytes.
set -eu
out="${1:-dist}"
version="${UPLOADER_VERSION:-$(cat VERSION)}"
export CGO_ENABLED=0 GOFLAGS=-buildvcs=false
mkdir -p "$out"

# Windows resources: name, version, publisher, icon and manifest (winres/winres.json), so Windows
# and antivirus show "Hindsight uploader" rather than an anonymous program.
go run github.com/tc-hib/go-winres@v0.3.3 make --arch amd64 --product-version "$version" --file-version "$version"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$version -H windowsgui" -o "$out/HindsightUploader.exe" .
rm -f rsrc_windows_*.syso

LD="-s -w -X main.version=$version"
GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "$LD" -o "$out/hindsight-uploader-macos-arm64" .
GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "$LD" -o "$out/hindsight-uploader-macos-intel" .
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$LD" -o "$out/hindsight-uploader-linux-amd64" .

# macOS: Hindsight.app for each processor, zipped the same way every time. (The bare programs above
# stay for automatic updates: an installed app updates the program inside its bundle.)
for mac in "arm64 AppleSilicon" "intel Intel"; do
  set -- $mac
  stage="$(mktemp -d)"
  go run ./cmd/macapp bundle "$out/hindsight-uploader-macos-$1" "$version" winres/icon.png "$stage"
  go run ./cmd/macapp zip "$stage" "$out/Hindsight-macOS-$2.zip"
  rm -rf "$stage"
done
echo "built uploader $version into $out"
