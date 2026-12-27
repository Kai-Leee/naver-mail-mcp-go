#!/bin/sh
# Build the release binaries and their checksums into dist/.
set -eu
cd "$(dirname "$0")"
rm -rf dist
for target in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64 windows-amd64 windows-arm64; do
  case $target in windows-*) extension=.exe ;; *) extension= ;; esac
  CGO_ENABLED=0 GOOS=${target%-*} GOARCH=${target#*-} \
    go build -trimpath -ldflags '-s -w' -o "dist/naver-mail-mcp-go-$target$extension" ./cmd/naver-mail-mcp-go
done
cd dist
shasum -a 256 naver-mail-mcp-go-* > SHA256SUMS
