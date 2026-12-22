#!/bin/bash
set -euo pipefail
mkdir -p bin public
cp -R static public/
toolchain=$(mktemp -d)
trap 'rm -rf "$toolchain"' EXIT
curl --retry 3 -fsSL https://go.dev/dl/go1.27.5.linux-amd64.tar.gz -o "$toolchain/go.tar.gz"
echo "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91  $toolchain/go.tar.gz" | sha256sum -c -
tar -C "$toolchain" -xzf "$toolchain/go.tar.gz"
unset GOROOT
CGO_ENABLED=0 "$toolchain/go/bin/go" build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/blog .
