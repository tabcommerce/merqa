#!/bin/bash
set -euo pipefail
umask 077
mkdir -p private
if ! test -f private/.env; then
  docker run --rm merqa:local store keys > private/keys.tmp
  mv private/keys.tmp private/.env
fi
# Resolve the exact credentials and DSNs used by standalone Compose.
# Host settings are supplied by the panel in docker-compose.yml. Supply
# placeholders only while resolving the secret fields from the base file.
SHOP_HOST=shop.example.com ADMIN_HOST=admin.example.com ADMIN_ORIGIN=https://admin.example.com \
docker compose --profile maintenance --env-file private/.env -f base/compose.yaml config --format json |
  node scripts/service-env.mjs
bash base/provision.sh
docker compose up -d --wait merqa
