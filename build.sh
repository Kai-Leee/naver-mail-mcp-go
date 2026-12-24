#!/bin/sh
# Build the release binaries and their checksums into dist/.
set -eu
cd "$(dirname "$0")"
rm -rf dist
for target in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
  CGO_ENABLED=0 GOOS=${target%-*} GOARCH=${target#*-} \
    go build -trimpath -ldflags '-s -w' -o "dist/naver-mail-mcp-go-$target" .
done
cd dist
shasum -a 256 naver-mail-mcp-go-* > SHA256SUMS
