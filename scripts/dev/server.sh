#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
if [[ -z ${ADMIN_DIST_DIR:-} ]]; then
  mkdir -p .tmp
  stage=$(mktemp -d "$PWD/.tmp/dev.XXXXXX")
  trap 'rm -rf "$stage"' EXIT
  node packaging/fetch-artifacts.mjs admin-dist "$stage/admin"
  export ADMIN_DIST_DIR="$stage/admin/dist"
else
  ADMIN_DIST_DIR=$(cd "$ADMIN_DIST_DIR" && pwd)
  export ADMIN_DIST_DIR
fi
cd services/server
go run -trimpath ./cmd/merqa-server serve
