#!/usr/bin/env bash
set -euo pipefail

destination=${1:?Provide an output directory}
mkdir -p "$destination"
destination=$(cd "$destination" && pwd)
for os in linux darwin; do
  for arch in amd64 arm64; do
    name="objectharbor-$os-$arch"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -o "$destination/$name" ./cmd/objectharbor
    if [[ "$os/$arch" == "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" ]]; then
      "$destination/$name" --help >/dev/null
    fi
  done
done
(
  cd "$destination"
  sha256sum objectharbor-{linux,darwin}-{amd64,arm64} > objectharbor-SHA256SUMS
  sha256sum -c objectharbor-SHA256SUMS
)
