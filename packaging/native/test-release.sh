#!/bin/sh
set -eu
cd "$1"
for target in linux-amd64 linux-arm64 darwin-arm64; do
  file=merqa-$2-$target.tar.xz
  sha256sum -c "$file.sha256"
  tar -tJf "$file" | grep -q '^./admin/index.html$'
done
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
tar -xJf "merqa-$2-linux-amd64.tar.xz" -C "$dir"
"$dir/merqa-server" store check-sample
