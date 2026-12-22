#!/bin/sh
set -eu
mkdir -p dist
for arch in amd64 arm64; do
  name=microblog-linux-$arch
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o "dist/$name" .
  mkdir -p "dist/$name-files"
  cp "dist/$name" "dist/$name-files/microblog"
  COPYFILE_DISABLE=1 tar czf "dist/$name.tar.gz" README.md SECURITY.md docs/desktop.png docs/mobile.png LICENSE NOTICE licenses -C "dist/$name-files" microblog
done
cd dist
shasum -a 256 microblog-linux-*.tar.gz > SHA256SUMS
