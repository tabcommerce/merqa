#!/bin/sh
set -eu
docker compose exec -T merqa sh -eu <<'CHECK'
test "$(id -u)" -ne 0
test -s "$ADMIN_DIST_DIR/index.html"
test -d "$MIGRATIONS_DIR"
test -s "$MIGRATIONS_DIR/../roles/payments.sql"
qpdf --version
convert -version
merqa-server healthcheck --smoke
CHECK
